#!/bin/bash
# Crea PonteRemoto.exe da Linux. Serve Go e gcc/g++ mingw-w64 (Ubuntu: g++-mingw-w64-x86-64-posix nasm make git).
# A parita' di sorgente e strumenti il risultato e' identico byte per byte, ovunque sia la cartella.
set -euo pipefail
cd "$(dirname "$0")"
export GOOS=windows GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-w64-mingw32-gcc CXX=x86_64-w64-mingw32-g++ SOURCE_DATE_EPOCH=1767225600
./openh264.sh
x86_64-w64-mingw32-windres app.rc -O coff -o risorse_windows_amd64.syso
mkdir -p ../dist
go build -trimpath -buildvcs=false -ldflags '-s -w -H windowsgui -buildid=' -o ../dist/PonteRemoto.exe .
(cd ../dist && sha256sum PonteRemoto.exe)
