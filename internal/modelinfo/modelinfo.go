// Package modelinfo discovers model context limits without blocking callers on network I/O.
package modelinfo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultWindow = 32768

const (
	freshFor = 24 * time.Hour
	usableFor = 7 * 24 * time.Hour
	negativeFor = 10 * time.Minute
	maxResponse = 8 << 20
)

type Limits struct {
	Window, MaxInput, MaxOutput int
	Source string
}

type Target struct {
	BaseURL, Model, APIKey, KeyEnv string
}

func (t Target) Key() string {
	return strings.TrimRight(t.BaseURL, "/") + "\x00" + t.Model + "\x00" + t.KeyEnv
}

type Options struct {
	CachePath string
	OnUpdate func(string)
}

type entry struct {
	Limits Limits `json:"limits"`
	FetchedAt time.Time `json:"fetched_at"`
}

type diskCache struct {
	Version int `json:"version"`
	Entries map[string]entry `json:"entries"`
}

type call struct { done chan struct{} }

type Resolver struct {
	mu sync.Mutex
	diskMu sync.Mutex
	entries map[string]entry
	negative map[string]time.Time
	inflight map[string]*call
	generation uint64
	options Options
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func NewResolver(o Options) *Resolver {
	r := &Resolver{entries: make(map[string]entry), negative: make(map[string]time.Time), inflight: make(map[string]*call), options: o}
	if o.CachePath != "" {
		if f, err := os.Open(o.CachePath); err == nil {
			defer f.Close()
			var cache diskCache
			if json.NewDecoder(io.LimitReader(f, maxResponse)).Decode(&cache) == nil && cache.Version == 1 {
				now := time.Now()
				for key, value := range cache.Entries {
					if len(key) == 64 && validEntry(value, now) {
						value.Limits.Source = "cache"
						r.entries[key] = value
					}
				}
			}
		}
	}
	return r
}

func validNumber(n int) bool { return n >= 1024 && n <= 1<<26 }

func validEntry(e entry, now time.Time) bool {
	return !e.FetchedAt.IsZero() && !e.FetchedAt.After(now) && now.Sub(e.FetchedAt) < usableFor &&
		(e.Limits.Window == 0 || validNumber(e.Limits.Window)) &&
		(e.Limits.MaxInput == 0 || validNumber(e.Limits.MaxInput)) &&
		(e.Limits.MaxOutput == 0 || validNumber(e.Limits.MaxOutput)) &&
		(e.Limits.Window != 0 || e.Limits.MaxInput != 0 || e.Limits.MaxOutput != 0)
}

func fallback() Limits { return Limits{Window: DefaultWindow, Source: "default"} }

func (r *Resolver) peekLocked(key string, now time.Time) (Limits, bool) {
	if e, ok := r.entries[key]; ok && validEntry(e, now) {
		fresh := now.Sub(e.FetchedAt) < freshFor
		if !fresh { e.Limits.Source = "cache" }
		return e.Limits, fresh
	}
	return fallback(), false
}

func (r *Resolver) Peek(t Target, configured int) Limits {
	if configured > 0 { return Limits{Window: configured, Source: "config"} }
	r.mu.Lock()
	defer r.mu.Unlock()
	limits, _ := r.peekLocked(hashKey(t.Key()), time.Now())
	return limits
}

// start returns the active call, if a refresh is needed and allowed.
func (r *Resolver) start(t Target) *call {
	key := hashKey(t.Key())
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if _, fresh := r.peekLocked(key, now); fresh { return nil }
	if c := r.inflight[key]; c != nil { return c }
	if until := r.negative[key]; now.Before(until) { return nil }
	c := &call{done: make(chan struct{})}
	r.inflight[key] = c
	generation := r.generation
	go r.fetch(t, key, generation, c)
	return c
}

func (r *Resolver) Prefetch(t Target) { r.start(t) }

func (r *Resolver) Resolve(ctx context.Context, t Target, configured int, wait time.Duration) Limits {
	if configured > 0 { return Limits{Window: configured, Source: "config"} }
	c := r.start(t)
	if c != nil && wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select { case <-c.done: case <-timer.C: case <-ctx.Done(): }
	}
	return r.Peek(t, 0)
}

