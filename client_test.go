package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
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
