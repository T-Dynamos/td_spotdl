#!/usr/bin/env bash
set -euo pipefail

project_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
cd "$project_dir"

install_dir="${INSTALL_DIR:-${HOME}/.local/bin}"
binary_name="td_spotdl"
target="${install_dir}/${binary_name}"

mkdir -p "$install_dir"

tmp_bin=$(mktemp "${install_dir}/${binary_name}.tmp.XXXXXX")
trap 'rm -f "$tmp_bin"' EXIT

printf 'Building %s...\n' "$binary_name"
go build -tags=nodsp -trimpath -o "$tmp_bin" ./cmd/spotirip-lossless
chmod 755 "$tmp_bin"
mv -f "$tmp_bin" "$target"

mkdir -p "${project_dir}/bin"
cp -f "$target" "${project_dir}/bin/${binary_name}"

printf 'Installed: %s\n' "$target"
"$target" --version

case ":${PATH}:" in
    *":${install_dir}:"*) ;;
    *)
        printf 'Note: %s is not in your PATH. Add it with:\n' "$install_dir"
        printf '  export PATH="%s:$PATH"\n' "$install_dir"
        ;;
esac
