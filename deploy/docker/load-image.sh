#!/bin/sh
# Install the Docker image matching the Docker daemon (including remote contexts).
set -eu
version=v2.0.0
base="https://github.com/Loong1996/HopAxis/releases/download/$version"
case "$(docker info --format '{{.Architecture}}')" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    armv7l|armv7) arch=armv7 ;;
    *) echo 'Unsupported Docker architecture' >&2; exit 1 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
name="hopaxis-docker-linux-$arch.tar.gz"
for item in SHA256SUMS "$name"; do
    curl -q -fsSL --retry 3 --proto '=https' --proto-redir '=https' -o "$work/$item" "$base/$item"
done
cd "$work"
awk -v file="$name" 'NF==2 && $2==file {print; n++} END{if(n!=1)exit 1}' SHA256SUMS > selected
if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c selected
else
    shasum -a 256 -c selected
fi
docker load -i "$name"
docker image inspect "ghcr.io/loong1996/hopaxis:${version#v}" --format '{{.Os}}/{{.Architecture}} {{.Id}}'
