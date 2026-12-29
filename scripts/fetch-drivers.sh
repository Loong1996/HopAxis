#!/bin/sh
# Stage optional, unmodified Linux workers. Never execute downloaded code or
# write to PATH. Architecture and asset hashes are reviewed together.
set -eu
umask 022
if [ "$#" -ne 2 ] || [ -z "$2" ]; then
    echo "Usage: sh scripts/fetch-drivers.sh amd64|arm64|armv7 OUTPUT_DIRECTORY" >&2
    exit 2
fi
case "$1" in
    amd64|x86_64)
        arch=amd64
        realm_arch=x86_64-unknown-linux-musl
        realm_sha=b1cc335547bea8bb2a88178bef12ec7f2363e36200e7ea1d4e1e67627929bf65
        gost_sha=f4c1255dc892a7014c0ad6e5f1c3573108f7bea4403f04f21873406ab58aa666
        ;;
    arm64|arm64v8|aarch64)
        arch=arm64
        realm_arch=aarch64-unknown-linux-musl
        realm_sha=f4c0318dd86854da483dcb7645b4f39cae2cc3f91c688fef969d53220b949488
        gost_sha=4c704c92df6eeea8a3b08d0de4fd3c44343095a20136b3b6cf334f98d2f174ab
        ;;
    armv7|armv7l|arm/v7)
        arch=armv7
        realm_arch=armv7-unknown-linux-musleabihf
        realm_sha=ceedaf367c78f911eac227b2b88b3132f964d05a8b71f7a6a7e429dc78ec1862
        gost_sha=721343061accae0003c380eec61188dda75f5d324ce9ffdd733c4251cb9d2210
        ;;
    *)
        echo "Unsupported Linux architecture: $1" >&2
        exit 2
        ;;
esac

case "$2" in
    /*) dest=$2 ;;
    *) dest="./$2" ;;
esac
mkdir -p "$dest"
for name in realm gost LICENSE.realm LICENSE.gost; do
    if [ -e "$dest/$name" ] || [ -L "$dest/$name" ]; then
        echo "Refusing to overwrite $dest/$name. Use an empty directory." >&2
        exit 1
    fi
done

staging=$(mktemp -d "$dest/.drivers.XXXXXXXX")
trap 'rm -rf "$staging"' EXIT
trap 'exit 1' HUP INT TERM

download() {
    file="$staging/$1.tar.gz"
    curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 3 \
        --connect-timeout 20 --max-time 180 --max-filesize 52428800 \
        -o "$file" "$2"
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum <"$file")
    else
        actual=$(shasum -a 256 <"$file")
    fi
    if [ "${actual%% *}" != "$3" ]; then
        echo "SHA-256 verification failed for $1" >&2
        exit 1
    fi
    tar -xzOf "$file" "$1" >"$staging/$1"
    test -s "$staging/$1"
    chmod 0755 "$staging/$1"
}

download realm "https://github.com/zhboner/realm/releases/download/v2.9.6/realm-$realm_arch.tar.gz" "$realm_sha"
download gost "https://github.com/go-gost/gost/releases/download/v3.3.3/gost_3.3.3_linux_$arch.tar.gz" "$gost_sha"
tar -xzOf "$staging/gost.tar.gz" LICENSE >"$staging/LICENSE.gost"
test -s "$staging/LICENSE.gost"
# The Realm archive contains only its executable. Preserve the upstream
# release notice from https://github.com/zhboner/realm/blob/v2.9.6/LICENSE
cat >"$staging/LICENSE.realm" <<'LICENSE'
MIT License

Copyright (c) 2020 zhboner

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
LICENSE
for name in LICENSE.realm LICENSE.gost realm gost; do
    mv "$staging/$name" "$dest/$name"
done
printf 'Verified Realm 2.9.6 and GOST 3.3.3 for Linux %s in %s\n' "$arch" "$dest"
