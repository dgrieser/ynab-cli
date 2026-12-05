// Package ynab is a client for the YNAB API (https://api.ynab.com).
package ynab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL is the address of the YNAB API.
const DefaultBaseURL = "https://api.ynab.com/v1"

// LastUsedPlan stands for the plan the user opened last.
const LastUsedPlan = "last-used"

// Client calls the YNAB API with a personal access token.
type Client struct {
	// BaseURL is the API address; empty means DefaultBaseURL.
	BaseURL string
	// Token is the personal access token.
	Token string
	// HTTP is the client the requests go through; nil means a client with a
	// 30 second timeout.
	HTTP *http.Client
	// UserAgent names the program in the requests.
	UserAgent string
	// DryRun, when set, receives the requests that would change data
	// instead of sending them. Requests that only read are sent.
	DryRun io.Writer
}

// APIError is an error the API answered with.
type APIError struct {
	Status int
	// ID, Name and Detail are the fields of the API's error object.
	ID     string
	Name   string
	Detail string
	Method string
	Path   string
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, http.StatusText(e.Status))
	if e.Detail != "" {
		msg += ": " + e.Detail
	} else if e.Name != "" {
		msg += ": " + e.Name
	}
	if hint := e.hint(); hint != "" {
		msg += " (" + hint + ")"
	}
	return msg
}

func (e *APIError) hint() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "the access token is missing, invalid or revoked; create one at https://app.ynab.com/settings/developer"
	case http.StatusForbidden:
		return "the token may not do this; a read-only token cannot change data"
	case http.StatusTooManyRequests:
		return "YNAB allows 200 requests per hour and token"
	}
	return ""
}

// ErrDryRun is returned by requests that change data when DryRun is set.
var ErrDryRun = errors.New("dry run: request not sent")

// IsNotFound reports whether err is an API error for a missing resource.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// do sends one request and decodes the "data" of the answer into out.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	target := strings.TrimRight(base, "/") + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
	}
	if c.DryRun != nil && method != http.MethodGet {
		if err := writeDryRun(c.DryRun, method, target, payload); err != nil {
			return err
		}
		return ErrDryRun
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return fmt.Errorf("%s %s: read response: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return decodeError(resp.StatusCode, method, path, data)
	}
	if out == nil {
		return nil
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("%s %s: decode response: %w", method, path, err)
	}
	if len(envelope.Data) == 0 {
		return fmt.Errorf("%s %s: response has no data", method, path)
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("%s %s: decode response: %w", method, path, err)
	}
	return nil
}

func decodeError(status int, method, path string, data []byte) error {
	apiErr := &APIError{Status: status, Method: method, Path: path}
	var body struct {
		Error struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Detail string `json:"detail"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &body) == nil {
		apiErr.ID, apiErr.Name, apiErr.Detail = body.Error.ID, body.Error.Name, body.Error.Detail
	}
	return apiErr
}

func writeDryRun(w io.Writer, method, target string, payload []byte) error {
	if _, err := fmt.Fprintf(w, "%s %s\n", method, target); err != nil {
		return err
	}
	if payload == nil {
		return nil
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, payload, "", "  "); err != nil {
		return err
	}
	indented.WriteByte('\n')
	_, err := w.Write(indented.Bytes())
	return err
}

// seg escapes one path segment.
func seg(s string) string { return url.PathEscape(s) }

// plan returns the path of a plan.
func plan(id string) string { return "/plans/" + seg(id) }

// knowledge adds last_knowledge_of_server to a query when it is set.
func knowledge(q url.Values, lastKnowledge int64) url.Values {
	if lastKnowledge > 0 {
		if q == nil {
			q = url.Values{}
		}
		q.Set("last_knowledge_of_server", fmt.Sprint(lastKnowledge))
	}
	return q
}
