#!/bin/sh
set -eu

installer="$(CDPATH= cd "$(dirname "$0")" && pwd)/deploy-code-macos.sh"
work=$(mktemp -d)
trap 'rm -r "$work"' EXIT
export HOME="$work/test home"
export PATH="$work/bin:$HOME/.local/bin:$PATH"
mkdir "$work/bin" "$HOME"
cd "$HOME"

cat > "$work/bin/uname" <<'EOF'
#!/bin/sh
case "$1" in
    -s) echo Darwin ;;
    -m) echo "$machine" ;;
esac
EOF
printf '%s\n' '#!/bin/sh' 'echo "$translated"' > "$work/bin/sysctl"
cat > "$work/bin/curl" <<'EOF'
#!/bin/sh
set -eu
origin=https://forgejo.gulugulu.moe
for url do
    case "$url" in
        "$origin/gulugulu/-/packages/generic/clara-code") echo "$url/$version"; exit ;;
        "$origin/api/packages/gulugulu/generic/clara-code/$version/"*) cp "$HOME/${url##*/}" .; exit ;;
    esac
done
exit 1
EOF
chmod +x "$work/bin/"*

release() {
    export version="$1"
    archive="clara-code-darwin-$2.tar.gz"
    printf '#!/bin/sh\necho "Clara Code %s"\n' "$version" > clara-code
    tar -czf "$archive" clara-code
    shasum -a 256 "$archive" > SHA256SUMS
}

export machine=arm64 translated=0
release r1.g111111111111 arm64
"$installer"
test "$(clara-code --version)" = "Clara Code $version"
rm "$archive"
"$installer"

machine=x86_64
release r2.g222222222222 amd64
"$installer"
test "$(clara-code --version)" = "Clara Code $version"

translated=1
release r3.g333333333333 arm64
printf '%064d  %s\n' 0 "$archive" > SHA256SUMS
if "$installer" >error.log 2>&1; then
    echo 'Installed an archive with a mismatched checksum' >&2
    exit 1
fi
grep -q "$archive: FAILED" error.log
test "$(clara-code --version)" = 'Clara Code r2.g222222222222'
test -z "$(find .local/bin -name '.clara-code.*')"
shasum -a 256 "$archive" > SHA256SUMS
"$installer"
test "$(clara-code --version)" = "Clara Code $version"
