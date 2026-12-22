package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFormatBytesAndETA(t *testing.T) {
	if got := formatBytes(512); got != "512 B" {
		t.Fatalf("unexpected formatBytes(512): %s", got)
	}
	if got := formatBytes(2048); got != "2 KB" {
		t.Fatalf("unexpected formatBytes(2048): %s", got)
	}
	if got := formatBytes(5 * 1024 * 1024); got != "5.0 MB" {
		t.Fatalf("unexpected formatBytes(5MB): %s", got)
	}
	if got := formatETA(50, 100, 10); got != "0:10" {
		t.Fatalf("unexpected formatETA: %s", got)
	}
	if got := formatETA(100, 100, 10); got != "0:00" {
		t.Fatalf("unexpected formatETA at 100%%: %s", got)
	}
}

func TestUIOutputAndProgress(t *testing.T) {
	var out, errOut bytes.Buffer
	testUI := &terminalUI{
		out:          &out,
		errOut:       &errOut,
		isTTY:        true,
		colorEnabled: false,
	}

	testUI.Panel("Summary", []string{"Tracks: 3", "Status: OK"})
	panelText := out.String()
	if !strings.Contains(panelText, "╭─ Summary") || !strings.Contains(panelText, "│ Tracks: 3") || !strings.Contains(panelText, "╰") {
		t.Fatalf("unexpected panel output:\n%s", panelText)
	}

	out.Reset()
	testUI.Success("Done")
	if !strings.Contains(out.String(), "✓ Done") {
		t.Fatalf("unexpected success output: %q", out.String())
	}

	testUI.ErrorLine("Failed")
	if !strings.Contains(errOut.String(), "✗ Failed") {
		t.Fatalf("unexpected error output: %q", errOut.String())
	}

	bar := testUI.NewByteProgress("FLAC", 1000, 0)
	var sink bytes.Buffer
	pw := &progressWriter{writer: &sink, bar: bar}
	if _, err := pw.Write(make([]byte, 500)); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	line := bar.renderLine(2 * time.Second)
	if !strings.Contains(line, "FLAC") || !strings.Contains(line, "50%") || !strings.Contains(line, "━") {
		t.Fatalf("unexpected progress bar line: %q", line)
	}
	out.Reset()
	bar.Finish()
	if !strings.Contains(out.String(), "100%") {
		t.Fatalf("expected 100%% on Finish, got %q", out.String())
	}

	out.Reset()
	waitBar := testUI.NewTimeProgress("Rate-limit wait", 5*time.Second)
	waitBar.Set(int64(2 * time.Second))
	if got := waitBar.renderLine(time.Second); !strings.Contains(got, "0:02/0:05") || !strings.Contains(got, "0:03 remaining") {
		t.Fatalf("unexpected wait progress line: %q", got)
	}
	waitBar.Stop()
	if !strings.Contains(out.String(), "40%") || strings.Contains(out.String(), "100%") {
		t.Fatalf("stopped wait should preserve partial progress, got %q", out.String())
	}

	activityBar := testUI.NewActivityProgress("Track metadata")
	if got := activityBar.renderLine(3 * time.Second); !strings.Contains(got, "Track metadata") || !strings.Contains(got, "0:03 elapsed") {
		t.Fatalf("unexpected activity progress line: %q", got)
	}
}

func TestUIUsesCategoryColors(t *testing.T) {
	var out, errOut bytes.Buffer
	colorUI := &terminalUI{
		out:          &out,
		errOut:       &errOut,
		isTTY:        true,
		colorEnabled: true,
	}

	colorUI.Info("Queued")
	if !strings.Contains(out.String(), ansiBlue+"Queued"+ansiReset) {
		t.Fatalf("info text should be blue: %q", out.String())
	}
	out.Reset()
	colorUI.Panel("Summary", []string{"Succeeded: 1", "Failed: 2"})
	if !strings.Contains(out.String(), ansiGreen+" 1"+ansiReset) || !strings.Contains(out.String(), ansiRed+" 2"+ansiReset) {
		t.Fatalf("panel statuses should use success/error colors: %q", out.String())
	}
}
