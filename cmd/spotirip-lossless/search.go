package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devgianlu/go-librespot/spclient"
)

const (
	spotifySearchURL      = "https://api.spotify.com/v1/search"
	defaultSearchLimit    = 5
	maxSearchLimit        = 10
	minSearchInterval     = 1800 * time.Millisecond
	maxSearchJitter       = 1700 * time.Millisecond
	maxSearchRetryAfter   = 30 * time.Second
	maxSearchResponseSize = 2 * 1024 * 1024
)

type searchTrackResult struct {
	ID         string
	URI        string
	URL        string
	Name       string
	Artists    []string
	Album      string
	DurationMs int64
	Explicit   bool
}

func (r searchTrackResult) ArtistString() string {
	if len(r.Artists) == 0 {
		return "Unknown Artist"
	}
	return strings.Join(r.Artists, ", ")
}

func (r searchTrackResult) DurationString() string {
	totalSecs := (r.DurationMs + 500) / 1000
	return fmt.Sprintf("%d:%02d", totalSecs/60, totalSecs%60)
}

type spotifySearchAPIResponse struct {
	Tracks struct {
		Items []struct {
			ID         string `json:"id"`
			URI        string `json:"uri"`
			Name       string `json:"name"`
			DurationMs int64  `json:"duration_ms"`
			Explicit   bool   `json:"explicit"`
			Artists    []struct {
				Name string `json:"name"`
			} `json:"artists"`
			Album struct {
				Name string `json:"name"`
			} `json:"album"`
			ExternalURLs struct {
				Spotify string `json:"spotify"`
			} `json:"external_urls"`
		} `json:"items"`
	} `json:"tracks"`
}

type searchClient struct {
	mu          sync.Mutex
	lastRequest time.Time
	cache       map[string][]searchTrackResult
	endpoint    string
	minInterval time.Duration
	maxJitter   time.Duration
}

func newSearchClient() *searchClient {
	return &searchClient{
		cache:       make(map[string][]searchTrackResult),
		endpoint:    spotifySearchURL,
		minInterval: minSearchInterval,
		maxJitter:   maxSearchJitter,
	}
}

func normalizeSearchQuery(query string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(query))), " ")
}

