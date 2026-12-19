#!/bin/sh
# Builds dist/paperbackd-kobo.zip, laid out as the Kobo's root: unzipped onto
# the Kobo, it puts the program in .adds/paperbackd and the menu item in
# .adds/nm. It carries no config.txt, so an update never overwrites a token.
set -eu
cd "$(dirname "$0")"
rm -rf dist
mkdir -p dist/kobo/.adds/paperbackd dist/kobo/.adds/nm
# Kobos since 2013 have an ARMv7 processor. No cgo: nothing on the Kobo to link to.
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 \
  go build -trimpath -ldflags="-s -w" -o dist/kobo/.adds/paperbackd/paperbackd-sync .
cp config.example.txt dist/kobo/.adds/paperbackd/
cp nickelmenu dist/kobo/.adds/nm/paperbackd
(cd dist/kobo && zip -qrX ../paperbackd-kobo.zip .adds)
echo "dist/paperbackd-kobo.zip"
