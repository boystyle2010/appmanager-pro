# Image Go của AppManager Pro (kênh beta / tag go).
# Bản Python trên :latest không đụng file này. CI (release-go.yml) build và đẩy tag `beta`
# để app đang chạy :latest thấy kênh beta và tự cập nhật sang.
#   docker build -f Dockerfile.go -t appmanager-pro:beta .

FROM docker:29.10.2-cli AS docker-cli

FROM --platform=$BUILDPLATFORM node:lts-slim AS css
ARG TAILWIND_VERSION=4.3.5
WORKDIR /src
RUN npm init -y >/dev/null \
    && npm install --no-audit --no-fund --loglevel=error tailwindcss@${TAILWIND_VERSION} @tailwindcss/cli@${TAILWIND_VERSION}
COPY app/templates ./app/templates
COPY app/static ./app/static
RUN npx @tailwindcss/cli -i app/static/css/tailwind.input.css -o /out/tailwind.css --minify \
    && test -s /out/tailwind.css

FROM python:3.15.3-slim AS vendor
WORKDIR /src
COPY scripts/fetch_vendor.py scripts/fetch_vendor.py
COPY app/static app/static
RUN python scripts/fetch_vendor.py /src/app/static/vendor

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go/go.mod go/go.sum ./
RUN go mod download
COPY go/ ./
ARG TARGETOS TARGETARCH
ARG VERSION=0.0.0-dev
ARG GIT_SHA=
ARG BUILD_TIME=
RUN set -eu; \
    arm=""; \
    if [ "$TARGETARCH" = "arm" ]; then arm=7; fi; \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" GOARM="$arm" \
    go build -trimpath -ldflags "-s -w -X github.com/boystyle2010/appmanager-pro/go/internal/config.Version=${VERSION} -X github.com/boystyle2010/appmanager-pro/go/internal/config.Commit=${GIT_SHA} -X github.com/boystyle2010/appmanager-pro/go/internal/config.Built=${BUILD_TIME}" \
      -o /out/amp ./cmd/amp

FROM alpine:3.25.1

ENV APP_DATA_DIR=/app/data \
    CASAOS_APPS_DIR=/var/lib/casaos/apps \
    APPDATA_DIR=/DATA/AppData

WORKDIR /app

RUN apk add --no-cache ca-certificates \
    && mkdir -p /app/data /usr/local/libexec/docker/cli-plugins

COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=docker-cli /usr/local/libexec/docker/cli-plugins/docker-compose /usr/local/libexec/docker/cli-plugins/docker-compose
COPY --from=build /out/amp /usr/local/bin/amp
COPY scripts/python-shim.sh /usr/local/bin/python
RUN chmod 755 /usr/local/bin/python /usr/local/bin/amp /usr/local/bin/docker

COPY app/templates ./app/templates
COPY app/static ./app/static
COPY app/core/docker_client.py ./app/core/docker_client.py
COPY --from=css /out/tailwind.css ./app/static/css/tailwind.css
COPY --from=vendor /src/app/static/vendor ./app/static/vendor
COPY assets/ ./assets/
COPY LICENSE THIRD_PARTY_NOTICES.md ./
COPY licenses/ ./licenses/

EXPOSE 8000

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD ["amp", "healthcheck"]

CMD ["amp"]
