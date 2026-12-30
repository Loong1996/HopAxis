#!/bin/sh
# Produce the exact same offline inputs locally or in CI. No private host files.
set -eu
version=${1:?expected version such as v2.2.0}
export COPYFILE_DISABLE=1
if [ "$version" = dev ]; then
  out=${HOPAXIS_DEV_DIST:-bin/hopaxis-cn}
  tag=hopaxis:dev
  archive=hopaxis-dev-linux.tar.gz
  opkg=2.2.0~dev-1
else
  printf '%s\n' "$version" | grep -Eq '^v2\.[0-9]+\.[0-9]+$' || exit 2
  out=dist
  tag="ghcr.io/loong1996/hopaxis:${version#v}"
  archive=hopaxis-offline-linux.tar.gz
  opkg="${version#v}-1"
  grep -Fq "$tag" compose.yaml
  grep -Fq "HOPAXIS_VERSION:-$version" install.sh
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$out" "$work/empty"
if [ -n "$(ls -A "$out")" ]; then echo 'Output directory must be empty' >&2; exit 2; fi
cp -R licenses "$work/"
cp install.sh deploy/docker/load-image.sh scripts/fetch-drivers.sh scripts/hopaxis-manage.sh scripts/join-node.sh scripts/setup-updates.sh scripts/install-panel-docker.sh deploy/systemd/hopaxis-*.service "$out/"
if [ "$version" = dev ]; then
  sed -E 's@ghcr.io/loong1996/hopaxis:[0-9.]+@hopaxis:dev@; s/^name: hopaxis$/name: hopaxis-dev/' compose.yaml > "$out/compose.yaml"
  cp docs/try-dev.md "$out/TRY.md"
else
  cp compose.yaml "$out/"
  cp docs/releases/"$version".md "$work/notes.md"
fi
python3 -B scripts/openwrt.py --version "$opkg" --out "$work/packages" \
  --arch amd64=x86_64 --arch arm64=aarch64_generic --arch armv7=arm_cortex-a9_vfpv3-d16
cp "$work/packages/"*.ipk "$out/"
if [ -n "${HOPAXIS_VERIFIED_MOBILE:-}" ]; then
  for asset in HopAxis-unsigned.apk HopAxis-unsigned.ipa HopAxis-android.apk HopAxis-debug.apk; do
    if [ "$version" != dev ] && [ "$asset" = HopAxis-debug.apk ]; then continue; fi
    if [ -f "$HOPAXIS_VERIFIED_MOBILE/$asset" ]; then cp "$HOPAXIS_VERIFIED_MOBILE/$asset" "$out/"; fi
  done
fi
# The same release manifest authenticates the small driver bundles. Keep
# the two upstream notices with the binaries on every distribution path.
printf '%s\n' '{"realm":"2.9.6","gost":"3.3.3"}' > "$out/hopaxis-drivers.json"
for arch in amd64 arm64 armv7; do
  mkdir "$work/$arch"
  if [ -n "${HOPAXIS_VERIFIED_DRIVERS:-}" ]; then
    for file in realm gost LICENSE.realm LICENSE.gost; do
      cp "$HOPAXIS_VERIFIED_DRIVERS/fetch-$arch/$file" "$work/$arch/"
    done
  else
    sh scripts/fetch-drivers.sh "$arch" "$work/$arch"
  fi
  tar -czf "$out/hopaxis-drivers-linux-$arch.tar.gz" -C "$work/$arch" realm gost LICENSE.realm LICENSE.gost
  cp "bin/hopaxis-linux-$arch" "$out/hopaxis-linux-$arch"
  cp "$out/hopaxis-linux-$arch" "$work/$arch/hopaxis"
  # Docker exports include their repository tag so Compose can run offline.
  platform=linux/$arch
  if [ "$arch" = armv7 ]; then platform=linux/arm/v7; fi
  docker buildx build --platform "$platform" --provenance=false \
    --build-arg "VERSION=$version" --tag "$tag" --file deploy/docker/Dockerfile.release \
    --output "type=docker,dest=$work/$arch.tar" "$work"
  gzip -1 -c "$work/$arch.tar" >"$out/hopaxis-docker-linux-$arch.tar.gz"
  rm "$work/$arch.tar"
done
mkdir -p "$work/archive/hopaxis"
bundle="$work/archive/hopaxis"
cp -R "$work/licenses" "$out/"*.service "$out/"hopaxis-linux-* install.sh scripts/fetch-drivers.sh scripts/hopaxis-manage.sh scripts/join-node.sh scripts/setup-updates.sh scripts/install-panel-docker.sh README.md docs "$out/compose.yaml" sdk plugins modules themes "$bundle/"
find "$bundle/sdk" -type d \( -name __pycache__ -o -name node_modules \) -prune -exec rm -rf '{}' ';'
for arch in amd64 arm64 armv7; do
  mkdir -p "$bundle/drivers/$arch"
  cp "$work/$arch/realm" "$work/$arch/gost" "$work/$arch/"LICENSE.* "$bundle/drivers/$arch/"
done
(cd "$bundle" && if command -v sha256sum >/dev/null; then
  sha256sum *.service *.sh hopaxis-linux-* drivers/*/* > SHA256SUMS
else
  shasum -a 256 *.service *.sh hopaxis-linux-* drivers/*/* > SHA256SUMS
fi)
tar -czf "$out/$archive" -C "$work/archive" hopaxis
python3 - "$out" <<'PY'
from pathlib import Path
import hashlib, sys, zipfile
dest=Path(sys.argv[1])
with zipfile.ZipFile(dest/'hopaxis-sdk.zip','w',zipfile.ZIP_DEFLATED) as output:
    for item in [Path('docs/api.md'),*sorted(Path('sdk').rglob('*'))]:
        if item.is_file() and not any(s.startswith('.') or s in ('node_modules','__pycache__') for s in item.parts):
            output.write(item)
def sha256(p):
    h=hashlib.sha256()
    with p.open('rb') as f:
        for block in iter(lambda:f.read(2**20),b''): h.update(block)
    return h.hexdigest()
(dest/'SHA256SUMS').write_text(''.join(f'{sha256(p)}  {p.name}\n' for p in sorted(dest.iterdir()) if p.is_file()))
PY
if [ "$version" != dev ]; then cp "$work/notes.md" "$out/notes.md"; fi
