#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
mkdir -p local
for secret in local/github-token; do
    [[ -e "$secret" ]] || touch "$secret"
done
if [[ ! -f local/beta-user.env ]]; then
    printf 'BETA_LOGIN=test\nBETA_PASSWORD=%s\n' "$(openssl rand -hex 24)" > local/beta-user.env
fi
if [[ ! -f local/gateway.env ]]; then
    {
        printf 'JWT_KEY=%s\n' "$(openssl rand -hex 32)"
        printf 'BETA_OPENCODE_PASSWORD=%s\n' "$(openssl rand -hex 32)"
    } > local/gateway.env
fi
for worker in beta; do
    [[ -f "local/$worker-remotes.json" ]] || printf '{}\n' > "local/$worker-remotes.json"
    [[ -f "local/$worker-provider.env" ]] || touch "local/$worker-provider.env"
    password=$(sed -n "s/^${worker^^}_OPENCODE_PASSWORD=//p" local/gateway.env)
    [[ -n "$password" ]]
    printf 'OPENCODE_PASSWORD=%s\n' "$password" > "local/$worker-opencode.env"
done
