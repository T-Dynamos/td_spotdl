package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (function roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

func TestDebugLogHTTPDiagnosticsAndRedaction(t *testing.T) {
	responses := map[string]struct {
		status      int
		contentType string
		body        string
	}{
		"/playplay/v1/key/abc":               {http.StatusTooManyRequests, "application/json", `{"error":"rate limited","access_token":"json-secret","nested":{"decryption_key":"key-secret"}}`},
		"/playplay/v1/key/text":              {http.StatusForbidden, "text/plain", "access_token=text-secret https://example.test/error?token=url-secret"},
		"/playplay/v1/key/binary":            {http.StatusForbidden, "application/x-protobuf", "binary-secret"},
		"/widevine-license/v1/audio/license": {http.StatusForbidden, "application/octet-stream", ""},
		"/login5/v3/login":                   {http.StatusOK, "application/json", `{"access_token":"response-secret"}`},
		"/success":                           {http.StatusOK, "text/plain", "normal response"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		response := responses[request.URL.Path]
		writer.Header().Set("Content-Type", response.contentType)
		writer.Header().Set("Retry-After", "120")
		writer.Header().Set("X-Request-Id", "request-123")
		writer.Header().Set("RateLimit-Remaining", "0")
		writer.Header().Set("Set-Cookie", "cookie-secret")
		writer.WriteHeader(response.status)
		_, _ = io.WriteString(writer, response.body)
	}))
	defer server.Close()

	logPath := filepath.Join(t.TempDir(), "debug.log")
	logger, err := openDebugLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	base := server.Client().Transport
	transport := &debugTransport{logger: logger, base: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/network-error" {
			return nil, errors.New("Post \"https://example.test/playplay/v1/key/abc?token=url-secret\": EOF")
		}
		return base.RoundTrip(request)
	})}
	for path, expected := range responses {
		request, err := http.NewRequest(http.MethodPost, server.URL+path+"?access_token=query-secret", strings.NewReader("request-secret-body"))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer request-secret")
		request.Header.Set("Client-Token", "client-secret")
		request.Header.Set("Cookie", "cookie-secret")
		request.Header.Set("Spotify-App-Version", "130800620")
		if path == "/widevine-license/v1/audio/license" {
			request.Body = io.NopCloser(strings.NewReader("request-secret-body"))
			request.ContentLength = 0
		}
		response, err := transport.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != expected.body {
			t.Fatalf("%s body changed to %q", path, body)
		}
	}
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/network-error?token=query-secret", nil)
	if _, err := transport.RoundTrip(request); err == nil {
		t.Fatal("expected network error")
	}
	logger.Printf("command_failed error=%q", fmt.Errorf("Bearer final-secret accessToken=final-token"))
	logger.ProtectPaths("/private/user", ".spotify-credentials.json", "links.txt")
	logger.Printf("file_error path=/private/user/downloads/file.flac credentials=.spotify-credentials.json input=links.txt")
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(data)
	for _, expected := range []string{
		"status=429", "status=403", "retry-after=\"120\"", "x-request-id=\"request-123\"",
		"ratelimit-remaining=\"0\"", "app_version=\"130800620\"", "duration_ms=",
		"request_body_bytes=19", "request_body_bytes=unknown", "error_body_bytes=0", "rate limited", "<redacted>",
		"http_request", "http_error", "command_failed", "<redacted-path>",
	} {
		if !strings.Contains(logText, expected) {
			t.Errorf("debug log does not contain %q:\n%s", expected, logText)
		}
	}
	for _, secret := range []string{
		"query-secret", "request-secret", "client-secret", "cookie-secret", "response-secret",
		"json-secret", "key-secret", "text-secret", "url-secret", "binary-secret", "final-secret",
		"final-token", "normal response", "/private/user", ".spotify-credentials.json", "links.txt",
	} {
		if strings.Contains(logText, secret) {
			t.Errorf("debug log contains secret %q:\n%s", secret, logText)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(logPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("debug log permissions = %o", info.Mode().Perm())
		}
	}
}

func TestDebugLogPathProtection(t *testing.T) {
	directory := t.TempDir()
	credentials := filepath.Join(directory, "credentials.json")
	wvd := filepath.Join(directory, "device.wvd")
	links := filepath.Join(directory, "links.txt")
	for _, path := range []string{credentials, wvd, links} {
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, options := range map[string]cliOptions{
		"credentials": {debugLog: credentials, credentialPath: credentials},
		"wvd":         {debugLog: wvd, wvdPath: wvd},
		"link list":   {debugLog: links, link: links},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateDebugLogPath(options); err == nil {
				t.Fatal("expected protected path error")
			}
			data, err := os.ReadFile(options.debugLog)
			if err != nil || string(data) != "keep" {
				t.Fatalf("protected file changed: %q, %v", data, err)
			}
		})
	}
	if err := validateDebugLogPath(cliOptions{debugLog: filepath.Join(directory, "debug.log"), credentialPath: credentials, wvdPath: wvd, link: links}); err != nil {
		t.Fatal(err)
	}
}

func TestDebugLogArguments(t *testing.T) {
	track := "https://open.spotify.com/track/2GxrNKugF82CnoRFbQfzPf"
	for _, arguments := range [][]string{{"--debug-log", "debug.log", track}, {"--debug-log=debug.log", track}} {
		options, err := parseArguments(arguments)
		if err != nil || options.debugLog != "debug.log" {
			t.Fatalf("debug arguments %v: %+v, %v", arguments, options, err)
		}
	}
	if _, err := parseArguments([]string{"--debug-log"}); err == nil {
		t.Fatal("expected missing debug log path error")
	}
}
