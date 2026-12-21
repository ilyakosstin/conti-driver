#!/bin/bash
set -euo pipefail

chown conti:conti /workspace /home/conti
chmod 0700 /root
chmod 0750 /home/conti
install -d -m 0755 /root/default
setpriv --reuid=conti --regid=conti --init-groups -- mkdir -p /home/conti/default

github_token_source=/run/conti-github-token
if [[ -f "$github_token_source" && -s "$github_token_source" ]]; then
    github_token=$(cat "$github_token_source")
    github_token=${github_token%$'\r'}
    if [[ ! "$github_token" =~ ^github_pat_[a-zA-Z0-9_]+$ ]]; then
        printf '%s\n' 'Put only the fine-grained GitHub token in local/github-token.' >&2
        exit 1
    fi
    install -d -o root -g conti -m 0750 /run/conti-github
    (umask 027; printf '%s\n' "$github_token" > /run/conti-github/token)
    chgrp conti /run/conti-github/token
    unset github_token
    if ! setpriv --reuid=conti --regid=conti --init-groups -- test -r /run/conti-github/token; then
        printf '%s\n' 'The conti user cannot read the GitHub token.' >&2
        exit 1
    fi
fi

managed=/var/lib/conti-opencode
install -d -o root -g conti -m 0750 "$managed" "$managed/keys"
if [[ ! -f "$managed/opencode.json" ]]; then
    install -o root -g conti -m 0640 /etc/conti/opencode.json "$managed/opencode.json"
fi
if jq -e --arg legacy "$managed/AGENTS.md" 'any(.instructions[]?; . == $legacy)' "$managed/opencode.json" >/dev/null; then
    updated=$(mktemp "$managed/.opencode.XXXXXX")
    jq --arg legacy "$managed/AGENTS.md" '.instructions |= map(select(. != $legacy))' "$managed/opencode.json" > "$updated"
    chown root:conti "$updated"
    chmod 0640 "$updated"
    mv -fT -- "$updated" "$managed/opencode.json"
fi

HOME=/root /usr/local/bin/conti-agent-instructions
setpriv --reuid=conti --regid=conti --init-groups -- env HOME=/home/conti /usr/local/bin/conti-agent-instructions

setpriv --reuid=conti-web --regid=conti-web --init-groups -- conti &
gateway_pid=$!
unset JWT_KEY BETA_LOGIN BETA_PASSWORD ROUTERAI_API_KEY

conti runner &
runner_pid=$!
shutdown() {
    trap '' TERM INT
    kill -TERM "$gateway_pid" "$runner_pid" 2>/dev/null || true
    wait "$gateway_pid" || true
    wait "$runner_pid" || true
}
trap 'shutdown; exit 0' TERM INT
status=0
wait -n "$gateway_pid" "$runner_pid" || status=$?
shutdown
exit "$status"