func looksLikeSearchQuery(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	if kind, _ := splitSpotifyLink(trimmed); kind != "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "spotify:") {
		return false
	}
	if strings.ContainsAny(trimmed, `/\`) || strings.HasSuffix(lower, ".txt") {
		return false
	}
	return true
}

func (c *searchClient) waitPacing(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	var wait time.Duration
	if !c.lastRequest.IsZero() && c.minInterval > 0 {
		elapsed := now.Sub(c.lastRequest)
		if elapsed < c.minInterval {
			wait = c.minInterval - elapsed
		}
	}
	if c.maxJitter > 0 {
		wait += randomJitter(c.maxJitter)
	}
	c.lastRequest = now.Add(wait)
	c.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func randomJitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return time.Duration(n.Int64())
}

func humanPause(ctx context.Context, base, jitter time.Duration) error {
	return sleepWithContext(ctx, base+randomJitter(jitter))
}

func (c *searchClient) SearchTracks(ctx context.Context, sp *spclient.Spclient, httpClient *http.Client, query string, limit int) ([]searchTrackResult, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, fmt.Errorf("search query cannot be empty")
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if limit > maxSearchLimit {
		limit = maxSearchLimit
	}

	cacheKey := fmt.Sprintf("%d:%s", limit, normalizeSearchQuery(trimmed))
	c.mu.Lock()
	if cached, ok := c.cache[cacheKey]; ok {
		c.mu.Unlock()
		return append([]searchTrackResult(nil), cached...), nil
	}
	c.mu.Unlock()

	params := url.Values{}
	params.Set("q", trimmed)
	params.Set("type", "track")
	params.Set("limit", strconv.Itoa(limit))
	requestURL := c.endpoint + "?" + params.Encode()

	forceToken := false
	for attempt := 0; attempt < 3; attempt++ {
		if err := c.waitPacing(ctx); err != nil {
			return nil, err
		}
		token, err := sp.GetAccessToken(ctx, forceToken)
		if err != nil {
			return nil, fmt.Errorf("search access token: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")

		resp, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt == 2 {
				return nil, fmt.Errorf("Spotify search: %w", err)
			}
			if err := sleepWithContext(ctx, time.Duration(attempt+1)*time.Second); err != nil {
				return nil, err
			}
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxSearchResponseSize+1))
		resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized && !forceToken {
			forceToken = true
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			delay := parseRetryAfterHeader(resp.Header.Get("Retry-After"))
			if delay > maxSearchRetryAfter {
				return nil, fmt.Errorf("%w (search Retry-After %s)", errRateLimited, delay)
			}
			if attempt == 2 {
				return nil, fmt.Errorf("%w (Spotify search HTTP 429)", errRateLimited)
			}
			if delay <= 0 {
				delay = time.Duration(1<<attempt)*2*time.Second + randomJitter(1000*time.Millisecond)
			} else {
				delay += randomJitter(500 * time.Millisecond)
			}
			ui.Warn("Search rate limited by Spotify; waiting %s before retry...", delay.Round(time.Second))
			if err := sleepWithContext(ctx, delay); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode >= 500 && attempt < 2 {
			if err := sleepWithContext(ctx, time.Duration(attempt+1)*1500*time.Millisecond); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Spotify search: HTTP %d", resp.StatusCode)
		}
		if readErr != nil {
			return nil, fmt.Errorf("Spotify search read: %w", readErr)
		}
		if len(body) > maxSearchResponseSize {
			return nil, fmt.Errorf("Spotify search response is too large")
		}

		var decoded spotifySearchAPIResponse
		if err := json.Unmarshal(body, &decoded); err != nil {
			return nil, fmt.Errorf("Spotify search response: %w", err)
		}
		results := make([]searchTrackResult, 0, len(decoded.Tracks.Items))
		for _, item := range decoded.Tracks.Items {
			artists := make([]string, 0, len(item.Artists))
			for _, a := range item.Artists {
				if a.Name != "" {
					artists = append(artists, a.Name)
				}
			}
			trackURL := item.ExternalURLs.Spotify
			if trackURL == "" && item.ID != "" {
				trackURL = "https://open.spotify.com/track/" + item.ID
			}
			results = append(results, searchTrackResult{
				ID:         item.ID,
				URI:        item.URI,
				URL:        trackURL,
				Name:       item.Name,
				Artists:    artists,
				Album:      item.Album.Name,
				DurationMs: item.DurationMs,
				Explicit:   item.Explicit,
			})
		}

		c.mu.Lock()
		c.cache[cacheKey] = append([]searchTrackResult(nil), results...)
		c.mu.Unlock()
		return results, nil
	}
	return nil, errRateLimited
}

func parseRetryAfterHeader(value string) time.Duration {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(trimmed); err == nil {
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func pickBestSearchMatch(query string, results []searchTrackResult) (searchTrackResult, bool) {
	if len(results) == 0 {
		return searchTrackResult{}, false
	}
	tokens := strings.Fields(normalizeSearchQuery(query))
	bestIdx := 0
	bestScore := -1
	for i, item := range results {
		haystack := normalizeSearchQuery(item.ArtistString() + " " + item.Name)
		score := len(results) - i // preserve Spotify's relevance as tie-breaker
		matched := 0
		for _, tok := range tokens {
			if strings.Contains(haystack, tok) {
				matched++
			}
		}
		score += matched * 10
		if strings.EqualFold(strings.TrimSpace(item.Name), strings.TrimSpace(query)) {
			score += 20
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	return results[bestIdx], true
}

func chooseSearchResult(query string, results []searchTrackResult, interactive bool) (searchTrackResult, error) {
	if len(results) == 0 {
		return searchTrackResult{}, fmt.Errorf("no Spotify tracks found for %q", query)
	}
	if !interactive || len(results) == 1 {
		best, _ := pickBestSearchMatch(query, results)
		return best, nil
	}
	fmt.Printf("Search results for %q:\n", query)
	for i, item := range results {
		fmt.Printf("  %d) %s — %s (%s) [%s]\n", i+1, item.ArtistString(), item.Name, item.DurationString(), item.Album)
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Print("Selection [1 = top match]: ")
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			return results[0], nil
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return results[0], nil
		}
		choice, err := strconv.Atoi(line)
		if err == nil && choice >= 1 && choice <= len(results) {
			return results[choice-1], nil
		}
		fmt.Printf("Enter a number from 1 to %d.\n", len(results))
	}
}
