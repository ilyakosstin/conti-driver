#!/bin/bash
set -euo pipefail

directory="$HOME/.config/opencode"
mkdir -p "$directory"
temporary=$(mktemp "$directory/.AGENTS.XXXXXX")
trap 'unlink "$temporary"' EXIT

/usr/local/bin/conti agent-instructions > "$temporary"
mv -fT -- "$temporary" "$directory/AGENTS.md"
trap - EXIT

if (($# > 0)); then
    exec opencode "$@"
fi
