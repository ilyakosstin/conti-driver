FROM node:24-bookworm-slim AS node

FROM node AS frontend
WORKDIR /build
COPY frontend/package*.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM golang:1.26-bookworm AS go-base

FROM go-base AS backend
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY defaults/ ./defaults/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/conti .

FROM node AS opencode-cli
ARG OPENCODE_VERSION=2.5.1
ARG TARGETARCH
RUN case "$TARGETARCH" in \
      amd64) package=@opencode/cli-linux-x64-baseline ;; \
      arm64) package=@opencode/cli-linux-arm64 ;; \
      *) printf 'Unsupported OpenCode target: %s\n' "$TARGETARCH" >&2; exit 1 ;; \
    esac \
 && npm install --prefix /opt/opencode --no-audit --no-fund --omit=optional "${package}@${OPENCODE_VERSION}" \
 && install -D "/opt/opencode/node_modules/${package}/bin/opencode" /out/opencode

FROM go-base AS runtime
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules/ /usr/local/lib/node_modules/
RUN ln -s /usr/local/lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
 && ln -s /usr/local/lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx \
 && sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
 && apt-get -o Acquire::https::Timeout=30 -o Acquire::Retries=3 update \
 && apt-get -o Acquire::https::Timeout=30 -o Acquire::Retries=3 install -y --no-install-recommends gh jq ripgrep \
 && rm -rf /var/lib/apt/lists/* \
 && git config --system --add credential.https://github.com.helper '!f() { if test "$(id -u)" = 10002 && test -r /run/conti-github/token; then /usr/local/bin/gh auth git-credential "$1"; fi; }; f' \
 && groupadd --gid 10001 conti-web \
 && useradd --uid 10001 --gid conti-web --no-create-home --shell /usr/sbin/nologin conti-web \
 && install -d -o conti-web -g conti-web -m 0700 /var/lib/conti-settings \
 && groupadd --gid 10002 conti \
 && useradd --uid 10002 --gid conti --create-home --shell /bin/bash conti \
 && install -d -o conti -g conti /workspace /home/conti/default \
 && ln -s /home/conti /home/agent \
 && install -d -o root -g conti -m 0750 /var/lib/conti-opencode /var/lib/conti-opencode/keys \
 && chmod 0700 /root
COPY --from=opencode-cli /out/opencode /usr/local/bin/opencode
COPY --from=backend /out/conti /usr/local/bin/conti
COPY --from=frontend /build/dist /srv/www
ENV WEB_DIST=/srv/www \
    OPENCODE_CONFIG=/var/lib/conti-opencode/opencode.json
COPY deploy/worker.sh /usr/local/bin/conti-worker
COPY --chmod=0755 deploy/agent-instructions.sh /usr/local/bin/conti-agent-instructions
COPY opencode-instructions/ /etc/conti/instructions/
COPY --chmod=0755 deploy/github-cli.sh /usr/local/bin/gh
COPY deploy/opencode.json deploy/routerai.json /etc/conti/
WORKDIR /workspace
ENTRYPOINT ["/bin/bash", "/usr/local/bin/conti-worker"]
