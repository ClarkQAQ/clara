#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."
desktop_dir=$(pwd -P)/dist/desktop-dev
vite_url=${FRONTEND_DEVSERVER_URL:?Start Desktop with go tool wails3 dev}

attempt=0
until curl --fail --silent --max-time 1 --output /dev/null "${vite_url%/}/index.html"; do
    if [ "$attempt" -ge 30 ]; then
        echo "Desktop frontend did not start at $vite_url" >&2
        exit 1
    fi
    attempt=$((attempt + 1))
    sleep 1
done

bundle="$desktop_dir/Clara Desktop Dev.app/Contents"
mkdir -p "$bundle/MacOS" "$bundle/Resources"
cp cmd/clara-desktop/Info.plist "$bundle/Info.plist"
plutil -replace CFBundleIdentifier -string app.clara.desktop.dev "$bundle/Info.plist"
plutil -replace CFBundleName -string 'Clara Desktop Dev' "$bundle/Info.plist"
plutil -replace CFBundleDisplayName -string 'Clara Desktop Dev' "$bundle/Info.plist"
plutil -remove CFBundleIconFile "$bundle/Info.plist"

# Replace the inode so macOS does not reuse the previous code signature.
replace_executable() (
    executable=$(mktemp "$2.XXXXXX")
    trap 'test ! -e "$executable" || rm "$executable"' EXIT
    cp -p "$1" "$executable"
    mv "$executable" "$2"
)
replace_executable "$desktop_dir/clara-desktop" "$bundle/MacOS/clara-desktop"
replace_executable "$desktop_dir/clara-code" "$bundle/Resources/clara-code"

export CLARA_DESKTOP_HOME="${CLARA_DESKTOP_HOME:-$desktop_dir/profile}"
export CLARA_DESKTOP_CODE="$bundle/Resources/clara-code"
exec "$bundle/MacOS/clara-desktop"
