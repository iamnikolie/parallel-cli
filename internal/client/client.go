package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// UserAgent is sent on every request; the root command stamps the version in.
var UserAgent = "parallel-cli/dev"

// APIError is a non-2xx answer from the Parallel API.
type APIError struct {
	Status    int
	Message   string
	Tag       string
	RequestID string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	s := fmt.Sprintf("parallel error: HTTP %d: %s", e.Status, msg)
	if e.Tag != "" {
		s += " [" + e.Tag + "]"
	}
	if e.RequestID != "" {
		s += " (ref " + e.RequestID + ")"
	}
	if hint := statusHint(e.Status); hint != "" {
		s += "\n" + hint
	}
	return s
}

func statusHint(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "the API key is missing or invalid; run 'para config init' or check PARALLEL_API_KEY"
	case http.StatusPaymentRequired:
		return "out of credits; top up at https://platform.parallel.ai"
	case http.StatusForbidden:
		return "this key is not allowed to use this endpoint or feature"
	case http.StatusUnprocessableEntity:
		return "the request body was rejected; run with --verbose to see what was sent"
	case http.StatusTooManyRequests:
		return "rate limited; retry shortly"
	}
	return ""
}

// ParseError builds an APIError from a response body. Parallel answers with
// {"type":"error","error":{"ref_id":"...","message":"...","detail":...}};
// validation errors (422) come as {"detail":[{"loc":[...],"msg":"..."}]}, and
// proxies may send plain text.
func ParseError(status int, body []byte) *APIError {
	e := &APIError{Status: status}
	var head struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &head) != nil {
		e.Message = strings.TrimSpace(string(body))
		if len(e.Message) > 500 {
			e.Message = e.Message[:500] + "…"
		}
		return e
	}
	e.Message = head.Message
	if len(head.Error) > 0 {
		var s string
		if json.Unmarshal(head.Error, &s) == nil {
			e.Message = s
		} else {
			var nested struct {
				Message string          `json:"message"`
				RefID   string          `json:"ref_id"`
				Detail  json.RawMessage `json:"detail"`
			}
			if json.Unmarshal(head.Error, &nested) == nil {
				e.Message, e.RequestID = nested.Message, nested.RefID
				if d := detailText(nested.Detail); d != "" {
					e.Message = strings.TrimSpace(e.Message + ": " + d)
				}
			}
		}
	}
	if e.Message == "" {
		e.Message = detailText(head.Detail)
	}
	return e
}

// detailText flattens a FastAPI-style detail: a string, or a list of
// {"loc":[...],"msg":"..."} entries, or any other JSON (rendered compactly).
func detailText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var items []struct {
		Loc []any  `json:"loc"`
		Msg string `json:"msg"`
	}
	var wrapped struct {
		Errors json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Errors) > 0 {
		raw = wrapped.Errors
	}
	if json.Unmarshal(raw, &items) == nil && len(items) > 0 && items[0].Msg != "" {
		parts := make([]string, len(items))
		for i, it := range items {
			loc := make([]string, len(it.Loc))
			for j, l := range it.Loc {
				loc[j] = fmt.Sprint(l)
			}
			parts[i] = strings.Join(loc, ".") + ": " + it.Msg
		}
		return strings.Join(parts, "; ")
	}
	t := strings.TrimSpace(string(raw))
	if len(t) > 300 {
		t = t[:300] + "…"
	}
	return t
}

// Client is the Parallel HTTP client.
type Client struct {
	apiKey  string
	baseURL string
	http    *http.Client
	Verbose bool
	// RetryWait is the initial backoff for 429/5xx when Retry-After is absent.
	RetryWait time.Duration
	// MaxRetries bounds retries of 429, and of 502/503/504 on GET.
	MaxRetries int
}

func New(apiKey, baseURL string) *Client {
	return &Client{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		// No client-level timeout: task results, answers and streams can run for
		// minutes. Callers bound requests through the context instead.
		http:       &http.Client{CheckRedirect: sameOrigin},
		RetryWait:  time.Second,
		MaxRetries: 3,
	}
}

// sameOrigin refuses a redirect that leaves the scheme and host of the first
// request. net/http drops Authorization on a cross-domain redirect but resends
// custom headers such as x-api-key, and follows https to http, so without this
// the key would go wherever a redirect points.
func sameOrigin(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	from := via[0].URL
	if req.URL.Scheme != from.Scheme || req.URL.Host != from.Host {
		return fmt.Errorf("refused redirect from %s://%s to %s://%s: the API key is sent only to the configured base URL",
			from.Scheme, from.Host, req.URL.Scheme, req.URL.Host)
	}
	return nil
}

