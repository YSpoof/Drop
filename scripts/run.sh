#!/bin/sh
# Runs a build or test command in a systemd scope with hard limits on memory,
# tasks, CPU and time, at low priority and without core dumps.
# Usage: run.sh [-m MEM] [-t TASKS] [-s SECONDS] <command> [args...]
set -eu

usage() {
	echo "usage: $0 [-m MEM] [-t TASKS] [-s SECONDS] <command> [args...]" >&2
	exit 2
}

mem=1G
tasks=256
secs=180
while getopts m:t:s: opt; do
	case $opt in
	m) mem=$OPTARG ;;
	t) tasks=$OPTARG ;;
	s) secs=$OPTARG ;;
	*) usage ;;
	esac
done
shift $((OPTIND - 1))
[ $# -gt 0 ] || usage

# The system /tmp has a small quota, so Go builds inside the repository.
root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
# -trimpath is this PC's rule for the shared build cache: keep it when changing the flags.
export GOFLAGS="${GOFLAGS:--p=2 -trimpath}"
# A templstack tool built with -trimpath cannot find the Go tree by itself.
export GOROOT="${GOROOT:-$(go env GOROOT)}"
export GOTMPDIR="${GOTMPDIR:-$root/.gotmp}"
mkdir -p "$GOTMPDIR"

exec systemd-run --user --scope --quiet \
	-p MemoryMax="$mem" -p MemorySwapMax=0 -p TasksMax="$tasks" \
	-p CPUQuota=200% -p CPUWeight=20 -- \
	timeout "$secs" nice -n 19 ionice -c 3 \
	sh -c 'ulimit -c 0; exec "$@"' sh "$@"
