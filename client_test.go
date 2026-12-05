package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPostRetries429(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests) // AWS: the reserved concurrency is used up
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			_, _ = w.Write([]byte(`{"run_id":"abcdefghijkl"}`))
		}
	}))
	defer srv.Close()
	cl := &client{base: srv.URL, token: "rt_x", http: srv.Client(), backoff: time.Millisecond}
	var out struct {
		RunID string `json:"run_id"`
	}
	if err := cl.post("/runs", map[string]string{}, &out); err != nil || out.RunID != "abcdefghijkl" || calls.Load() != 3 {
		t.Fatalf("post: %v %q after %d calls", err, out.RunID, calls.Load())
	}
}

func TestPostDoesNotRetry4xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	cl := &client{base: srv.URL, token: "rt_x", http: srv.Client(), backoff: time.Millisecond}
	if err := cl.post("/runs", map[string]string{}, nil); err == nil || calls.Load() != 1 {
		t.Fatalf("401 must not be retried: %v after %d calls", err, calls.Load())
	}
}

func TestWait(t *testing.T) {
	cl := &client{backoff: 3 * time.Second}
	if d := cl.wait(1, nil); d != 3*time.Second {
		t.Fatalf("first wait %s", d)
	}
	if d := cl.wait(5, nil); d != 48*time.Second {
		t.Fatalf("fifth wait %s", d)
	}
	if d := cl.wait(1, &retryError{retryAfter: 20 * time.Second}); d != 20*time.Second {
		t.Fatalf("Retry-After %s", d)
	}
	if d := cl.wait(1, &retryError{retryAfter: 5 * time.Minute}); d != time.Minute {
		t.Fatalf("cap %s", d)
	}
}

func TestPostHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(b)
		if r.Header.Get("X-Run-Token") != "rt_x" || r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	cl := &client{base: srv.URL, token: "rt_x", http: srv.Client(), backoff: time.Millisecond}
	if err := cl.post("/runs", map[string]string{"label": "x"}, nil); err != nil {
		t.Fatalf("headers: %v", err)
	}
}

func TestServiceURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://d3th4whvtjw6me.cloudfront.net/": "https://d3th4whvtjw6me.cloudfront.net",
		"https://runs.example.org/prod/":         "https://runs.example.org/prod",
		"http://localhost:8080/":                 "http://localhost:8080",
		"http://127.0.0.1:8080":                  "http://127.0.0.1:8080",
		"http://[::1]:8080":                      "http://[::1]:8080",
	} {
		if got, err := serviceURL(raw); err != nil || got != want {
			t.Errorf("%s: %q %v", raw, got, err)
		}
	}
	for _, raw := range []string{"http://d3th4whvtjw6me.cloudfront.net/", "http://10.0.0.5:8080", "ftp://x/", "d3th4whvtjw6me.cloudfront.net", ""} {
		if got, err := serviceURL(raw); err == nil {
			t.Errorf("%s accepted as %q", raw, got)
		}
	}
}

func TestPostFollowsNoRedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
	}))
	defer other.Close()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, other.URL+"/runs", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	cl := &client{base: srv.URL, token: "rt_x", http: newHTTPClient(), backoff: time.Millisecond}
	if err := cl.post("/runs", map[string]string{}, nil); err == nil || calls.Load() != 1 || elsewhere.Load() != 0 {
		t.Fatalf("redirect: %v after %d calls, %d calls elsewhere", err, calls.Load(), elsewhere.Load())
	}
}

func TestToolEnv(t *testing.T) {
	env := toolEnv([]string{"PATH=/bin", "PXL_RUN_TOKEN=rt_a", "Pxl_Run_Token=rt_b", "PXL_RUN_URL=https://x"}, "abcdefghijkl")
	want := []string{"PATH=/bin", "PXL_RUN_URL=https://x", "RUN_ID=abcdefghijkl", "PXL_RUN_ID=abcdefghijkl"}
	if strings.Join(env, "\n") != strings.Join(want, "\n") {
		t.Fatalf("env: %q", env)
	}
}
