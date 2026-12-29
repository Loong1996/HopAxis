#!/bin/sh
# Produce the exact same offline inputs locally or in CI. No private host files.
set -eu
version=${1:?expected version such as v2.0.0}
printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || exit 2
tag="ghcr.io/loong1996/hopaxis:${version#v}"
grep -Fq "$tag" compose.yaml
grep -Fq "HOPAXIS_VERSION:-$version" install.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p dist "$work/empty"
if [ -n "$(ls -A dist)" ]; then echo 'dist must be empty' >&2; exit 2; fi
cp -R licenses "$work/"
cp install.sh compose.yaml deploy/docker/load-image.sh scripts/fetch-drivers.sh deploy/systemd/hopaxis-*.service dist/
cp docs/releases/"$version".md "$work/notes.md"
for arch in amd64 arm64 armv7; do
  mkdir "$work/$arch"
  if [ -n "${HOPAXIS_VERIFIED_DRIVERS:-}" ]; then
    cp "$HOPAXIS_VERIFIED_DRIVERS/fetch-$arch/"* "$work/$arch/"
  else
    sh scripts/fetch-drivers.sh "$arch" "$work/$arch"
  fi
  cp "bin/hopaxis-linux-$arch" "dist/hopaxis-linux-$arch"
  cp "dist/hopaxis-linux-$arch" "$work/$arch/hopaxis"
  # Docker exports include their repository tag so Compose can run offline.
  platform=linux/$arch
  if [ "$arch" = armv7 ]; then platform=linux/arm/v7; fi
  docker buildx build --platform "$platform" --provenance=false \
    --build-arg "VERSION=$version" --tag "$tag" --file deploy/docker/Dockerfile.release \
    --output "type=docker,dest=$work/$arch.tar" "$work"
  gzip -1 -c "$work/$arch.tar" >"dist/hopaxis-docker-linux-$arch.tar.gz"
  rm "$work/$arch.tar"
done
mkdir -p "$work/archive/hopaxis"
bundle="$work/archive/hopaxis"
cp -R "$work/licenses" dist/*.service dist/hopaxis-linux-* install.sh scripts/fetch-drivers.sh README.md docs compose.yaml sdk "$bundle/"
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
tar -czf dist/hopaxis-offline-linux.tar.gz -C "$work/archive" hopaxis
python3 - <<'PY'
from pathlib import Path
import hashlib, zipfile
dest=Path('dist')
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
cp "$work/notes.md" dist/notes.md
