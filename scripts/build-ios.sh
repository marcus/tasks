#!/bin/bash
# Build the embedded engine for an arm64 iPhone and Apple Silicon simulator.
set -euo pipefail
if [[ ${1:-} == --clang ]]; then
  shift
  exec "$DAYMARK_CLANG" -target "$DAYMARK_TARGET" -isysroot "$SDKROOT" "$@"
fi
usage() { echo "usage: scripts/build-ios.sh --output DIR [--sdk iphonesimulator|iphoneos]" >&2; exit 2; }
output=
sdks=(iphonesimulator iphoneos)
while (($#)); do
  case "$1" in
    --output) [[ -n ${2:-} ]] || usage; output=$2; shift 2 ;;
    --sdk) case ${2:-} in iphonesimulator|iphoneos) sdks=("$2");; *) usage;; esac; shift 2 ;;
    *) usage ;;
  esac
done
[[ -n $output ]] || usage
mkdir -p "$output"
output=$(cd "$output" && pwd)
cd "$(dirname "$0")/.."

export DEVELOPER_DIR="${DEVELOPER_DIR:-$(xcode-select -p)}"
if [[ $DEVELOPER_DIR == */CommandLineTools && -d /Applications/Xcode.app/Contents/Developer ]]; then
  export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
fi
export GOOS=ios GOARCH=arm64 CGO_ENABLED=1
export CC="\"$PWD/scripts/build-ios.sh\" --clang"
for sdk in "${sdks[@]}"; do
  (
    SDKROOT=$(xcrun --sdk "$sdk" --show-sdk-path)
    DAYMARK_CLANG=$(xcrun --sdk "$sdk" --find clang)
    DAYMARK_TARGET=arm64-apple-ios26.0
    if [[ $sdk == iphonesimulator ]]; then DAYMARK_TARGET+=-simulator; fi
    export SDKROOT DAYMARK_CLANG DAYMARK_TARGET
    # GOOS and GOARCH are identical. Keep cgo objects distinct in Go's cache.
    export CGO_CFLAGS="-O2 -target $DAYMARK_TARGET"
    export CGO_LDFLAGS="-target $DAYMARK_TARGET"
    dest="$output/$sdk"
    mkdir -p "$dest"
    work=$(mktemp -d "$dest/build.XXXXXX")
    trap 'rm -rf "$work"' EXIT
    go build -trimpath -buildmode=c-archive -o "$work/libDaymarkTasks.a" ./cmd/tasks-api
    grep -q 'DaymarkRequest(' "$work/libDaymarkTasks.h"
    mv "$work/libDaymarkTasks.h" "$work/libDaymarkTasks.a" "$dest/"
    echo "$dest/libDaymarkTasks.a"
  )
done
