#!/bin/sh
set -eu

CDPATH= cd "$(dirname "$0")/.."
out=${1:-dist/device-agent}
bundle="$out/Clara Device Agent.app"
app="$bundle/Contents"
mkdir -p "$app/MacOS"

build() {
    echo "Building device-agent for $1/$2"
    CGO_ENABLED=0 GOOS="$1" GOARCH="$2" \
        go build -trimpath -buildvcs=false -ldflags "-s -w ${4:-}" -o "$3" ./cmd/device-agent
    go version -m "$3" | grep -Fq "CGO_ENABLED=0"
}

build darwin arm64 "$app/MacOS/device-agent"
cat > "$app/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key><string>com.clara.device-agent</string>
  <key>CFBundleName</key><string>Clara Device Agent</string>
  <key>CFBundleExecutable</key><string>device-agent</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>LSUIElement</key><true/>
</dict>
</plist>
PLIST
if [ "$(uname -s)" = Darwin ]; then
    temp="$(mktemp -d)"
    trap 'rm -r "$temp"' EXIT
    mkdir -p "$temp/Clara.iconset" "$app/Resources"
    cp web/public/assets/clara/favicon-16.png "$temp/Clara.iconset/icon_16x16.png"
    cp web/public/assets/clara/favicon-32.png "$temp/Clara.iconset/icon_32x32.png"
    cp web/public/assets/clara/app-icon-512.png "$temp/Clara.iconset/icon_512x512.png"
    iconutil --convert icns "$temp/Clara.iconset" -o "$app/Resources/Clara.icns"
    plutil -insert CFBundleIconFile -string Clara.icns "$app/Info.plist"
    codesign --force --sign - "$bundle"
    codesign --verify --strict "$bundle"
fi
build windows amd64 "$out/device-agent-windows-amd64.exe" -H=windowsgui
build linux amd64 "$out/device-agent-linux-amd64"
build linux arm64 "$out/device-agent-linux-arm64"
