#!/usr/bin/env bash
# Run from the repository root after building frontend/dist.
set -euo pipefail
name="peacock-gui-${GOOS:?}-${GOARCH:?}"
mkdir -p release
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
# api.js uses the Wails runtime bindings directly on a clean checkout.
build_gui() {
  go build -trimpath -tags "desktop,production${tags:-}" -ldflags "-s -w ${flags:-}" -o "$1" ./cmd/peacock-gui
}

case "$GOOS" in
  linux)
    tags=,webkit2_41
    build_gui "$stage/peacock-gui"
    cp feather/ftr "$stage/"
    tar -czf "release/$name.tar.gz" -C "$stage" peacock-gui ftr
    ;;
  windows)
    export CGO_ENABLED=0
    flags="-H windowsgui"
    build_gui "release/$name.exe"
    ;;
  darwin)
    export CGO_ENABLED=1
    export CGO_LDFLAGS="-framework UniformTypeIdentifiers"
    export MACOSX_DEPLOYMENT_TARGET=11.0
    app="$stage/Peacock GUI.app"
    mkdir -p "$app/Contents/MacOS"
    build_gui "$app/Contents/MacOS/peacock-gui"
    lipo "$app/Contents/MacOS/peacock-gui" -verify_arch "${GOARCH/amd64/x86_64}"
    cat >"$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Peacock GUI</string>
  <key>CFBundleIdentifier</key><string>org.peacockos.gui</string>
  <key>CFBundleExecutable</key><string>peacock-gui</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>NSHighResolutionCapable</key><true/>
</dict></plist>
PLIST
    codesign --force --sign - "$app"
    ditto -c -k --keepParent "$app" "release/peacock-gui-macos-$GOARCH.zip"
    ;;
  *) exit 1 ;;
esac