func (r *Resolver) fetch(t Target, key string, generation uint64, c *call) {
	limits, ok := discover(t)
	r.mu.Lock()
	current := generation == r.generation && r.inflight[key] == c
	if current {
		delete(r.inflight, key)
		if ok {
			limits.Source = "gateway"
			r.entries[key] = entry{Limits: limits, FetchedAt: time.Now()}
			delete(r.negative, key)
		} else {
			r.negative[key] = time.Now().Add(negativeFor)
		}
	}
	close(c.done)
	r.mu.Unlock()
	if current {
		if ok { r.save() }
		if r.options.OnUpdate != nil { r.options.OnUpdate(t.Key()) }
	}
}

func (r *Resolver) InvalidateAll() {
	r.mu.Lock()
	r.generation++
	r.entries = make(map[string]entry)
	r.negative = make(map[string]time.Time)
	r.inflight = make(map[string]*call)
	r.mu.Unlock()
	r.save()
}

func (r *Resolver) save() {
	if r.options.CachePath == "" { return }
	r.diskMu.Lock()
	defer r.diskMu.Unlock()
	r.mu.Lock()
	entries := make(map[string]entry, len(r.entries))
	for key, value := range r.entries { entries[key] = value }
	r.mu.Unlock()
	data, err := json.Marshal(diskCache{Version: 1, Entries: entries})
	if err != nil { return }
	dir := filepath.Dir(r.options.CachePath)
	if os.MkdirAll(dir, 0700) != nil { return }
	f, err := os.CreateTemp(dir, ".models-*")
	if err != nil { return }
	name := f.Name()
	defer os.Remove(name)
	if f.Chmod(0600) != nil { f.Close(); return }
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil || closeErr != nil { return }
	_ = os.Rename(name, r.options.CachePath)
}

func discover(t Target) (Limits, bool) {
	base, err := url.Parse(strings.TrimRight(t.BaseURL, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil { return Limits{}, false }
	base.Path = strings.TrimRight(base.Path, "/") + "/models"
	base.RawPath = ""
	base.Fragment = ""
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil { return Limits{}, false }
	req.Header.Set("Accept", "application/json")
	if t.APIKey != "" { req.Header.Set("Authorization", "Bearer "+t.APIKey) }
	client := &http.Client{Timeout: 5*time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || !sameOrigin(via[0].URL, req.URL) { return http.ErrUseLastResponse }
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil { return Limits{}, false }
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 { return Limits{}, false }
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(body) > maxResponse { return Limits{}, false }
	return parse(body, t.Model)
}

func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" { return p }
		if strings.EqualFold(u.Scheme, "https") { return "443" }
		return "80"
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func parse(body []byte, model string) (Limits, bool) {
	var items []map[string]json.RawMessage
	if json.Unmarshal(body, &items) != nil {
		var envelope struct { Data []map[string]json.RawMessage `json:"data"` }
		if json.Unmarshal(body, &envelope) != nil { return Limits{}, false }
		items = envelope.Data
	}
	for _, item := range items {
		var id string
		if json.Unmarshal(item["id"], &id) != nil || id != model { continue }
		var top map[string]json.RawMessage
		_ = json.Unmarshal(item["top_provider"], &top)
		first := func(values ...json.RawMessage) int {
			for _, raw := range values {
				text := string(raw)
				if len(text) > 0 && text[0] == '"' {
					if json.Unmarshal(raw, &text) != nil { continue }
				}
				n, err := strconv.ParseInt(text, 10, 64)
				if err == nil && n >= 1024 && n <= 1<<26 { return int(n) }
			}
			return 0
		}
		limits := Limits{
			Window: first(item["context_window"], item["context_length"], item["max_context_length"], item["max_model_len"], top["context_length"]),
			MaxInput: first(item["max_input_tokens"]),
			MaxOutput: first(item["max_output_tokens"], item["max_completion_tokens"], top["max_completion_tokens"]),
		}
		return limits, limits.Window != 0 || limits.MaxInput != 0 || limits.MaxOutput != 0
	}
	return Limits{}, false
}
