#!/bin/sh
# Builds dist/KoboRoot.tgz. Needs Go and GNU tar. Usage: ./build.sh [version]
set -e
cd "$(dirname "$0")"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp -R kobo/. "$stage"
program="$stage/mnt/onboard/.adds/kobalt-highlights/kobalt-highlights"
mkdir -p "$(dirname "$program")" dist
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath \
    -ldflags="-s -w -X main.version=${1:-dev}" -o "$program" .
chmod -R u=rwX,go=rX "$stage"
chmod 755 "$program" "$stage/usr/local/kobalt-highlights/wifi.sh"
(cd "$stage" && find . -type f | LC_ALL=C sort |
    tar --owner=0 --group=0 --numeric-owner --mtime='2026-01-01 00:00Z' -cf - -T - | gzip -n) > dist/KoboRoot.tgz
cp kobalt-highlights.ini dist/
tar -tvzf dist/KoboRoot.tgz
