#!/bin/sh
# Makes Arbit-Launcher-macos.zip: one app for Intel and Apple Silicon. Runs on a Mac.
# Usage: macos-app.sh <arm64 binary> <amd64 binary> <version> <out dir>
set -eu
arm=$1 amd=$2 version=${3#v} out=$4
work=$(mktemp -d)
trap 'rm -rf "${work:?}"' EXIT
app="$work/Arbit Launcher.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$out"
lipo -create -output "$app/Contents/MacOS/arbit-launcher" "$arm" "$amd"
chmod 755 "$app/Contents/MacOS/arbit-launcher"
sips -s format icns "$(dirname "$0")/../icon.ico" --out "$app/Contents/Resources/icon.icns" >/dev/null
cat >"$app/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>Arbit Launcher</string>
<key>CFBundleIdentifier</key><string>com.arbit.launcher</string>
<key>CFBundleExecutable</key><string>arbit-launcher</string>
<key>CFBundleIconFile</key><string>icon</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleVersion</key><string>$version</string>
<key>LSMinimumSystemVersion</key><string>10.15</string>
<key>LSUIElement</key><true/>
</dict></plist>
EOF
plutil -lint "$app/Contents/Info.plist"
codesign --force --sign - "$app" # ad hoc: Apple Silicon runs nothing unsigned; it is not a Developer ID
codesign --verify --strict "$app"
ditto -c -k --keepParent "$app" "$out/Arbit-Launcher-macos.zip"
