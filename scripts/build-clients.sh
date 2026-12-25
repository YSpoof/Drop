#!/bin/sh
# Builds the client programs that the server offers for download, under their
# stable names. A program whose cmd/ directory does not exist is left out.
# BUILD_SHA is the build identifier, "dev" without it. With the name of a cmd/
# directory, only its program is built.
# Usage: build-clients.sh <dir> [drop|desktop]
set -eu

usage() {
	echo "usage: $0 <dir> [drop|desktop]" >&2
	exit 2
}
[ $# -eq 1 ] || [ $# -eq 2 ] || usage
case ${2-} in
'' | drop | desktop) ;;
*) usage ;;
esac
only=${2-}
mkdir -p -- "$1"
out=$(CDPATH='' cd -- "$1" && pwd)
CDPATH='' cd -- "$(dirname -- "$0")/.."

export CGO_ENABLED=0 GOARCH=amd64
ldflags="-s -w -X drop/internal/build.Version=${BUILD_SHA:-dev}"

# build <os> <command> <file> [linker flags]
build() {
	GOOS=$1 go build -trimpath -ldflags "$ldflags ${4-}" -o "$out/$3" "./cmd/$2"
	echo "$3"
}

if [ "$only" != desktop ] && [ -d cmd/drop ]; then
	build linux drop Drop-cli-linux_x64
	build windows drop Drop-cli-win_x64.exe
fi
if [ "$only" != drop ] && [ -d cmd/desktop ]; then
	build linux desktop Drop-linux_x64
	build windows desktop Drop-win_x64.exe '-H windowsgui'
fi
