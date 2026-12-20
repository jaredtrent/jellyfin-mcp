# syntax=docker/dockerfile:1

# ---------- build stage ----------
FROM golang:1.27.5-alpine AS build

# Never silently fetch a different toolchain than the image ships (reproducibility).
ENV GOTOOLCHAIN=local
WORKDIR /src

# Download dependencies first for better layer caching.
COPY go.mod go.sum ./
RUN go mod download

# Build a static binary. VERSION is injected into the server's version string.
COPY . .
ARG VERSION=docker
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X github.com/jaredtrent/jellyfin-mcp/internal/server.version=${VERSION}" \
      -o /out/jellyfin-mcp .

# ---------- runtime stage ----------
FROM alpine:3.25

# ca-certificates: required for HTTPS connections to your Jellyfin server.
# tzdata: lets TZ set the time zone the server gives "today" and reads dates in.
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S jellyfin \
 && adduser -S -G jellyfin jellyfin

COPY --from=build /out/jellyfin-mcp /usr/local/bin/jellyfin-mcp
COPY --from=build /src/LICENSE /usr/share/licenses/jellyfin-mcp/LICENSE

# OCI and MCP Registry metadata (CI adds more org.opencontainers.image.* labels).
ARG VERSION=docker
ARG REVISION=unknown
LABEL io.modelcontextprotocol.server.name="io.github.jaredtrent/jellyfin-mcp" \
      org.opencontainers.image.title="jellyfin-mcp" \
      org.opencontainers.image.description="Model Context Protocol server for Jellyfin media servers" \
      org.opencontainers.image.source="https://github.com/jaredtrent/jellyfin-mcp" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"

USER jellyfin

# Streamable HTTP transport port when started with `--http --addr 0.0.0.0:8080`.
EXPOSE 8080

# Defaults to stdio transport (matching the standalone binary, npx, and MCP OCI
# registry conventions):
#
#   docker run -i --rm \
#     -e JELLYFIN_URL=http://host.docker.internal:8096 \
#     -e JELLYFIN_API_KEY=your_api_key \
#     ghcr.io/jaredtrent/jellyfin-mcp
#
# For Streamable HTTP transport instead, pass `--http --addr 0.0.0.0:8080` and a
# bearer token (REQUIRED for non-localhost binds; /health is unauthenticated for
# liveness checks, as configured in docker-compose.yml):
#
#   docker run -p 8080:8080 \
#     -e JELLYFIN_URL=https://jellyfin_host:8920 \
#     -e JELLYFIN_API_KEY=your_api_key \
#     -e HTTP_TOKEN=secret \
#     ghcr.io/jaredtrent/jellyfin-mcp --http --addr 0.0.0.0:8080
#
# Jellyfin config comes from env vars: JELLYFIN_URL, JELLYFIN_API_KEY (required),
# JELLYFIN_USER_ID (optional), TZ (optional).
ENTRYPOINT ["/usr/local/bin/jellyfin-mcp"]
