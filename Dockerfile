FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build
COPY scripts/licenses.sh /licenses.sh
RUN npm ls --omit=dev --all --parseable | tail -n +2 \
    | while read -r dir; do echo "${dir##*/node_modules/} $dir"; done | sh /licenses.sh /licenses

FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist ./web/dist
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X main.version=$VERSION" -o /out/gozcutelemetri ./cmd/gozcutelemetri \
    && mkdir -p /out/data
RUN { echo "go $(go env GOROOT)"; \
      GOOS=$TARGETOS GOARCH=$TARGETARCH go list -deps \
        -f '{{with .Module}}{{.Path}} {{.Dir}}{{end}}' ./cmd/gozcutelemetri | sort -u; } \
    | sh scripts/licenses.sh /out/licenses

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/spartaskai/gozcutelemetri" \
      org.opencontainers.image.description="Metrics and access-log statistics for your servers" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/gozcutelemetri /usr/local/bin/gozcutelemetri
COPY --from=build --chown=65532:65532 --chmod=700 /out/data /var/lib/gozcutelemetri
COPY --from=build /out/licenses /usr/share/licenses/gozcutelemetri
COPY --from=web /licenses /usr/share/licenses/gozcutelemetri/panel
ENTRYPOINT ["/usr/local/bin/gozcutelemetri"]
CMD ["server"]
