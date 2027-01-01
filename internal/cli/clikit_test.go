package cli

import (
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCompletionCache: names are completed from the cache where there are
// any, kept per token, and an unreachable API completes nothing.
func TestCompletionCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(&fakeAPI{t: t})
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(envBaseURL, srv.URL+"/v1")
	t.Setenv(envToken, "test-token")
	t.Setenv(envPlan, "")
	complete := func(args ...string) string {
		root := Root()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs(append([]string{"__complete"}, args...))
		_ = root.Execute()
		return out.String()
	}
	if out := complete("accounts", "get", "sav"); !strings.Contains(out, "Savings") || strings.Contains(out, "Checking") {
		t.Fatalf("completed %q", out)
	}
	srv.Close()
	if out := complete("accounts", "get", "check"); !strings.Contains(out, "Checking") {
		t.Errorf("from the cache: %q", out)
	}
	t.Setenv(envToken, "other-token")
	if out := complete("accounts", "get", "check"); strings.Contains(out, "Checking") {
		t.Errorf("names of another token: %q", out)
	}
}

// TestWriteFileAtomicLink: a link stays, and the file it points to is
// replaced; one that leads nowhere gives way to the file.
func TestWriteFileAtomicLink(t *testing.T) {
	dir := t.TempDir()
	file, link, dangling := filepath.Join(dir, "dotfiles.yaml"), filepath.Join(dir, "config.yaml"), filepath.Join(dir, "sync.yaml")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Symlink("dotfiles.yaml", link), os.Symlink("missing.yaml", dangling)); err != nil {
		t.Skip(err)
	}
	for _, path := range []string{link, dangling} {
		if err := writeFileAtomic(path, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(path); string(data) != "new" {
			t.Errorf("%s holds %q", path, data)
		}
	}
	if data, _ := os.ReadFile(file); string(data) != "new" {
		t.Errorf("the file of the link holds %q", data)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v %v", fi, err)
	}
}

// TestLineNumber: a number below the least is asked for again.
func TestLineNumber(t *testing.T) {
	var out bytes.Buffer
	n, err := newLineAsker(strings.NewReader("x\n0\n4\n"), &out).Number("How many?", 7, 1)
	if n != 4 || err != nil || strings.Count(out.String(), "at least 1") != 2 {
		t.Errorf("%d, %v:\n%s", n, err, out.String())
	}
	if n, err := newLineAsker(strings.NewReader("\n"), &out).Number("How many?", 7, 1); n != 7 || err != nil {
		t.Errorf("Enter: %d, %v", n, err)
	}
}
