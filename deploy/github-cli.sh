#!/bin/sh
set -eu

token_file=/run/conti-github/token
if [ "$(id -u)" = 10002 ] && [ -r "$token_file" ]; then
    GH_TOKEN=$(cat "$token_file")
    export GH_TOKEN
fi

exec /usr/bin/gh "$@"
