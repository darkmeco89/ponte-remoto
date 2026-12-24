#!/bin/bash
# Scarica il codice di OpenH264 (Cisco, licenza BSD) alla versione fissata e lo compila per Windows.
# Il commit e' controllato: se il contenuto non e' quello atteso, si ferma.
set -euo pipefail
cd "$(dirname "$0")"
VER=v2.6.0
COMMIT=652bdb7719f30b52b08e506645a7322ff1b2cc6f
OUT=third_party/openh264/libopenh264.a
[ -f "$OUT" ] && { echo "OpenH264 gia' pronto"; exit 0; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
git clone -q --depth 1 -b "$VER" https://github.com/cisco/openh264 "$D/o" 2>/dev/null
[ "$(git -C "$D/o" rev-parse HEAD)" = "$COMMIT" ] || { echo "OpenH264: commit inatteso"; exit 1; }
make -C "$D/o" -j"$(nproc)" OS=mingw_nt ARCH=x86_64 BUILDTYPE=Release CC=x86_64-w64-mingw32-gcc CXX=x86_64-w64-mingw32-g++ \
  AR=x86_64-w64-mingw32-ar libopenh264.a >"$D/log" 2>&1 || { tail -20 "$D/log"; exit 1; }
x86_64-w64-mingw32-ranlib -D "$D/o/libopenh264.a"
cp "$D/o/libopenh264.a" "$OUT"
cp "$D/o"/codec/api/wels/*.h "$D/o/LICENSE" third_party/openh264/
