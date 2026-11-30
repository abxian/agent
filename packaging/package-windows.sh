#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
version=${1:?Usage: packaging/package-windows.sh VERSION}
case "$version" in
    *[!a-zA-Z0-9.-]*|.*) echo 'Invalid version' >&2; exit 2 ;;
esac
mkdir -p dist
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
for arch in amd64 arm64; do
    stage="$scratch/$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -trimpath -buildvcs=false \
        -ldflags="-s -w -X main.version=$version" -o "$stage/ShenxianShellAgent.exe" ./cmd/agent
    cp packaging/windows/*.ps1 packaging/windows/config.example.yml README.md LICENSE "$stage"
    filename="ShenxianShellAgent-$version-windows-$arch.zip"
    archive="$PWD/dist/$filename"
    rm -f "$archive"
    (cd "$stage" && zip -q "$archive" ./*)
done
(cd dist && shasum -a 256 "ShenxianShellAgent-$version-windows-"*.zip > "SHA256SUMS-ShellAgent-$version.txt")
