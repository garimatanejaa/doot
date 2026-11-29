# syntax=docker/dockerfile:1
#
# Doot, built small and run as a non-root user. The final image has no shell and
# no package manager; its health check is the binary's own `doot healthcheck`.

# The home page: a static Next.js export, built here and embedded into the Go binary below.
# Node is used only to build; it is not in the final image.
FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS web
WORKDIR /web
ENV NEXT_TELEMETRY_DISABLED=1
COPY web/package.json web/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY web/ ./
RUN npm run build

# The build always runs natively; Go cross-compiles for the target, so building the
# arm64 image (Raspberry Pi, ARM servers) needs no emulation and is fast.
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Put the built home page where internal/web embeds it (replacing the placeholder).
COPY --from=web /web/out ./internal/web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -ldflags="-s -w" -o /out/doot ./cmd/doot \
 && mkdir -p /out/data && chmod 700 /out/data

# distroless "nonroot" runs as uid 65532 and includes the CA certificates Doot
# needs to reach the model provider over HTTPS.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/doot /doot
# /data holds the SQLite file; a named volume mounted here inherits this ownership.
COPY --from=build --chown=65532:65532 /out/data /data
ENV DOOT_DB=/data/doot.db
USER 65532:65532
EXPOSE 8080 8081
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["/doot", "healthcheck"]
ENTRYPOINT ["/doot"]
