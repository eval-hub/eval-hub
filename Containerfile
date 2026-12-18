# Multi-stage build for the evaluation hub Go service
# Build stage
FROM --platform=$BUILDPLATFORM registry.access.redhat.com/ubi10/go-toolset:1.27 AS builder

ARG TARGETARCH

USER 0

# Set working directory
WORKDIR /build

# Copy go mod files first for better caching
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build arguments for versioning, please ensure to modify also in the Runtime stage below
ARG BUILD_NUMBER=1.1.1
ARG BUILD_DATE
ARG BUILD_PACKAGE=main
ARG GIT_HASH
ARG LD_FLAGS="-w -s -X '${BUILD_PACKAGE}.Build=${BUILD_NUMBER}' -X '${BUILD_PACKAGE}.BuildDate=${BUILD_DATE}' -X '${BUILD_PACKAGE}.GitHash=${GIT_HASH}'"

# Build eval-hub binary
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -ldflags="${LD_FLAGS}" \
    -a -installsuffix cgo \
    -o eval-hub \
    ./cmd/eval_hub

# Build eval-runtime-sidecar binary (same image can run either via container command override)
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -ldflags="${LD_FLAGS}" \
    -a -installsuffix cgo \
    -o eval-runtime-sidecar \
    ./cmd/eval_runtime_sidecar

# Build the eval runtime init binary (S3 test-data download)
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -ldflags="${LD_FLAGS}" \
    -a -installsuffix cgo \
    -o eval-runtime-init \
    ./cmd/eval_runtime_init

# Build evalhub-mcp binary
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -ldflags="${LD_FLAGS}" \
    -a -installsuffix cgo \
    -o evalhub-mcp \
    ./cmd/evalhub_mcp

# Build the isolated collection-generation workload runner.
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -ldflags="${LD_FLAGS}" \
    -a -installsuffix cgo \
    -o eval-generation-worker \
    ./cmd/eval_generation_worker

# Build the OpenShell reference agent and its lookup service.
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -ldflags="${LD_FLAGS}" -trimpath -buildvcs=false \
    -o reference-agent \
    ./cmd/reference_agent

# Runtime stage
FROM registry.access.redhat.com/ubi10/ubi-minimal:latest

# Create user and app directory.
# UBI 10 minimal no longer ships shadow-utils (groupadd/useradd), so install it
# for the user creation step and clean the package metadata in the same layer.
RUN microdnf install -y shadow-utils && \
    groupadd -g 1000 evalhub && \
    useradd -u 1000 -g evalhub -s /bin/bash -m evalhub && \
    mkdir -p /app/docs && \
    chown -R evalhub:evalhub /app && \
    microdnf clean all && \
    rm -rf /var/cache/dnf /var/cache/yum /var/cache/libdnf5

# Copy binaries from builder
COPY --from=builder --chown=evalhub:evalhub /build/eval-hub /app/eval-hub
COPY --from=builder --chown=evalhub:evalhub /build/eval-runtime-sidecar /app/eval-runtime-sidecar
COPY --from=builder --chown=evalhub:evalhub /build/eval-runtime-init /app/eval-runtime-init
COPY --from=builder --chown=evalhub:evalhub /build/evalhub-mcp /app/evalhub-mcp
COPY --from=builder --chown=evalhub:evalhub /build/eval-generation-worker /app/eval-generation-worker
COPY --from=builder --chown=evalhub:evalhub /build/reference-agent /app/reference-agent

# The swagger source files required for the openapi.yaml and docs
COPY --chown=evalhub:evalhub docs/openapi.* /app/docs/

# Set working directory
WORKDIR /app

# Switch to non-root user (numeric UID so Kubernetes runAsNonRoot can verify)
USER 1000

# Expose service port
EXPOSE 8080
EXPOSE 8081

# Environment variables
ENV PORT=8080 \
    TZ=UTC

# Redeclare build ARGs for labels (ARGs don't cross stage boundaries)
ARG BUILD_NUMBER=1.1.1
ARG BUILD_DATE

# Labels for metadata
LABEL org.opencontainers.image.title="eval-hub" \
      org.opencontainers.image.description="Evaluation Hub REST API service" \
      org.opencontainers.image.version="${BUILD_NUMBER}" \
      org.opencontainers.image.created="${BUILD_DATE}" \
      org.opencontainers.image.authors="eval-hub" \
      org.opencontainers.image.vendor="eval-hub"

# Health check removed - wget not available without package installation
# HEALTHCHECK NONE

# Run the binary
CMD ["/app/eval-hub"]

# Run MCP server in HTTP mode by default
# CMD ["/app/evalhub-mcp", "--transport", "http", "--host", "0.0.0.0", "--port", "3001"]
