#!/bin/bash
set -euo pipefail

export LC_ALL=C
shopt -s nullglob
sources=(/etc/conti/instructions/*.md)
directory="$HOME/.config/opencode"
mkdir -p "$directory"
temporary=$(mktemp "$directory/.AGENTS.XXXXXX")
trap 'unlink "$temporary"' EXIT

if (("${#sources[@]}" > 0)); then
    cat -- "${sources[@]}" > "$temporary"
fi
mv -fT -- "$temporary" "$directory/AGENTS.md"
trap - EXIT

if (($# > 0)); then
    exec opencode "$@"
fi
