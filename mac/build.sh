#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
app="release/Unravel Chat.app"
mkdir -p "$app/Contents/MacOS"
sdk="$(xcode-select -p)/SDKs/MacOSX.sdk"
if [ ! -d "$sdk" ]; then sdk="$(xcrun --sdk macosx --show-sdk-path)"; fi
swiftc -sdk "$sdk" -parse-as-library -O -target "$(uname -m)-apple-macosx14.0" mac/ChatText.swift -o "$app/Contents/MacOS/UnravelChat"
cat > "$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
<key>CFBundleName</key><string>Unravel Chat</string>
<key>CFBundleIdentifier</key><string>io.github.cosmicwalter.unravel.chat</string>
<key>CFBundleExecutable</key><string>UnravelChat</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleVersion</key><string>1</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSSupportsAutomaticTermination</key><false/>
</dict>
</plist>
PLIST
codesign --force --sign - "$app"
codesign --verify "$app"
