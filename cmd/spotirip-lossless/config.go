package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	appDirName           = "spotirip-lossless"
	legacyCredentialFile = ".spotify-credentials.json"
)

type userConfig struct {
	OutputDir      string `json:"output_dir,omitempty"`
	CredentialPath string `json:"credentials_path,omitempty"`
	WVDPath        string `json:"wvd_path,omitempty"`
	Concurrent     int    `json:"concurrent,omitempty"`
	OnDuplicate    string `json:"on_duplicate,omitempty"`
	AudioQuality   string `json:"audio_quality,omitempty"`
	VideoQuality   int    `json:"video_quality,omitempty"`
	OutputTemplate string `json:"output_template,omitempty"`
	Lyrics         *bool  `json:"lyrics,omitempty"`
	Subtitles      *bool  `json:"subtitles,omitempty"`
	Verify         *bool  `json:"verify,omitempty"`
	Video          *bool  `json:"video,omitempty"`
	VideoOnly      *bool  `json:"video_only,omitempty"`
	UpdateManifest string `json:"update_manifest,omitempty"`
}

func userConfigDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, appDirName), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, appDirName), nil
}

func userDataDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, appDirName), nil
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, appDirName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", appDirName), nil
}

func defaultConfigPath() string {
	dir, err := userConfigDir()
	if err != nil {
		return "spotirip-lossless.json"
	}
	return filepath.Join(dir, "config.json")
}

func defaultCredentialPath() string {
	dir, err := userDataDir()
	if err != nil {
		return legacyCredentialFile
	}
	return filepath.Join(dir, "credentials.json")
}

func resolveDefaultCredentialPath() string {
	xdgPath := defaultCredentialPath()
	if _, err := os.Stat(xdgPath); err == nil {
		return xdgPath
	}
	if _, err := os.Stat(legacyCredentialFile); err == nil {
		return legacyCredentialFile
	}
	return xdgPath
}

func resolveDefaultWVDPath() string {
	dir, err := userDataDir()
	if err != nil {
		return ""
	}
	candidate := filepath.Join(dir, "device.wvd")
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	return ""
}

func expandHomePath(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func loadUserConfig(path string) (userConfig, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return userConfig{}, false, nil
	}
	if err != nil {
		return userConfig{}, false, err
	}
	var cfg userConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return userConfig{}, false, fmt.Errorf("invalid config file %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return userConfig{}, false, fmt.Errorf("invalid config file %s: %w", path, err)
	}
	return cfg, true, nil
}

func (c userConfig) validate() error {
	if c.Concurrent < 0 {
		return fmt.Errorf("concurrent expects a positive integer")
	}
	if c.VideoQuality < 0 {
		return fmt.Errorf("video_quality expects a positive integer")
	}
	if c.OnDuplicate != "" && c.OnDuplicate != "skip" && c.OnDuplicate != "replace" && c.OnDuplicate != "new" {
		return fmt.Errorf("on_duplicate expects skip, replace, or new")
	}
	if c.AudioQuality != "" {
		switch c.AudioQuality {
		case "best", "flac", "ogg320", "ogg160", "aac":
		default:
			return fmt.Errorf("unknown audio_quality: %s", c.AudioQuality)
		}
	}
	return nil
}

func applyUserConfig(options *cliOptions, cfg userConfig) {
	if cfg.OutputDir != "" {
		options.outputDir = expandHomePath(cfg.OutputDir)
	}
	if cfg.CredentialPath != "" {
		options.credentialPath = expandHomePath(cfg.CredentialPath)
	}
	if cfg.WVDPath != "" {
		options.wvdPath = expandHomePath(cfg.WVDPath)
	}
	if cfg.Concurrent > 0 {
		options.concurrent = cfg.Concurrent
	}
	if cfg.OnDuplicate != "" {
		options.onDuplicate = cfg.OnDuplicate
	}
	if cfg.AudioQuality != "" {
		options.audioQuality = cfg.AudioQuality
	}
	if cfg.VideoQuality > 0 {
		options.videoQuality = cfg.VideoQuality
	}
	if cfg.OutputTemplate != "" {
		options.outputTemplate = cfg.OutputTemplate
	}
	if cfg.Lyrics != nil {
		options.lyrics = *cfg.Lyrics
	}
	if cfg.Subtitles != nil {
		options.subtitles = *cfg.Subtitles
	}
	if cfg.Verify != nil {
		options.verify = *cfg.Verify
	}
	if cfg.Video != nil {
		options.video = *cfg.Video
	}
	if cfg.VideoOnly != nil {
		options.videoOnly = *cfg.VideoOnly
		if *cfg.VideoOnly {
			options.video = true
		}
	}
	if cfg.UpdateManifest != "" {
		options.updateManifest = cfg.UpdateManifest
	}
}

func findConfigFlag(args []string) (path string, explicit bool, err error) {
	for i := 0; i < len(args); i++ {
		argument := args[i]
		if argument == "--" {
			break
		}
		if argument == "--config" {
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("--config requires a file path")
			}
			i++
			path = expandHomePath(args[i])
			explicit = true
		} else if strings.HasPrefix(argument, "--config=") {
			path = expandHomePath(strings.TrimPrefix(argument, "--config="))
			explicit = true
		}
	}
	if !explicit {
		path = defaultConfigPath()
	}
	return path, explicit, nil
}

func initUserConfig(configPath string) (created bool, err error) {
	if configPath == "" {
		configPath = defaultConfigPath()
	}
	dataDir, err := userDataDir()
	if err == nil {
		if mkErr := os.MkdirAll(dataDir, 0o700); mkErr != nil {
			return false, mkErr
		}
	}
	if _, statErr := os.Stat(configPath); statErr == nil {
		return false, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return false, statErr
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return false, err
	}
	starter := userConfig{
		OutputDir:      ".",
		CredentialPath: defaultCredentialPath(),
		Concurrent:     2,
		OnDuplicate:    "skip",
		AudioQuality:   "best",
	}
	data, err := json.MarshalIndent(starter, "", "  ")
	if err != nil {
		return false, err
	}
	data = append(data, '\n')
	if err := os.WriteFile(configPath+".tmp", data, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(configPath+".tmp", configPath); err != nil {
		return false, err
	}
	return true, nil
}
