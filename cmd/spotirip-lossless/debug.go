package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const maxDebugErrorBody = 4096

var (
	debugURLPattern    = regexp.MustCompile(`https?://[^\s<>"']+`)
	debugBearerPattern = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]+`)
	debugSecretPattern = regexp.MustCompile(`(?i)(access[_-]?token|client[_-]?token|refresh[_-]?token|authorization|password|secret|username|device[_-]?id)("?\s*[:=]\s*"?)[^,"&\s}]+`)
)

type debugLogger struct {
	file       *os.File
	log        *log.Logger
	redactions []string
}

func openDebugLog(path string) (*debugLogger, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return nil, err
	}
	return &debugLogger{file: file, log: log.New(file, "", log.LstdFlags|log.Lmicroseconds|log.LUTC)}, nil
}

func (l *debugLogger) Printf(format string, args ...any) {
	if l != nil {
		text := redactDebugText(fmt.Sprintf(format, args...))
		for _, path := range l.redactions {
			text = strings.ReplaceAll(text, path, "<redacted-path>")
		}
		l.log.Print(text)
	}
}

func (l *debugLogger) ProtectPaths(paths ...string) {
	for _, path := range paths {
		if path == "" || path == "." || path == ".." || path == "downloads" || path == string(filepath.Separator) {
			continue
		}
		if absolute, err := filepath.Abs(path); err == nil {
			l.redactions = append(l.redactions, absolute)
		}
		l.redactions = append(l.redactions, path)
	}
	sort.Slice(l.redactions, func(i, j int) bool { return len(l.redactions[i]) > len(l.redactions[j]) })
}

func (l *debugLogger) Close() error {
	if l == nil {
		return nil
	}
	return l.file.Close()
}

func sameFilePath(first, second string) bool {
	if first == "" || second == "" {
		return false
	}
	firstAbs, firstErr := filepath.Abs(first)
	secondAbs, secondErr := filepath.Abs(second)
	if firstErr == nil && secondErr == nil && firstAbs == secondAbs {
		return true
	}
	firstInfo, firstErr := os.Stat(first)
	secondInfo, secondErr := os.Stat(second)
	return firstErr == nil && secondErr == nil && os.SameFile(firstInfo, secondInfo)
}

func validateDebugLogPath(options cliOptions) error {
	if options.debugLog == "" {
		return nil
	}
	protected := []string{options.credentialPath, options.wvdPath}
	if kind, _ := splitSpotifyLink(options.link); kind == "" {
		protected = append(protected, options.link)
	}
	for _, path := range protected {
		if sameFilePath(options.debugLog, path) {
			return fmt.Errorf("debug log must not overwrite %s", path)
		}
	}
	return nil
}

func redactDebugURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "<redacted-url>"
	}
	parsed.User = nil
	parsed.Fragment = ""
	if parsed.RawQuery != "" {
		parsed.RawQuery = "redacted"
	}
	return parsed.String()
}

func redactDebugText(text string) string {
	text = debugURLPattern.ReplaceAllStringFunc(text, redactDebugURL)
	text = debugBearerPattern.ReplaceAllString(text, "${1}<redacted>")
	return debugSecretPattern.ReplaceAllString(text, "${1}${2}<redacted>")
}

func sensitiveDebugKey(key string) bool {
	key = strings.NewReplacer("-", "", "_", "", ".", "").Replace(strings.ToLower(key))
	if key == "key" || strings.HasSuffix(key, "key") {
		return true
	}
	for _, part := range []string{"token", "secret", "credential", "license", "authorization", "cookie", "challenge", "pssh", "signature", "username", "deviceid", "email"} {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}

func redactDebugJSON(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if sensitiveDebugKey(key) {
				value[key] = "<redacted>"
			} else {
				value[key] = redactDebugJSON(child)
			}
		}
	case []any:
		for index, child := range value {
			value[index] = redactDebugJSON(child)
		}
	case string:
		return redactDebugText(value)
	}
	return value
}

