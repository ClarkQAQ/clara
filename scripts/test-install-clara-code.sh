#!/bin/sh
set -eu

installer="$(CDPATH= cd "$(dirname "$0")" && pwd)/install-clara-code.sh"
work=$(mktemp -d)
trap 'rm -r "$work"' EXIT
export LC_ALL=C
export HOME="$work/test home"
export PATH="$work/bin:$HOME/.local/bin:$PATH"
mkdir "$work/bin" "$HOME"
cd "$HOME"

cat > "$work/bin/uname" <<'EOF'
#!/bin/sh
case "$1" in
    -s) echo "$system" ;;
    -m) echo "$machine" ;;
esac
EOF
printf '%s\n' '#!/bin/sh' 'echo "$translated"' > "$work/bin/sysctl"
if ! command -v sha256sum >/dev/null 2>&1; then
    printf '%s\n' '#!/bin/sh' 'exec shasum -a 256 "$@"' > "$work/bin/sha256sum"
elif ! command -v shasum >/dev/null 2>&1; then
    printf '%s\n' '#!/bin/sh' 'shift 2' 'exec sha256sum "$@"' > "$work/bin/shasum"
fi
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
    archive="clara-code-$2.tar.gz"
    printf '#!/bin/sh\necho "Clara Code %s"\n' "$version" > clara-code
    tar -czf "$archive" clara-code
    sha256sum "$archive" > SHA256SUMS
}

check_install() {
    "$installer"
    test "$(command -v clara-code)" = "$HOME/.local/bin/clara-code"
    test "$(clara-code --version)" = "Clara Code $version"
}

check_bad_checksum() {
    previous=$(clara-code --version)
    printf '%064d  %s\n' 0 "$archive" > SHA256SUMS
    if "$installer" >error.log 2>&1; then
        echo 'Installed an archive with a mismatched checksum' >&2
        exit 1
    fi
    grep -Fq "$archive: FAILED" error.log
    test "$(clara-code --version)" = "$previous"
    test -z "$(find .local/bin -name '.clara-code.*')"
    sha256sum "$archive" > SHA256SUMS
}

export system=Darwin machine=arm64 translated=0
release r1.g111111111111 darwin-arm64
check_install
rm "$archive"
check_install

machine=x86_64
release r2.g222222222222 darwin-amd64
check_install

translated=1
release r3.g333333333333 darwin-arm64
check_bad_checksum
check_install

system=Linux
release r4.g444444444444 linux-amd64
check_bad_checksum
check_install

machine=aarch64
release r5.g555555555555 linux-arm64
check_install

if system=FreeBSD "$installer" >error.log 2>&1; then exit 1; fi
grep -Fq 'Unsupported operating system: FreeBSD' error.log
if machine=riscv64 "$installer" >error.log 2>&1; then exit 1; fi
grep -Fq 'Unsupported Linux architecture: riscv64' error.log
