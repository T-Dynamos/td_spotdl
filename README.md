# td_spotdl

Forked from [mcbabel/SpotiRip-Lossless](https://github.com/mcbabel/SpotiRip-Lossless).

## Build & Install

Requires Go 1.27+ (with CGo) and `ffmpeg`.

```bash
./scripts/install.sh
```

This builds the binary and installs it to `~/.local/bin/td_spotdl`.

To build manually without installing:

```bash
go build -tags=nodsp -trimpath -o bin/td_spotdl ./cmd/spotirip-lossless
```

## Configuration

- Config file: `~/.config/spotirip-lossless/config.json` (override with `--config FILE`)
- Data directory: `~/.local/share/spotirip-lossless/`

Initialize a default config file and data directory:

```bash
td_spotdl --init-config
```

## Usage

```bash
td_spotdl --help
td_spotdl -s "query"
td_spotdl --pick -s "query"
td_spotdl -o /path/to/output <input>
```

Export playlist track metadata as JSON without downloading tracks (for integrations):

```bash
td_spotdl --export-playlist "https://open.spotify.com/playlist/<playlist-id>"
```

The export uses the stored Spotify session at `~/.local/share/spotirip-lossless/credentials.json` by default and writes JSON to stdout.
