package modelinfo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscoveryAndCache(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer secret-value" { t.Errorf("unexpected request: %s %q", r.URL.Path, r.Header.Get("Authorization")) }
		fmt.Fprint(w, `{"data":[{"id":"model-extra","context_window":9000},{"id":"model","context_window":"1000000","context_length":8000,"max_input_tokens":1000000,"top_provider":{"max_completion_tokens":384000}}]}`)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "models.json")
	target := Target{BaseURL: server.URL + "/v1/", Model: "model", APIKey: "secret-value", KeyEnv: "KEY"}
	updates := make(chan string, 1)
	r := NewResolver(Options{CachePath: path, OnUpdate: func(key string) { updates <- key }})
	if got := r.Resolve(context.Background(), target, 1234, time.Second); got != (Limits{Window: 1234, Source: "config"}) { t.Fatalf("configured: %+v", got) }
	if requests.Load() != 0 { t.Fatal("configured resolution called gateway") }
	got := r.Resolve(context.Background(), target, 0, time.Second)
	if got != (Limits{Window: 1000000, MaxInput: 1000000, MaxOutput: 384000, Source: "gateway"}) { t.Fatalf("discovery: %+v", got) }
	select { case key := <-updates: if key != target.Key() { t.Fatalf("update key: %q", key) }; case <-time.After(time.Second): t.Fatal("missing update") }
	data, err := os.ReadFile(path)
	if err != nil { t.Fatal(err) }
	if strings.Contains(string(data), "secret-value") { t.Fatal("secret persisted") }
	loaded := NewResolver(Options{CachePath: path})
	got = loaded.Peek(target, 0)
	if got.Source != "cache" || got.Window != 1000000 { t.Fatalf("loaded: %+v", got) }
	other := target; other.KeyEnv = "OTHER"
	if loaded.Peek(other, 0) != fallback() { t.Fatal("key environment must isolate cache") }
}

func TestParseBoundariesAndExactID(t *testing.T) {
	cases := []struct { body, model string; want Limits; ok bool }{
		{`[{"id":"abc","max_model_len":4096,"max_output_tokens":1024}]`, "abc", Limits{Window: 4096, MaxOutput: 1024}, true},
		{`{"data":[{"id":"abc","context_window":1,"context_length":"2048","max_input_tokens":67108865}]}`, "abc", Limits{Window: 2048}, true},
		{`{"data":[{"id":"abc","top_provider":{"context_length":8192,"max_completion_tokens":"4096"}}]}`, "abc", Limits{Window: 8192, MaxOutput: 4096}, true},
		{`[{"id":"abc-extra","context_window":4096}]`, "abc", Limits{}, false},
		{`[{"id":"ABC","context_window":4096}]`, "abc", Limits{}, false},
		{`[{"id":"abc","context_window":1023}]`, "abc", Limits{}, false},
	}
	for _, tc := range cases {
		got, ok := parse([]byte(tc.body), tc.model)
		if got != tc.want || ok != tc.ok { t.Errorf("parse %s: %+v %v", tc.body, got, ok) }
	}
}

func TestRedirectAndResponseLimit(t *testing.T) {
	var leaked atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer destination.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cross/models": http.Redirect(w, r, destination.URL, http.StatusFound)
		case "/same/models": http.Redirect(w, r, "/actual", http.StatusFound)
		case "/actual": fmt.Fprint(w, `[{"id":"x","context_length":4096}]`)
		case "/large/models": fmt.Fprint(w, strings.Repeat(" ", maxResponse+1))
		default: http.Error(w, "error", http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	for _, tc := range []struct { path string; ok bool }{{"cross", false}, {"same", true}, {"large", false}, {"error", false}} {
		_, ok := discover(Target{BaseURL: server.URL + "/" + tc.path, Model: "x", APIKey: "secret"})
		if ok != tc.ok { t.Errorf("%s: %v", tc.path, ok) }
	}
	if leaked.Load() { t.Fatal("cross-origin redirect was followed") }
}

func TestSingleFlightTimeoutAndInvalidation(t *testing.T) {
	var requests atomic.Int32
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		started <- struct{}{}
		<-release
		fmt.Fprint(w, `[{"id":"x","context_window":4096}]`)
	}))
	defer server.Close()
	defer close(release)
	target := Target{BaseURL: server.URL, Model: "x"}
	r := NewResolver(Options{})
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() { defer wg.Done(); if got := r.Resolve(context.Background(), target, 0, 10*time.Millisecond); got != fallback() { t.Errorf("timed out: %+v", got) } }()
	}
	wg.Wait()
	<-started
	if requests.Load() != 1 { t.Fatalf("requests: %d", requests.Load()) }
	r.InvalidateAll()
	r.Prefetch(target)
	<-started
	if requests.Load() != 2 { t.Fatalf("requests after invalidation: %d", requests.Load()) }
}

func TestBadCacheAndNegativeCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("bad json"), 0600); err != nil { t.Fatal(err) }
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); http.Error(w, "no", http.StatusNotFound) }))
	defer server.Close()
	target := Target{BaseURL: server.URL, Model: "x"}
	r := NewResolver(Options{CachePath: path})
	for range 2 { if got := r.Resolve(context.Background(), target, 0, time.Second); got != fallback() { t.Fatalf("fallback: %+v", got) } }
	if requests.Load() != 1 { t.Fatalf("negative cache requests: %d", requests.Load()) }
}

func TestDiskCacheAge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	target := Target{BaseURL: "http://example.test", Model: "x"}
	cache := diskCache{Version: 1, Entries: map[string]entry{hashKey(target.Key()): {Limits: Limits{Window: 4096}, FetchedAt: time.Now().Add(-8 * 24 * time.Hour)}}}
	data, err := json.Marshal(cache); if err != nil { t.Fatal(err) }
	if err := os.WriteFile(path, data, 0600); err != nil { t.Fatal(err) }
	if got := NewResolver(Options{CachePath: path}).Peek(target, 0); got != fallback() { t.Fatalf("expired: %+v", got) }
}
