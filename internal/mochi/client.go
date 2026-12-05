// Package mochi is a client for the Mochi.cards HTTP API.
//
// The API allows one concurrent request per account, so every call made
// through a Client is serialized, and 429 responses are retried with backoff.
package mochi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is the production API root.
const DefaultBaseURL = "https://app.mochi.cards/api/"

// Client talks to the Mochi API. It is safe for concurrent use; calls are
// serialized internally.
type Client struct {
	BaseURL    string
	Key        string
	HTTP       *http.Client
	MaxRetries int
	// Sleep waits between retries, returning early with the context's
	// error. Tests replace it to avoid real delays.
	Sleep func(context.Context, time.Duration) error

	mu sync.Mutex
}

// New returns a client for the production API.
func New(key string) *Client {
	return &Client{
		BaseURL:    DefaultBaseURL,
		Key:        key,
		HTTP:       &http.Client{Timeout: 60 * time.Second},
		MaxRetries: 5,
		Sleep:      sleep,
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// maxRetryWait caps a server's Retry-After, so a bad value cannot hang the
// CLI or the MCP server.
const maxRetryWait = 30 * time.Second

// Error is a non-2xx API response.
type Error struct {
	Status int
	// Fields holds per-field validation messages from a 422 response.
	Fields map[string][]string
	Body   string
}

func (e *Error) Error() string {
	if len(e.Fields) > 0 {
		keys := make([]string, 0, len(e.Fields))
		for k := range e.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+": "+strings.Join(e.Fields[k], ", "))
		}
		return fmt.Sprintf("mochi: HTTP %d: %s", e.Status, strings.Join(parts, "; "))
	}
	body := strings.TrimSpace(e.Body)
	if len(body) > 200 {
		body = body[:200] + "…"
	}
	if body == "" {
		return fmt.Sprintf("mochi: HTTP %d", e.Status)
	}
	return fmt.Sprintf("mochi: HTTP %d: %s", e.Status, body)
}

// IsNotFound reports whether err is a 404 from the API.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// IsRateLimited reports whether err is a 429 that outlived the retries.
func IsRateLimited(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusTooManyRequests
}

// request is one HTTP call. body is either nil, a JSON-encodable value, or a
// *multipartBody.
type request struct {
	method string
	path   string
	query  url.Values
	body   any
}

type multipartBody struct {
	field, filename string
	data            []byte
}

// do performs req and decodes a 2xx response into out (if non-nil).
func (c *Client) do(ctx context.Context, req request, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return fmt.Errorf("mochi: bad base URL: %w", err)
	}
	u = u.JoinPath(req.path)
	if strings.HasSuffix(req.path, "/") && !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	if req.query != nil {
		u.RawQuery = req.query.Encode()
	}

	var payload []byte
	contentType := ""
	switch b := req.body.(type) {
	case nil:
	case *multipartBody:
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fw, err := w.CreateFormFile(b.field, b.filename)
		if err != nil {
			return err
		}
		if _, err := fw.Write(b.data); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		payload, contentType = buf.Bytes(), w.FormDataContentType()
	default:
		payload, err = json.Marshal(b)
		if err != nil {
			return err
		}
		contentType = "application/json"
	}

	backoff := 500 * time.Millisecond
	for attempt := 0; ; attempt++ {
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		hreq, err := http.NewRequestWithContext(ctx, req.method, u.String(), body)
		if err != nil {
			return err
		}
		hreq.SetBasicAuth(c.Key, "")
		hreq.Header.Set("Accept", "application/json")
		if contentType != "" {
			hreq.Header.Set("Content-Type", contentType)
		}
		resp, err := c.HTTP.Do(hreq)
		if err != nil {
			return fmt.Errorf("mochi: %s %s: %w", req.method, req.path, err)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}

		if resp.StatusCode == http.StatusTooManyRequests && attempt < c.MaxRetries {
			wait := backoff
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
				wait = time.Duration(s) * time.Second
			}
			if err := c.Sleep(ctx, min(wait, maxRetryWait)); err != nil {
				return err
			}
			backoff *= 2
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			apiErr := &Error{Status: resp.StatusCode, Body: string(data)}
			var v struct {
				Errors map[string][]string `json:"errors"`
			}
			if json.Unmarshal(data, &v) == nil {
				apiErr.Fields = v.Errors
			}
			return apiErr
		}
		if out != nil && len(data) > 0 {
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("mochi: decoding %s %s: %w", req.method, req.path, err)
			}
		}
		return nil
	}
}

// page is the shape of every list response.
type page[T any] struct {
	Docs     []T    `json:"docs"`
	Bookmark string `json:"bookmark"`
}

// listAll follows bookmark pagination until a page comes back empty or the
// bookmark stops changing.
func listAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	if query == nil {
		query = url.Values{}
	}
	query.Set("limit", "100")
	var all []T
	seen := map[string]bool{}
	for {
		var p page[T]
		if err := c.do(ctx, request{method: http.MethodGet, path: path, query: query}, &p); err != nil {
			return nil, err
		}
		all = append(all, p.Docs...)
		if len(p.Docs) == 0 || p.Bookmark == "" || seen[p.Bookmark] {
			return all, nil
		}
		seen[p.Bookmark] = true
		query.Set("bookmark", p.Bookmark)
	}
}
