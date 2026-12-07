#!/bin/sh
# Builds dist/mirror-windows.zip (mirror.exe, mirrord.exe, installer, README)
set -e
cd "$(dirname "$0")/.."
mkdir -p dist
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/mirror.exe .
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o dist/mirrord.exe .
rm -f dist/mirror-windows.zip
cp scripts/install.ps1 scripts/uninstall.ps1 README.md DESIGN.md dist/
(cd dist && zip -q mirror-windows.zip mirror.exe mirrord.exe install.ps1 uninstall.ps1 README.md DESIGN.md)
echo "built dist/mirror-windows.zip"
