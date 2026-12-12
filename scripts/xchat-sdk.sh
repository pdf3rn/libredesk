#!/bin/sh
# Prepares the X Chat SDK (Chat XDK) for a cgo build of Libredesk with X support.
#
# The SDK ships prebuilt Rust static libraries that carry LLVM bitcode sections. Go refuses
# to link those ("disallowed LTO section .llvmbc") and there is no switch to allow it, so
# this script copies the module outside the module cache, strips the sections, and writes a
# go.work that points the build at the copy. Linux only (glibc and musl, amd64 and arm64).
#
# Usage: scripts/xchat-sdk.sh [dir]   (default: $XCHAT_SDK_DIR or ~/.cache/libredesk-xchat)
# Then:  GOWORK=<dir>/go.work CGO_ENABLED=1 go build -tags xchat ./cmd/
# Add the `musl` tag on Alpine.
set -eu

ROOT=$(cd "$(dirname "$0")/.." && pwd)
DEST=${1:-${XCHAT_SDK_DIR:-$HOME/.cache/libredesk-xchat}}
MODULE=github.com/xdevplatform/chat-xdk/go/chatxdk

if [ "$(uname -s)" != "Linux" ]; then
	echo "xchat-sdk: only Linux builds are supported" >&2
	exit 1
fi

OBJCOPY=$(command -v llvm-objcopy || true)
if [ -z "$OBJCOPY" ]; then
	OBJCOPY=$(ls /usr/lib/llvm*/bin/llvm-objcopy 2>/dev/null | tail -n 1 || true)
fi
if [ -z "$OBJCOPY" ]; then
	echo "xchat-sdk: llvm-objcopy not found (install llvm)" >&2
	exit 1
fi

cd "$ROOT"
VERSION=$(GOWORK=off go list -m -f '{{.Version}}' "$MODULE")
SRC=$(GOWORK=off go mod download -json "$MODULE@$VERSION" | sed -n 's/^[[:space:]]*"Dir": "\(.*\)",$/\1/p')
if [ -z "$SRC" ] || [ ! -d "$SRC" ]; then
	echo "xchat-sdk: could not download $MODULE@$VERSION" >&2
	exit 1
fi

mkdir -p "$DEST"
DEST=$(cd "$DEST" && pwd)
rm -rf "$DEST/chatxdk"
cp -R "$SRC" "$DEST/chatxdk"
chmod -R u+w "$DEST/chatxdk"
rm -rf "$DEST"/chatxdk/libs/darwin_*
for lib in "$DEST"/chatxdk/libs/linux_*/libchat_xdk_ffi.a; do
	"$OBJCOPY" --remove-section=.llvmbc --remove-section=.llvmcmd "$lib"
done

GOVERSION=$(awk '/^go /{print $2}' go.mod)
cat >"$DEST/go.work" <<WORK
go $GOVERSION

use $ROOT

replace $MODULE $VERSION => $DEST/chatxdk
WORK
echo "$DEST/go.work"
