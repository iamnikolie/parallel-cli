package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseError(t *testing.T) {
	cases := []struct {
		name, body string
		msg, refID string
	}{
		{"nested", `{"type":"error","error":{"ref_id":"r1","message":"bad input"}}`, "bad input", "r1"},
		{"nested detail", `{"type":"error","error":{"ref_id":"r2","message":"invalid","detail":"processor unknown"}}`, "invalid: processor unknown", "r2"},
		{"validation", `{"detail":[{"loc":["body","objective"],"msg":"field required"}]}`, "body.objective: field required", ""},
		{"flat", `{"error":"nope"}`, "nope", ""},
		{"message", `{"message":"Forbidden"}`, "Forbidden", ""},
		{"text", `upstream timeout`, "upstream timeout", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := ParseError(400, []byte(c.body))
			if e.Message != c.msg || e.RequestID != c.refID {
				t.Fatalf("got %+v", e)
			}
		})
	}
	if got := ParseError(401, []byte(`{}`)).Error(); !strings.Contains(got, "para config init") {
		t.Fatalf("401 hint missing: %s", got)
	}
}

func TestDoSendsKeyAndRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "k" {
			t.Errorf("missing api key header")
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content type = %q", r.Header.Get("Content-Type"))
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != `{"query":"q"}` {
			t.Errorf("body = %s", b)
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()
	c := New("k", srv.URL)
	c.RetryWait = time.Millisecond
	raw, err := c.Post(context.Background(), "/search", map[string]any{"query": "q"})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"results":[]}` || calls.Load() != 3 {
		t.Fatalf("raw=%s calls=%d", raw, calls.Load())
	}
}

func TestDoNoRetryOn400(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"numResults too large"}`))
	}))
	defer srv.Close()
	_, err := New("k", srv.URL).Post(context.Background(), "/search", map[string]any{})
	var apiErr *APIError
	if err == nil || !asAPIError(err, &apiErr) || apiErr.Status != 400 || calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}
}

func asAPIError(err error, out **APIError) bool {
	e, ok := err.(*APIError)
	*out = e
	return ok
}

func TestScanSSE(t *testing.T) {
	in := ": keepalive\n\ndata: {\"a\":1}\n\ndata: line1\ndata: line2\n\ndata: [DONE]\n\ndata: after\n\n"
	var got []string
	if err := ScanSSE(strings.NewReader(in), func(d []byte) error {
		got = append(got, string(d))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{`{"a":1}`, "line1\nline2"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}

func TestStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("accept = %q", r.Header.Get("Accept"))
		}
		io.WriteString(w, "data: {\"n\":1}\n\ndata: {\"n\":2}")
	}))
	defer srv.Close()
	var n int
	err := New("k", srv.URL).Stream(context.Background(), Request{Method: "POST", Path: "/answer", Body: json.RawMessage(`{}`)}, func(d []byte) error {
		n++
		return nil
	})
	if err != nil || n != 2 {
		t.Fatalf("err=%v n=%d", err, n)
	}
}

// keySeen reports whether a request carried the API key in any header.
func keySeen(r *http.Request, key string) bool {
	return r.Header.Get("x-api-key") == key || strings.Contains(r.Header.Get("Authorization"), key)
}

func TestRedirectToOtherHostNeverCarriesKey(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if keySeen(r, "secret-key") {
			leaked.Store(true)
		}
		w.Write([]byte(`{}`))
	}))
	defer other.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/search", http.StatusTemporaryRedirect)
	}))
	defer api.Close()

	_, err := New("secret-key", api.URL).Post(context.Background(), "/v1/search", map[string]any{"q": 1})
	if err == nil || !strings.Contains(err.Error(), "refused redirect") {
		t.Fatalf("err = %v, want refused redirect", err)
	}
	if leaked.Load() {
		t.Fatal("API key was sent to the redirect target")
	}
}

func TestRedirectHTTPSToHTTPNeverCarriesKey(t *testing.T) {
	var leaked atomic.Bool
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if keySeen(r, "secret-key") {
			leaked.Store(true)
		}
		w.Write([]byte(`{}`))
	}))
	defer plain.Close()
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.Path, http.StatusFound)
	}))
	defer api.Close()

	c := New("secret-key", api.URL)
	c.http.Transport = api.Client().Transport // trust the test certificate only
	_, err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/v1/tasks/runs/r1"})
	if err == nil || !strings.Contains(err.Error(), "refused redirect") {
		t.Fatalf("err = %v, want refused redirect", err)
	}
	if leaked.Load() {
		t.Fatal("API key was sent over plain http after a redirect")
	}
}

func TestRedirectSameOriginFollowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusTemporaryRedirect)
			return
		}
		if r.Header.Get("x-api-key") != "k" {
			t.Errorf("key missing after same-origin redirect")
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	raw, err := New("k", srv.URL).Do(context.Background(), Request{Method: http.MethodGet, Path: "/old"})
	if err != nil || string(raw) != `{"ok":true}` {
		t.Fatalf("raw=%s err=%v", raw, err)
	}
}

func TestGatewayErrorRetriesGetButNotPost(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := New("k", srv.URL)
	c.RetryWait = time.Millisecond

	if _, err := c.Post(context.Background(), "/v1/tasks/runs", map[string]any{}); err == nil || calls.Load() != 1 {
		t.Fatalf("POST after 502: err=%v calls=%d, want an error and no retry", err, calls.Load())
	}
	calls.Store(0)
	if _, err := c.Do(context.Background(), Request{Method: http.MethodGet, Path: "/v1/tasks/runs/r1"}); err != nil || calls.Load() != 2 {
		t.Fatalf("GET after 502: err=%v calls=%d, want one retry", err, calls.Load())
	}
}