type debugTransport struct {
	base   http.RoundTripper
	logger *debugLogger
}

type debugReplayBody struct {
	io.Reader
	io.Closer
}

func diagnosticLicensePath(path string) bool {
	return strings.HasPrefix(path, "/playplay/") || strings.Contains(path, "/widevine-license/")
}

func diagnosticHeaderFields(header http.Header) string {
	var fields []string
	for name, values := range header {
		name = strings.ToLower(name)
		if name == "retry-after" || name == "cf-ray" || name == "x-cache" || strings.Contains(name, "request-id") || strings.HasPrefix(name, "ratelimit-") || strings.HasPrefix(name, "x-ratelimit-") {
			fields = append(fields, fmt.Sprintf("%s=%q", name, strings.Join(values, ",")))
		}
	}
	sort.Strings(fields)
	return strings.Join(fields, " ")
}

func debugErrorBody(response *http.Response) string {
	if response.StatusCode < 400 || !diagnosticLicensePath(response.Request.URL.Path) {
		return ""
	}
	originalBody := response.Body
	data, readErr := io.ReadAll(io.LimitReader(originalBody, maxDebugErrorBody+1))
	response.Body = &debugReplayBody{Reader: io.MultiReader(bytes.NewReader(data), originalBody), Closer: originalBody}
	result := fmt.Sprintf("error_body_bytes=%d", len(data))
	if readErr != nil {
		result += fmt.Sprintf(" error_body_read=%q", redactDebugText(readErr.Error()))
	}
	if len(data) > maxDebugErrorBody {
		data = data[:maxDebugErrorBody]
		result += " error_body_truncated=true"
	}
	if len(data) == 0 {
		return result
	}
	contentType := response.Header.Get("Content-Type")
	isJSON := strings.HasPrefix(contentType, "application/json")
	isText := isJSON || strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, "xml") || strings.Contains(contentType, "x-www-form-urlencoded")
	if !isText {
		return result + fmt.Sprintf(" error_body=%q", fmt.Sprintf("<%s>", contentType))
	}
	if isJSON {
		var value any
		if json.Unmarshal(data, &value) == nil {
			redacted, _ := json.Marshal(redactDebugJSON(value))
			return result + fmt.Sprintf(" error_body=%s", redacted)
		}
	}
	return result + fmt.Sprintf(" error_body=%q", redactDebugText(string(data)))
}

func (transport *debugTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	base := transport.base
	if base == nil {
		base = http.DefaultTransport
	}
	started := time.Now()
	transport.logger.Printf("http_request method=%s url=%s", request.Method, redactDebugURL(request.URL.String()))
	response, err := base.RoundTrip(request)
	fields := fmt.Sprintf("method=%s url=%s duration_ms=%d", request.Method, redactDebugURL(request.URL.String()), time.Since(started).Milliseconds())
	if request.Body != nil && request.ContentLength == 0 {
		fields += " request_body_bytes=unknown"
	} else if request.ContentLength > 0 {
		fields += fmt.Sprintf(" request_body_bytes=%d", request.ContentLength)
	}
	if version := request.Header.Get("Spotify-App-Version"); version != "" {
		fields += fmt.Sprintf(" app_version=%q", version)
	}
	if err != nil {
		transport.logger.Printf("http_error %s error=%q", fields, err)
		return response, err
	}
	fields += fmt.Sprintf(" status=%d", response.StatusCode)
	if contentType := response.Header.Get("Content-Type"); contentType != "" {
		fields += fmt.Sprintf(" content_type=%q", contentType)
	}
	if headers := diagnosticHeaderFields(response.Header); headers != "" {
		fields += " " + headers
	}
	if body := debugErrorBody(response); body != "" {
		fields += " " + body
	}
	transport.logger.Printf("http_response %s", fields)
	return response, nil
}
