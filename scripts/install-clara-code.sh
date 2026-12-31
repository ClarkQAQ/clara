#!/bin/sh
set -eu

fail() {
    echo "$1" >&2
    exit 1
}

system=$(uname -s)
case "$system" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "Unsupported operating system: $system" ;;
esac

machine=$(uname -m)
case "$machine" in
    arm64|aarch64) arch=arm64 ;;
    x86_64|amd64)
        arch=amd64
        if [ "$os" = darwin ] && [ "$(sysctl -in sysctl.proc_translated)" = 1 ]; then
            arch=arm64
        fi
        ;;
    *) fail "Unsupported $system architecture: $machine" ;;
esac

verify_checksum() {
    if [ "$os" = linux ]; then
        sha256sum -c -
    else
        shasum -a 256 -c -
    fi
}

origin=https://forgejo.gulugulu.moe
page="$origin/gulugulu/-/packages/generic/clara-code"
latest=$(curl -fsSI -o /dev/null -w '%{redirect_url}' "$page")
version=${latest##*/}
if [ "${latest%/*}" != "$page" ] || [ -z "$version" ]; then
    fail "Could not resolve the latest Clara Code version from $page"
fi

bin="${HOME:?}/.local/bin"
target="$bin/clara-code"
if [ ! -L "$target" ] && [ -x "$target" ] &&
    installed=$("$target" --version 2>/dev/null) && [ "$installed" = "Clara Code $version" ]; then
    echo "Clara Code $version is up to date at $target"
else
    url="$origin/api/packages/gulugulu/generic/clara-code/$version"
    archive="clara-code-$os-$arch.tar.gz"
    echo "Downloading Clara Code $version ($os/$arch)"

    mkdir -p "$bin"
    temp=$(mktemp -d "$bin/.clara-code.XXXXXXXX")
    trap 'rm -r "$temp"' EXIT
    trap 'exit 1' HUP INT TERM
    cd "$temp"

    curl -fsSLO "$url/SHA256SUMS"
    curl -fsSLO "$url/$archive"
    awk -v file="$archive" '$2 == file' SHA256SUMS | verify_checksum
    tar -xzf "$archive" clara-code
    chmod 755 clara-code
    reported=$(./clara-code --version)
    [ "$reported" = "Clara Code $version" ] || fail "Unexpected Clara Code version in $archive"
    mv -f clara-code "$bin/"
    echo "Installed Clara Code $version at $target"
fi

if [ "$(command -v clara-code || true)" != "$target" ]; then
    echo 'To use this installation, add the following line to your shell profile and restart your shell.'
    echo 'export PATH="$HOME/.local/bin:$PATH"'
fi
