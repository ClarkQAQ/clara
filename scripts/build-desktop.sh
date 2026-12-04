#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."
repo_dir=$(pwd -P)
desktop_arch=${1:-universal}
output_dir=${2:-"$repo_dir/dist"}

if [ "$(uname -s)" != Darwin ]; then
    echo 'Clara Desktop must be built on macOS.' >&2
    exit 1
fi
case "$desktop_arch" in
    universal) architectures='arm64 amd64' ;;
    arm64|amd64) architectures=$desktop_arch ;;
    *) echo 'Usage: sh scripts/build-desktop.sh [universal|arm64|amd64] [output directory]' >&2; exit 2 ;;
esac

mkdir -p "$output_dir"
output_dir=$(CDPATH= cd "$output_dir" && pwd -P)
build_dir=$(mktemp -d "$output_dir/.clara-desktop.XXXXXX")
bundle_name='Clara Desktop.app'
bundle="$build_dir/$bundle_name"
destination="$output_dir/$bundle_name"
previous="$build_dir/previous.app"
cleanup() {
    if { [ -e "$previous" ] || [ -L "$previous" ]; } && [ ! -e "$destination" ] && [ ! -L "$destination" ]; then
        mv "$previous" "$destination" || return
    fi
    rm -rf "$build_dir"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Resources"
cp cmd/clara-desktop/Info.plist "$bundle/Contents/Info.plist"

go tool wails3 task desktop:frontend

for architecture in $architectures; do
    go tool wails3 task desktop:compile DEV=false ARCH="$architecture" OUTPUT_DIR="$build_dir/$architecture"
done

bundle_binary() {
    binary=$1
    target=$2
    if [ "$desktop_arch" = universal ]; then
        lipo -create "$build_dir/arm64/$binary" "$build_dir/amd64/$binary" -output "$target"
    else
        mv "$build_dir/$desktop_arch/$binary" "$target"
    fi
}
bundle_binary clara-desktop "$bundle/Contents/MacOS/clara-desktop"
bundle_binary clara-code "$bundle/Contents/Resources/clara-code"

icon_source=web/public/assets/clara/app-icon-512.png
iconset="$build_dir/Clara.iconset"
mkdir "$iconset"
for size in 16 32 128 256 512; do
    doubled=$((size * 2))
    sips -z "$size" "$size" "$icon_source" --out "$iconset/icon_${size}x${size}.png" >/dev/null
    sips -z "$doubled" "$doubled" "$icon_source" --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$iconset" -o "$bundle/Contents/Resources/Clara.icns"

signing_identity=${CLARA_DESKTOP_SIGN_IDENTITY:--}
codesign --force --sign "$signing_identity" "$bundle/Contents/Resources/clara-code"
codesign --force --sign "$signing_identity" "$bundle"
codesign --verify --deep --strict "$bundle"

if [ -e "$destination" ] || [ -L "$destination" ]; then
    mv "$destination" "$previous"
fi
mv "$bundle" "$destination"
printf '%s\n' "$destination"
