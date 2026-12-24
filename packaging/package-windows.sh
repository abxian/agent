#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
version=${1:?Usage: packaging/package-windows.sh VERSION}
case "$version" in
    *[!a-zA-Z0-9.-]*|.*) echo 'Invalid version' >&2; exit 2 ;;
esac
mkdir -p dist
for arch in amd64 arm64 386; do
    out="dist/shenxian-agent-windows-$arch.exe"
    CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -trimpath -buildvcs=false \
        -ldflags="-s -w -X main.version=$version -X main.arch=$arch" -o "$out" ./cmd/agent
done
(cd dist && shasum -a 256 shenxian-agent-windows-*.exe > "SHA256SUMS-ShellAgent-$version.txt")
