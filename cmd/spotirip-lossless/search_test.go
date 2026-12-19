package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	librespot "github.com/devgianlu/go-librespot"
	"github.com/devgianlu/go-librespot/spclient"
)

func TestLooksLikeSearchQuery(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{"daft punk instant crush", true},
		{"Bohemian Rhapsody", true},
		{"https://open.spotify.com/track/5HNCy40Ni5BZJFw1TKzRsC", false},
		{"spotify:track:5HNCy40Ni5BZJFw1TKzRsC", false},
		{"https://example.com/something", false},
		{"links.txt", false},
		{"./some/file", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := looksLikeSearchQuery(tc.input); got != tc.want {
			t.Errorf("looksLikeSearchQuery(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}
}

func TestSearchArgumentParsing(t *testing.T) {
	opts, err := parseArguments([]string{"-s", "daft punk instant crush", "--search-limit", "3", "--pick"})
	if err != nil {
		t.Fatalf("parseArguments(-s) failed: %v", err)
	}
	if opts.searchQuery != "daft punk instant crush" || opts.searchLimit != 3 || !opts.pickSearch {
		t.Fatalf("unexpected search options: %+v", opts)
	}

	opts2, err := parseArguments([]string{"daft punk instant crush"})
	if err != nil {
		t.Fatalf("parseArguments(positional query) failed: %v", err)
	}
	if opts2.searchQuery != "daft punk instant crush" || opts2.link != "" {
		t.Fatalf("expected positional query to become searchQuery, got %+v", opts2)
	}
}

func newTestSpclient(t *testing.T, server *httptest.Server) *spclient.Spclient {
	t.Helper()
	sp, err := spclient.NewSpclient(
		context.Background(),
		&librespot.NullLogger{},
		server.Client(),
		func(context.Context) string {
			u, _ := url.Parse(server.URL)
			return u.Host
		},
		func(context.Context, bool) (string, error) { return "test-token", nil },
		"device-1",
		"client-token-1",
	)
	if err != nil {
		t.Fatalf("NewSpclient failed: %v", err)
	}
	return sp
}

func TestSearchClientCacheAndRateLimit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
  "tracks": {
    "items": [
      {
        "id": "5HNCy40Ni5BZJFw1TKzRsC",
        "uri": "spotify:track:5HNCy40Ni5BZJFw1TKzRsC",
        "name": "Instant Crush",
        "duration_ms": 337560,
        "artists": [{"name": "Daft Punk"}, {"name": "Julian Casablancas"}],
        "album": {"name": "Random Access Memories"},
        "external_urls": {"spotify": "https://open.spotify.com/track/5HNCy40Ni5BZJFw1TKzRsC"}
      }
    ]
  }
}`))
	}))
	defer server.Close()

	sp := newTestSpclient(t, server)
	client := &searchClient{
		cache:       make(map[string][]searchTrackResult),
		endpoint:    server.URL,
		minInterval: 10 * time.Millisecond,
		maxJitter:   0,
	}

	results, err := client.SearchTracks(context.Background(), sp, server.Client(), "Daft Punk Instant Crush", 5)
	if err != nil {
		t.Fatalf("SearchTracks failed: %v", err)
	}
	if len(results) != 1 || results[0].Name != "Instant Crush" {
		t.Fatalf("unexpected search results: %+v", results)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 calls (1 retry after 429), got %d", calls.Load())
	}

	// Second normalized query should hit cache with 0 additional HTTP calls.
	cached, err := client.SearchTracks(context.Background(), sp, server.Client(), "  daft   punk instant crush ", 5)
	if err != nil {
		t.Fatalf("cached SearchTracks failed: %v", err)
	}
	if len(cached) != 1 || calls.Load() != 2 {
		t.Fatalf("expected cache hit without HTTP call, calls=%d", calls.Load())
	}
}

func TestSearchClientFailsFastOnLongRetryAfter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	sp := newTestSpclient(t, server)
	client := &searchClient{
		cache:       make(map[string][]searchTrackResult),
		endpoint:    server.URL,
		minInterval: 0,
		maxJitter:   0,
	}

	_, err := client.SearchTracks(context.Background(), sp, server.Client(), "anything", 5)
	if !errors.Is(err, errRateLimited) {
		t.Fatalf("expected errRateLimited, got %v", err)
	}
}

func TestPickBestSearchMatch(t *testing.T) {
	results := []searchTrackResult{
		{Name: "Instant Crush (Remix)", Artists: []string{"Someone Else"}},
		{Name: "Instant Crush", Artists: []string{"Daft Punk", "Julian Casablancas"}},
	}
	best, ok := pickBestSearchMatch("Daft Punk Instant Crush", results)
	if !ok || best.Name != "Instant Crush" {
		t.Fatalf("expected Instant Crush by Daft Punk, got %+v", best)
	}
}
