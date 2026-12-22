package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiRed     = "\x1b[31m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiBlue    = "\x1b[34m"
	ansiMagenta = "\x1b[35m"
	ansiCyan    = "\x1b[36m"
	ansiGray    = "\x1b[90m"
)

type terminalUI struct {
	mu           sync.Mutex
	out          io.Writer
	errOut       io.Writer
	isTTY        bool
	colorEnabled bool
	activeBar    bool
}

var ui = newTerminalUI(os.Stdout, os.Stderr)

func newTerminalUI(out, errOut io.Writer) *terminalUI {
	isTTY := isTerminalWriter(out)
	noColor := os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb"
	return &terminalUI{
		out:          out,
		errOut:       errOut,
		isTTY:        isTTY,
		colorEnabled: isTTY && !noColor,
	}
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

func (t *terminalUI) style(code, text string) string {
	if !t.colorEnabled {
		return text
	}
	return code + text + ansiReset
}

func (t *terminalUI) clearActiveBarLocked() {
	if t.activeBar && t.isTTY {
		fmt.Fprint(t.out, "\r\x1b[2K")
		t.activeBar = false
	}
}

func (t *terminalUI) Info(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearActiveBarLocked()
	msg := fmt.Sprintf(format, args...)
	badge := t.style(ansiBold+ansiCyan, "•")
	fmt.Fprintf(t.out, "%s %s\n", badge, t.style(ansiBlue, msg))
}

func (t *terminalUI) Success(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearActiveBarLocked()
	msg := fmt.Sprintf(format, args...)
	badge := t.style(ansiBold+ansiGreen, "✓")
	fmt.Fprintf(t.out, "%s %s\n", badge, t.style(ansiGreen, msg))
}

func (t *terminalUI) Warn(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearActiveBarLocked()
	msg := fmt.Sprintf(format, args...)
	badge := t.style(ansiBold+ansiYellow, "!")
	fmt.Fprintf(t.out, "%s %s\n", badge, t.style(ansiYellow, msg))
}

func (t *terminalUI) ErrorLine(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearActiveBarLocked()
	msg := fmt.Sprintf(format, args...)
	badge := t.style(ansiBold+ansiRed, "✗")
	fmt.Fprintf(t.errOut, "%s %s\n", badge, t.style(ansiRed, msg))
}

func (t *terminalUI) Panel(title string, lines []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearActiveBarLocked()

	maxWidth := utf8.RuneCountInString(title) + 2
	for _, line := range lines {
		if w := utf8.RuneCountInString(line); w > maxWidth {
			maxWidth = w
		}
	}
	if maxWidth < 36 {
		maxWidth = 36
	}
	if maxWidth > 78 {
		maxWidth = 78
	}

	topBorder := "╭─ " + title + " " + strings.Repeat("─", max(1, maxWidth-utf8.RuneCountInString(title)-1)) + "╮"
	bottomBorder := "╰" + strings.Repeat("─", maxWidth+2) + "╯"

	fmt.Fprintln(t.out, t.style(ansiBold+ansiCyan, topBorder))
	for _, line := range lines {
		pad := maxWidth - utf8.RuneCountInString(line)
		if pad < 0 {
			pad = 0
		}
		fmt.Fprintf(t.out, "%s %s%s %s\n",
			t.style(ansiCyan, "│"),
			t.stylePanelLine(line),
			strings.Repeat(" ", pad),
			t.style(ansiCyan, "│"),
		)
	}
	fmt.Fprintln(t.out, t.style(ansiCyan, bottomBorder))
}

func (t *terminalUI) stylePanelLine(line string) string {
	key, value, ok := strings.Cut(line, ":")
	if !ok {
		return line
	}
	valueColor := ansiBlue
	switch strings.TrimSpace(key) {
	case "Succeeded":
		valueColor = ansiGreen
	case "Failed":
		valueColor = ansiRed
	case "Not started":
		valueColor = ansiYellow
	}
	return t.style(ansiBold+ansiCyan, strings.TrimSpace(key)+":") +
		t.style(valueColor, value)
}

type progressBar struct {
	ui        *terminalUI
	label     string
	total     int64
	current   int64
	unit      string // "bytes" or "items"
	started   time.Time
	lastDraw  time.Time
	width     int
	completed bool
}

func (t *terminalUI) NewByteProgress(label string, total int64, initial int64) *progressBar {
	return &progressBar{
		ui:      t,
		label:   label,
		total:   total,
		current: initial,
		unit:    "bytes",
		started: time.Now(),
		width:   26,
	}
}

func (t *terminalUI) NewItemProgress(label string, total int) *progressBar {
	return &progressBar{
		ui:      t,
		label:   label,
		total:   int64(total),
		current: 0,
		unit:    "items",
		started: time.Now(),
		width:   26,
	}
}

func (t *terminalUI) NewTimeProgress(label string, total time.Duration) *progressBar {
	return &progressBar{
		ui:      t,
		label:   label,
		total:   int64(total),
		unit:    "time",
		started: time.Now(),
		width:   26,
	}
}

func (t *terminalUI) NewActivityProgress(label string) *progressBar {
	return &progressBar{
		ui:      t,
		label:   label,
		unit:    "activity",
		started: time.Now(),
		width:   26,
	}
}

func (p *progressBar) Set(current int64) {
	if p == nil {
		return
	}
	p.ui.mu.Lock()
	defer p.ui.mu.Unlock()
	p.current = current
	p.drawLocked(false)
}

func (p *progressBar) Add(delta int64) {
	if p == nil {
		return
	}
	p.ui.mu.Lock()
	defer p.ui.mu.Unlock()
	p.current += delta
	p.drawLocked(false)
}

func (p *progressBar) Finish() {
	if p == nil {
		return
	}
	p.ui.mu.Lock()
	defer p.ui.mu.Unlock()
	if p.completed {
		return
	}
	p.completed = true
	if p.total > 0 && p.current < p.total {
		p.current = p.total
	}
	p.drawLocked(true)
}

func (p *progressBar) Stop() {
	if p == nil {
		return
	}
	p.ui.mu.Lock()
	defer p.ui.mu.Unlock()
	if p.completed {
		return
	}
	p.completed = true
	p.drawLocked(true)
}

func (p *progressBar) drawLocked(force bool) {
	if !p.ui.isTTY {
		if force {
			fmt.Fprintf(p.ui.out, "  %s: %s\n", p.label, p.formatMetrics(time.Since(p.started)))
		}
		return
	}
	now := time.Now()
	if !force && now.Sub(p.lastDraw) < 80*time.Millisecond {
		return
	}
	p.lastDraw = now

	line := p.renderLine(now.Sub(p.started))
	if force {
		fmt.Fprintf(p.ui.out, "\r\x1b[2K%s\n", line)
		p.ui.activeBar = false
		return
	}
	fmt.Fprintf(p.ui.out, "\r\x1b[2K%s", line)
	p.ui.activeBar = true
}

func (p *progressBar) renderLine(elapsed time.Duration) string {
	label := p.ui.style(ansiBold+ansiCyan, p.label)
	if p.total <= 0 {
		return fmt.Sprintf("  %s %s", label, p.ui.style(ansiGray, p.formatMetrics(elapsed)))
	}
	ratio := float64(p.current) / float64(p.total)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	filled := int(ratio * float64(p.width))
	if filled > p.width {
		filled = p.width
	}
	empty := p.width - filled

	filledBar := p.ui.style(ansiMagenta, strings.Repeat("━", filled))
	emptyBar := p.ui.style(ansiGray, strings.Repeat("━", empty))
	pct := p.ui.style(ansiBold+ansiGreen, fmt.Sprintf("%3d%%", int(ratio*100)))
	metrics := p.ui.style(ansiGray, p.formatMetrics(elapsed))

	return fmt.Sprintf("  %s %s%s %s %s", label, filledBar, emptyBar, pct, metrics)
}

func (p *progressBar) formatMetrics(elapsed time.Duration) string {
	secs := elapsed.Seconds()
	if p.unit == "time" {
		total := time.Duration(p.total)
		current := time.Duration(p.current)
		if current > total {
			current = total
		}
		return fmt.Sprintf("• %s/%s • %s remaining", formatDuration(current), formatDuration(total), formatDuration(total-current))
	}
	if p.unit == "activity" {
		return fmt.Sprintf("• %s elapsed", formatDuration(elapsed))
	}
	if p.unit == "bytes" {
		curStr := formatBytes(p.current)
		var speedStr string
		if secs > 0.1 {
			speedStr = formatBytes(int64(float64(p.current)/secs)) + "/s"
		} else {
			speedStr = "-- B/s"
		}
		if p.total > 0 {
			totStr := formatBytes(p.total)
			etaStr := formatETA(p.current, p.total, secs)
			return fmt.Sprintf("• %s/%s • %s • ETA %s", curStr, totStr, speedStr, etaStr)
		}
		return fmt.Sprintf("• %s • %s", curStr, speedStr)
	}
	if p.total > 0 {
		etaStr := formatETA(p.current, p.total, secs)
		return fmt.Sprintf("• %d/%d • ETA %s", p.current, p.total, etaStr)
	}
	return fmt.Sprintf("• %d", p.current)
}

func formatDuration(d time.Duration) string {
	seconds := int(d.Round(time.Second).Seconds())
	if seconds < 0 {
		seconds = 0
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func waitWithProgress(ctx context.Context, label string, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	bar := ui.NewTimeProgress(label, d)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(d)
	defer timer.Stop()
	started := time.Now()
	for {
		select {
		case <-ctx.Done():
			bar.Set(int64(time.Since(started)))
			bar.Stop()
			return ctx.Err()
		case <-timer.C:
			bar.Set(int64(d))
			bar.Finish()
			return nil
		case <-ticker.C:
			bar.Set(int64(time.Since(started)))
		}
	}
}

func withActivityProgress(label string, action func() error) error {
	bar := ui.NewActivityProgress(label)
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				bar.Set(int64(time.Since(bar.started)))
			}
		}
	}()
	defer func() {
		close(done)
		<-stopped
		bar.Stop()
	}()
	return action()
}

func formatBytes(n int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return fmt.Sprintf("%.2f GB", float64(n)/float64(gb))
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.0f KB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatETA(current, total int64, elapsedSecs float64) string {
	if current <= 0 || total <= current || elapsedSecs <= 0.1 {
		if total > 0 && current >= total {
			return "0:00"
		}
		return "--:--"
	}
	rate := float64(current) / elapsedSecs
	if rate <= 0 {
		return "--:--"
	}
	rem := int(float64(total-current) / rate)
	if rem < 0 {
		rem = 0
	}
	mins := rem / 60
	secs := rem % 60
	return fmt.Sprintf("%d:%02d", mins, secs)
}

type progressWriter struct {
	writer io.Writer
	bar    *progressBar
}

func (w *progressWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	if n > 0 && w.bar != nil {
		w.bar.Add(int64(n))
	}
	return n, err
}
