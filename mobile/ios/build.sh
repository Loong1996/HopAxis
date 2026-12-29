#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
out="${HOPAXIS_IOS_OUT:-$PWD/bin/mobile}"
mkdir -p "$out"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
case "${1:-device}" in
  device) destination='generic/platform=iOS'; sdk=iphoneos ;;
  simulator) destination='generic/platform=iOS Simulator'; sdk=iphonesimulator ;;
  *) echo "usage: $0 [device|simulator]" >&2; exit 2 ;;
esac
xcodebuild -project mobile/ios/HopAxis.xcodeproj -scheme HopAxis -configuration Release \
  -destination "$destination" -derivedDataPath "$tmp/BuildData" \
  CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO build
app="$tmp/BuildData/Build/Products/Release-$sdk/HopAxis.app"
test -x "$app/HopAxis"
plutil -lint "$app/Info.plist"
if [ "$sdk" = iphoneos ]; then
  mkdir "$tmp/Payload"
  cp -R "$app" "$tmp/Payload/"
  (cd "$tmp" && zip -Xqr HopAxis-unsigned.ipa Payload)
  cp "$tmp/HopAxis-unsigned.ipa" "$out/"
  shasum -a 256 "$out/HopAxis-unsigned.ipa"
else
  ditto "$app" "$out/HopAxis.app"
fi
