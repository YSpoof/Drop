#!/usr/bin/env bash
# Pushes a branch to GitHub without the directory .memories, which holds notes
# for the Gitea repository only. The history is written again from the first
# commit that has the directory: the same commits always give the same new
# ones, so each push is a fast-forward of the one before.
#
# Usage: scripts/push-github.sh [-n] [source] [target]
#   -n      only build the branch github-export and check it, push nothing
#   source  local branch or commit, default main
#   target  branch on GitHub, default main
# Needs a working tree without changes.
set -euo pipefail

push=true
if [ "${1:-}" = -n ]; then
	push=false
	shift
fi
from=${1:-main}
target=${2:-main}
branch=github-export

git branch -f "$branch" "$from"
first=$(git rev-list --reverse "$branch" -- .memories | awk 'NR == 1')
if [ -n "$first" ]; then
	FILTER_BRANCH_SQUELCH_WARNING=1 git filter-branch -f --prune-empty \
		--index-filter 'git rm -r -q --cached --ignore-unmatch .memories' \
		-- "$first^..$branch" >/dev/null
	git update-ref -d "refs/original/refs/heads/$branch"
fi

if [ -n "$(git rev-list -1 "$branch" -- .memories)" ]; then
	echo "push-github: .memories is still in the history of $branch" >&2
	exit 1
fi
if [ -n "$(git diff --name-only "$branch" "$from" -- . ':!.memories')" ]; then
	echo "push-github: $branch differs from $from in more than .memories" >&2
	exit 1
fi

if $push; then
	git push github "$branch:$target"
	git branch -q -D "$branch"
else
	echo "push-github: $branch is $(git rev-parse --short "$branch"), nothing pushed"
fi
