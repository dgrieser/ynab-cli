package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/goccy/go-yaml"
	"github.com/mittwald/cli-kit/fsx"
)

// appConfig holds the settings of ynab-cli other than those of sync: the
// file config.yaml in its configuration directory.
type appConfig struct {
	// Plan is the id of the plan to use where neither --plan nor YNAB_PLAN
	// names one.
	Plan string `yaml:"plan,omitempty"`
	// PlanName is the name the plan had when it was chosen, for the reader.
	PlanName string `yaml:"plan_name,omitempty"`
	// Limits are how far below 0 accounts may go, by name or id: overdrafts
	// and the limits of credit cards. Optional; YNAB does not know them.
	Limits map[string]string `yaml:"limits,omitempty"`

	// Web is what 'ynab serve' shows; nil for nothing.
	Web *webSettings `yaml:"web,omitempty"`

	// comments are those of the file, which saving it keeps.
	comments yaml.CommentMap
}

// configDir is the configuration directory of ynab-cli.
func configDir() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, appName), nil
}

// stateDir is where ynab-cli keeps what it has to remember.
func stateDir() (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, appName), nil
}

func appConfigPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// loadAppConfig reads config.yaml; a missing file is an empty one.
func loadAppConfig() (appConfig, error) {
	var c appConfig
	path, err := appConfigPath()
	if err != nil {
		return c, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	comments := yaml.CommentMap{}
	if err := yaml.UnmarshalWithOptions(data, &c, yaml.Strict(), yaml.CommentToMap(comments)); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	c.comments = comments
	return c, nil
}

// yaml is the configuration as the file holds it.
func (c appConfig) yaml() ([]byte, error) {
	return yaml.MarshalWithOptions(c, yaml.WithComment(c.comments))
}

// saveAppConfig writes config.yaml.
func saveAppConfig(c appConfig) (string, error) {
	path, err := appConfigPath()
	if err != nil {
		return "", err
	}
	data, err := c.yaml()
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// writeFileAtomic writes data to path whole or not at all, creating the
// directory where it is missing. Where path is a link, the file it points to
// is replaced, and the link stays, unless that file is missing.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		// It leads nowhere, and fsx writes over no link.
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsx.WriteFile(path, data, mode)
}
