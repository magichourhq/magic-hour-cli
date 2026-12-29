// Package api handles authenticated JSON requests. Asset transfers use separate,
// unauthenticated requests so API credentials never accompany download URLs.
package api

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

type Client struct {
	key       string
	userAgent string
	http      *http.Client
}

func New(key string, version ...string) *Client {
	userAgent := "magic-hour-cli"
	if len(version) > 0 && version[0] != "" {
		userAgent += "/" + version[0]
	}
	return &Client{key: key, userAgent: userAgent, http: &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
}

type Error struct {
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("API %d (%s): %s", e.Status, e.Code, e.Message) }

func (c *Client) Do(ctx context.Context, method, path string, body, result any) error {
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.magichour.ai"+path, input)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("X-MagicHour-Source", "cli")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	const maxResponseSize = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if len(data) > maxResponseSize {
		return fmt.Errorf("API response exceeds 4 MiB")
	}
	if err != nil {
		if method == http.MethodGet && resp.StatusCode >= 200 && resp.StatusCode < 300 && errors.Is(err, io.ErrUnexpectedEOF) {
			// Let status polling handle this like a dropped connection before headers.
			return &url.Error{Op: method, URL: req.URL.EscapedPath(), Err: err}
		}
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := &Error{Status: resp.StatusCode}
		_ = json.Unmarshal(data, e)
		e.Status = resp.StatusCode
		if e.Message == "" {
			e.Message = http.StatusText(resp.StatusCode)
		}
		return e
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("invalid API response: %w", err)
	}
	return nil
}

// Transfer streams an asset without API authentication. Redirects are rejected;
// signed upload and output URLs should point directly to their storage object.
func (c *Client) Transfer(ctx context.Context, method, address string, input io.Reader, size int64, output io.Writer) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("asset URL must be an absolute HTTPS URL without credentials")
	}
	req, err := http.NewRequestWithContext(ctx, method, address, input)
	if err != nil {
		return fmt.Errorf("invalid asset request")
	}
	if input != nil {
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	transfer := *c.http
	transfer.Timeout = 0 // The command context bounds the streaming transfer.
	resp, err := transfer.Do(req)
	if err != nil {
		// Signed URL query strings are credentials, so do not print url.Error.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("asset %s failed for host %s", method, u.Host)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("asset %s returned HTTP %d", method, resp.StatusCode)
	}
	if output != nil {
		_, err = io.Copy(output, resp.Body)
		return err
	}
	return nil
}

func ProjectPath(kind, id string) (string, error) {
	if kind != "image" && kind != "video" && kind != "audio" {
		return "", fmt.Errorf("unknown project type %q", kind)
	}
	if id == "" || strings.ContainsAny(id, "/\\?#") || id == "." || id == ".." {
		return "", fmt.Errorf("invalid project ID")
	}
	return "/v1/" + kind + "-projects/" + url.PathEscape(id), nil
}
