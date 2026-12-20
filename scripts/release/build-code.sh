#!/usr/bin/env bash
set -euo pipefail

: "${VERSION:?}"
export TZ=UTC GOWORK=off
umask 022
mkdir -p "$1"
assets_dir="$(cd "$1" && pwd)"
build_dir="$(mktemp -d)"
trap 'rm -r -- "$build_dir"' EXIT
epoch="$(git show -s --format=%ct HEAD)"
host_os="$(go env GOHOSTOS)"
host_arch="$(go env GOHOSTARCH)"
platforms=({linux,darwin,windows}/{amd64,arm64})
if [[ -n "${2:-}" ]]; then
  platforms=("$2")
fi

for platform in "${platforms[@]}"; do
  os="${platform%/*}"
  arch="${platform#*/}"
  package="clara-code-$os-$arch"
  stage="$build_dir/$package"
  mkdir "$stage"
  executable=clara-code
  if [[ "$os" == windows ]]; then
    executable+=.exe
  fi

  echo "Building $package ($VERSION)"
  binary="$stage/$executable"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.version=$VERSION" \
    -o "$binary" ./cmd/clara-code

  metadata="$(go version -m "$binary")"
  for setting in "GOOS=$os" "GOARCH=$arch" "CGO_ENABLED=0"; do
    grep -Fxq -- $'\tbuild\t'"$setting" <<< "$metadata"
  done
  LC_ALL=C grep -aFq -- "$VERSION" "$binary"
  if [[ "$platform" == "$host_os/$host_arch" ]]; then
    test "$("$binary" --version)" = "Clara Code $VERSION"
  fi

  if [[ "$os" == windows ]]; then
    archive="$package.zip"
    touch -d "@$epoch" "$binary"
    (
      cd "$stage"
      zip -X -q - "$executable" > "$assets_dir/$archive"
    )
    unzip -tq "$assets_dir/$archive"
    test "$(unzip -Z -1 "$assets_dir/$archive")" = "$executable"
    unzip -p "$assets_dir/$archive" "$executable" | cmp - "$binary"
  else
    archive="$package.tar.gz"
    tar --mtime="@$epoch" --owner=0 --group=0 --numeric-owner -C "$stage" -cf - "$executable" |
      gzip -n > "$assets_dir/$archive"
    test "$(tar -tzf "$assets_dir/$archive")" = "$executable"
    tar -xOzf "$assets_dir/$archive" "$executable" | cmp - "$binary"
  fi
  (cd "$assets_dir" && sha256sum "$archive" > "$archive.sha256")
done
