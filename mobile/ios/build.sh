#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
usage() {
  echo "usage: $0 [device|simulator] [--version v2.x.y] [--build number]" >&2
  exit 2
}
mode=device
case "${1:-}" in
  device|simulator) mode=$1; shift ;;
esac
version=
build=
while [ "$#" -gt 0 ]; do
  [ "$#" -ge 2 ] || usage
  case "$1" in
    --version)
      [ -z "$version" ] || usage
      version=${2#v}
      case "$version" in *[!0-9.]*) usage ;; esac
      printf '%s\n' "$version" | grep -Eq '^2\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$' || usage ;;
    --build)
      [ -z "$build" ] || usage
      case "$2" in ''|0*|*[!0-9]*) usage ;; esac
      build=$2 ;;
    *) usage ;;
  esac
  shift 2
done
if [ -n "$version" ]; then set -- "$@" "MARKETING_VERSION=$version"; fi
if [ -n "$build" ]; then set -- "$@" "CURRENT_PROJECT_VERSION=$build"; fi
out="${HOPAXIS_IOS_OUT:-$PWD/bin/mobile}"
mkdir -p "$out"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/hopaxis-ios.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
case "$mode" in
  device) destination='generic/platform=iOS'; sdk=iphoneos ;;
  simulator) destination='generic/platform=iOS Simulator'; sdk=iphonesimulator ;;
esac
xcodebuild -project mobile/ios/HopAxis.xcodeproj -scheme HopAxis -configuration Release \
  -destination "$destination" -derivedDataPath "$tmp/BuildData" \
  CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO "$@" build
app="$tmp/BuildData/Build/Products/Release-$sdk/HopAxis.app"
test -x "$app/HopAxis"
plutil -lint "$app/Info.plist"
actual=$(plutil -extract CFBundleShortVersionString raw "$app/Info.plist")
number=$(plutil -extract CFBundleVersion raw "$app/Info.plist")
[ -z "$version" ] || [ "$actual" = "$version" ]
[ -z "$build" ] || [ "$number" = "$build" ]
echo "HopAxis iOS $actual ($number)"
if [ "$sdk" = iphoneos ]; then
  test ! -e "$app/_CodeSignature" && test ! -e "$app/embedded.mobileprovision" || exit 1
  export COPYFILE_DISABLE=1
  mkdir "$tmp/Payload"
  cp -R "$app" "$tmp/Payload/"
  (cd "$tmp" && zip -Xqr HopAxis-unsigned.ipa Payload)
  cp "$tmp/HopAxis-unsigned.ipa" "$out/"
  shasum -a 256 "$out/HopAxis-unsigned.ipa"
else
  ditto "$app" "$out/HopAxis.app"
fi
