package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestXDGPathsAndDefaults(t *testing.T) {
	temp := t.TempDir()
	xdgConfig := filepath.Join(temp, "cfg")
	xdgData := filepath.Join(temp, "data")
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)
	t.Setenv("XDG_DATA_HOME", xdgData)

	cfgDir, err := userConfigDir()
	if err != nil {
		t.Fatalf("userConfigDir failed: %v", err)
	}
	if cfgDir != filepath.Join(xdgConfig, appDirName) {
		t.Fatalf("expected config dir %s, got %s", filepath.Join(xdgConfig, appDirName), cfgDir)
	}

	dataDir, err := userDataDir()
	if err != nil {
		t.Fatalf("userDataDir failed: %v", err)
	}
	if dataDir != filepath.Join(xdgData, appDirName) {
		t.Fatalf("expected data dir %s, got %s", filepath.Join(xdgData, appDirName), dataDir)
	}

	if got := defaultConfigPath(); got != filepath.Join(xdgConfig, appDirName, "config.json") {
		t.Fatalf("unexpected defaultConfigPath: %s", got)
	}
	if got := defaultCredentialPath(); got != filepath.Join(xdgData, appDirName, "credentials.json") {
		t.Fatalf("unexpected defaultCredentialPath: %s", got)
	}
}

func TestHomeFallbackPaths(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("HOME", temp)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")

	cfgDir, err := userConfigDir()
	if err != nil {
		t.Fatalf("userConfigDir failed: %v", err)
	}
	if cfgDir != filepath.Join(temp, ".config", appDirName) {
		t.Fatalf("expected ~/.config fallback, got %s", cfgDir)
	}

	dataDir, err := userDataDir()
	if err != nil {
		t.Fatalf("userDataDir failed: %v", err)
	}
	if dataDir != filepath.Join(temp, ".local", "share", appDirName) {
		t.Fatalf("expected ~/.local/share fallback, got %s", dataDir)
	}
}

func TestResolveDefaultCredentialPathLegacyFallback(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(temp, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(temp, "cfg"))

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd failed: %v", err)
	}
	workDir := filepath.Join(temp, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}
	defer func() { _ = os.Chdir(cwd) }()

	xdgCreds := defaultCredentialPath()
	if got := resolveDefaultCredentialPath(); got != xdgCreds {
		t.Fatalf("expected %s when neither exists, got %s", xdgCreds, got)
	}

	if err := os.WriteFile(legacyCredentialFile, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if got := resolveDefaultCredentialPath(); got != legacyCredentialFile {
		t.Fatalf("expected legacy fallback %s, got %s", legacyCredentialFile, got)
	}

	if err := os.MkdirAll(filepath.Dir(xdgCreds), 0o700); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.WriteFile(xdgCreds, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if got := resolveDefaultCredentialPath(); got != xdgCreds {
		t.Fatalf("expected XDG credentials %s to take precedence, got %s", xdgCreds, got)
	}
}

func TestConfigLoadingAndCLIOverrides(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("HOME", temp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(temp, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(temp, ".local", "share"))

	cfgPath := defaultConfigPath()
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	cfgJSON := `{
  "output_dir": "~/Music/SpotiRip",
  "credentials_path": "~/.local/share/spotirip-lossless/custom-creds.json",
  "audio_quality": "flac",
  "concurrent": 3,
  "on_duplicate": "replace",
  "lyrics": true,
  "verify": true
}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	options, err := parseArguments([]string{"--audio-quality", "ogg320", "https://open.spotify.com/track/5HNCy40Ni5BZJFw1TKzRsC"})
	if err != nil {
		t.Fatalf("parseArguments failed: %v", err)
	}
	if options.outputDir != filepath.Join(temp, "Music", "SpotiRip") {
		t.Fatalf("expected expanded outputDir, got %s", options.outputDir)
	}
	if options.credentialPath != filepath.Join(temp, ".local", "share", "spotirip-lossless", "custom-creds.json") {
		t.Fatalf("expected expanded credentialPath, got %s", options.credentialPath)
	}
	if options.audioQuality != "ogg320" {
		t.Fatalf("expected CLI override audioQuality=ogg320, got %s", options.audioQuality)
	}
	if options.concurrent != 3 || options.onDuplicate != "replace" || !options.lyrics || !options.verify {
		t.Fatalf("unexpected config-applied options: %+v", options)
	}
}

func TestConfigErrorsAndInitConfig(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(temp, "cfg"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(temp, "data"))

	if _, err := parseArguments([]string{"--config", filepath.Join(temp, "missing.json"), "--version"}); err == nil {
		t.Fatal("expected error for missing explicit --config")
	}

	badCfg := filepath.Join(temp, "bad.json")
	if err := os.WriteFile(badCfg, []byte(`{"audio_quality":"invalid"}`), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if _, err := parseArguments([]string{"--config", badCfg, "--version"}); err == nil {
		t.Fatal("expected error for invalid audio_quality in config")
	}

	initPath := filepath.Join(temp, "cfg", appDirName, "config.json")
	created, err := initUserConfig(initPath)
	if err != nil {
		t.Fatalf("initUserConfig failed: %v", err)
	}
	if !created {
		t.Fatal("expected initUserConfig to create file")
	}
	createdAgain, err := initUserConfig(initPath)
	if err != nil {
		t.Fatalf("second initUserConfig failed: %v", err)
	}
	if createdAgain {
		t.Fatal("expected second initUserConfig not to overwrite existing file")
	}

	creds := &credentials{Username: "tester", Data: []byte("secret"), DeviceID: "dev1"}
	credPath := defaultCredentialPath()
	if err := creds.save(credPath); err != nil {
		t.Fatalf("credentials.save failed: %v", err)
	}
	if _, err := os.Stat(credPath); err != nil {
		t.Fatalf("expected saved credentials at %s: %v", credPath, err)
	}
}
