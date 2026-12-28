# =============================================================================
# Build Stage - Compile Go binary
# =============================================================================
FROM casjaysdev/go:latest AS builder

ENV GOMODCACHE=/usr/local/share/go/pkg/mod \
    GOCACHE=/usr/local/share/go/cache

ARG TARGETARCH
ARG VERSION=dev
ARG BUILD_DATE
ARG BUILD_EPOCH
ARG COMMIT_ID
ARG PROJECT_ORG
ARG INTERNAL_NAME
# Optional: set via --build-arg OFFICIAL_SITE=... (empty by default)
ARG OFFICIAL_SITE

WORKDIR /app

# Copy go.mod first for layer caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source and build
COPY . .
RUN set -eu; \
    : "${PROJECT_ORG:?PROJECT_ORG build arg is required}"; \
    : "${INTERNAL_NAME:?INTERNAL_NAME build arg is required}"; \
    PROJECT_TMP_DIR="${TMPDIR:-$HOME/.local/tmp}/${PROJECT_ORG}/${INTERNAL_NAME}"; \
    mkdir -p "${PROJECT_TMP_DIR}/runs"; \
    API_RUN="$(mktemp -d "${PROJECT_TMP_DIR}/runs/${INTERNAL_NAME}-docker-XXXXXX")"; \
    trap 'rm -r -- "$API_RUN"' EXIT; \
    mkdir -m 0700 "${API_RUN}/generated-api"; \
    go run ./src/swagger/generate --output-dir "${API_RUN}/generated-api"; \
    cmp src/swagger/openapi.json "${API_RUN}/generated-api/openapi.json"; \
    cmp src/graphql/schema.graphql "${API_RUN}/generated-api/schema.graphql"
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -buildvcs=false -trimpath \
    -ldflags "-s -w -X 'main.Version=${VERSION}' -X 'main.CommitID=${COMMIT_ID}' -X 'main.BuildEpoch=${BUILD_EPOCH}' -X 'main.OfficialSite=${OFFICIAL_SITE}'" \
    -o /app/binary/wthr ./src

# =============================================================================
# Runtime Stage - Minimal Alpine image
# =============================================================================
FROM alpine:latest

# ARGs for build-time values (set by docker build --build-arg)
ARG VERSION=dev
ARG BUILD_DATE
ARG BUILD_EPOCH
ARG COMMIT_ID
ARG LICENSE=GPL-3.0-or-later

# No LABEL blocks — all image metadata is applied as OCI annotations at build time.
# Pass --annotation flags to docker buildx build (or use docker/metadata-action
# annotations: output in GitHub Actions). Annotations attach to the manifest index
# and are visible on multiarch pulls. LABEL applies only to per-platform layers.
# See dockerfile_conventions.md → OCI Annotations.

# Install required packages
# Upgrade first so base-image system libs (e.g. libcrypto3/libssl3) get the
# latest patched build even when a stale alpine:latest layer is cache-hit,
# instead of only patching the packages this line explicitly adds.
# NOTE: Tor binary installed but NOT configured here - binary handles all Tor setup (see PART 32)
RUN apk upgrade --no-cache && \
    apk add --no-cache \
    git \
    curl \
    bash \
    tini \
    tor \
    i2pd \
    tzdata \
    ca-certificates

# NO directory creation - binary handles ALL setup based on env vars
# This allows users to override CONFIG_DIR, DATA_DIR, etc.
# Docker volume mounts auto-create mount points

# Copy binary from builder stage (multi-stage build)
COPY --from=builder /app/binary/wthr /usr/local/bin/wthr

# Copy BUILD-TIME overlay (entrypoint.sh) from docker/rootfs/ into image
# Note: This is docker/rootfs/ (build context), NOT runtime ./volumes/ mounts
COPY docker/rootfs/ /

# Copy Dockerfile to image (for reference and backup)
COPY docker/Dockerfile /root/Dockerfile

# Make all binaries/scripts in /usr/local/bin executable (755)
RUN chmod 755 /usr/local/bin/*

# Set environment
# Note: Tor available (binary installed) but server binary controls Tor startup (see PART 32)
# MODE is never baked into the image — binary defaults to production; compose files set MODE explicitly
ENV TZ=America/New_York \
    DATABASE_DIR=/data/db/sqlite

# Expose internal port (always 80)
EXPOSE 80

# Stop signal for graceful shutdown
STOPSIGNAL SIGRTMIN+3

# Health check
HEALTHCHECK --start-period=10m --interval=5m --timeout=15s --retries=3 \
    CMD /usr/local/bin/wthr --status || exit 1

# Use tini as init with signal propagation
# -p SIGTERM: propagate SIGTERM to child processes
ENTRYPOINT [ "tini", "-p", "SIGTERM", "--", "/usr/local/bin/entrypoint.sh" ]
