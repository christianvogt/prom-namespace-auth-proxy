# Stage 1: Build
FROM registry.access.redhat.com/ubi9/go-toolset:latest AS builder
USER 0

ARG VERSION=dev

WORKDIR /workspace
COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags="-X main.version=${VERSION} -w -s" \
    -o /workspace/bin/proxy \
    ./cmd/proxy

# Stage 2: Minimal runtime image
FROM registry.access.redhat.com/ubi9/ubi-minimal:latest

WORKDIR /app

COPY --from=builder /workspace/bin/proxy /app/proxy

# OpenShift arbitrary UID compatibility:
# - chown to root group (0) so the file is accessible under any UID
# - chmod g=u so group permissions mirror user permissions
RUN chown 1001:0 /app/proxy && chmod g=u /app/proxy

USER 1001

ENTRYPOINT ["/app/proxy"]
