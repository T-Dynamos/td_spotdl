# Project Guide

## Overview

`td_spotdl` is a Go command-line application for downloading Spotify tracks,
albums, playlists, artist collections, and podcast episodes. Optional features
include lyrics, metadata, subtitles, and music videos. The CLI is built from
`cmd/spotirip-lossless`; the module name remains
`github.com/mcbabel/SpotiRip-Lossless`.

## Code Layout

- `cmd/spotirip-lossless/` contains CLI parsing, Spotify session and metadata
  handling, batch orchestration, downloads, terminal UI, and their tests.
- `internal/spotifyclean/` contains audio decryption and related native runtime
  code.
- `reference/` contains locally replaced Go modules used by this project.
- `vendor/` contains vendored dependencies; avoid editing either dependency
  tree for application changes.
- `scripts/install.sh` builds and installs `td_spotdl`.
- `scripts/build-release.sh` runs release checks and packages distributables.

## Development

- Use the Go version and CGo requirements in `README.md`.
- Format changed Go files with `gofmt`.
- Run focused tests with `go test ./cmd/spotirip-lossless`.
- Run the broader application checks with `go test ./cmd/... ./internal/...`.
- Build/install locally with `./scripts/install.sh`. It installs to
  `~/.local/bin/td_spotdl` by default and copies the binary to `bin/td_spotdl`.

## Runtime Behavior

- Batch tracks are downloaded sequentially with a fixed, visible 15-second
  cooldown between tracks. Keep progress output descriptive of actual download
  and wait activity.
- Preserve cancellation, retry, and rate-limit errors; do not report a wait as
  complete when it was interrupted.
- Keep credentials, Widevine device files, captures, and downloaded media out
  of source control.