// Request describes one API call.
type Request struct {
	Method  string
	Path    string // e.g. "/v1/search"
	Query   url.Values
	Body    any // marshalled as JSON when non-nil; json.RawMessage passes through
	Headers map[string]string
}

func (c *Client) newHTTPRequest(ctx context.Context, r Request) (*http.Request, []byte, error) {
	var body []byte
	if r.Body != nil {
		switch b := r.Body.(type) {
		case json.RawMessage:
			body = b
		case []byte:
			body = b
		default:
			var err error
			body, err = json.Marshal(b)
			if err != nil {
				return nil, nil, fmt.Errorf("encode request: %w", err)
			}
		}
	}
	u := c.baseURL + r.Path
	if len(r.Query) > 0 {
		u += "?" + r.Query.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, u, rd)
	if err != nil {
		return nil, nil, err
	}
	// Most endpoints read x-api-key; the OpenAI-compatible ones (responses,
	// chat) document Bearer auth. Sending both covers every surface.
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	return req, body, nil
}

// retryable reports whether a failed answer may be retried. A 429 means the
// request was not processed. A gateway error may come after the API accepted
// it, so only requests that are safe to repeat retry on those: a repeated POST
// would start a second, billed run.
func retryable(method string, status int) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return true
		}
	}
	return false
}

// do sends the request with retries and returns the final response. The caller
// owns resp.Body on success; on a non-2xx answer the body is consumed and an
// *APIError is returned.
func (c *Client) do(ctx context.Context, r Request) (*http.Response, error) {
	wait := c.RetryWait
	if wait <= 0 {
		wait = time.Second
	}
	for attempt := 0; ; attempt++ {
		req, body, err := c.newHTTPRequest(ctx, r)
		if err != nil {
			return nil, err
		}
		if c.Verbose {
			fmt.Fprintf(os.Stderr, "→ %s %s\n", req.Method, req.URL.String())
			if body != nil {
				fmt.Fprintf(os.Stderr, "%s\n", body)
			}
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if c.Verbose {
				fmt.Fprintf(os.Stderr, "← HTTP %d\n", resp.StatusCode)
			}
			return resp, nil
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if c.Verbose {
			fmt.Fprintf(os.Stderr, "← HTTP %d\n%s\n", resp.StatusCode, b)
		}
		if !retryable(req.Method, resp.StatusCode) || attempt >= c.MaxRetries {
			return nil, ParseError(resp.StatusCode, b)
		}
		d := wait
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, e := strconv.Atoi(ra); e == nil && secs > 0 {
				d = time.Duration(secs) * time.Second
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(d):
		}
		wait *= 2
	}
}

// Do sends a request and returns the raw JSON body.
func (c *Client) Do(ctx context.Context, r Request) (json.RawMessage, error) {
	resp, err := c.do(ctx, r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read Parallel response: %w", err)
	}
	if c.Verbose {
		fmt.Fprintf(os.Stderr, "%s\n", b)
	}
	return b, nil
}

// Post is Do for a JSON POST.
func (c *Client) Post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	return c.Do(ctx, Request{Method: http.MethodPost, Path: path, Body: body})
}

// Stream sends a request and calls fn with the payload of every server-sent
// "data:" line until the stream ends, "[DONE]" arrives, or fn returns an error.
func (c *Client) Stream(ctx context.Context, r Request, fn func(data []byte) error) error {
	if r.Headers == nil {
		r.Headers = map[string]string{}
	}
	r.Headers["Accept"] = "text/event-stream"
	resp, err := c.do(ctx, r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return ScanSSE(resp.Body, func(data []byte) error {
		if c.Verbose {
			fmt.Fprintf(os.Stderr, "← %s\n", data)
		}
		return fn(data)
	})
}

// ScanSSE reads server-sent events and passes each event's data to fn.
// Multi-line data fields are joined with "\n" per the SSE spec.
func ScanSSE(r io.Reader, fn func(data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var buf []byte
	flush := func() error {
		if buf == nil {
			return nil
		}
		data := buf
		buf = nil
		if string(data) == "[DONE]" {
			return io.EOF
		}
		return fn(data)
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if err := flush(); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			v = strings.TrimPrefix(v, " ")
			if buf != nil {
				buf = append(buf, '\n')
			} else {
				buf = []byte{}
			}
			buf = append(buf, v...)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if err := flush(); err != nil && err != io.EOF {
		return err
	}
	return nil
}
