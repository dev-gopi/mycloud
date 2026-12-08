# Build the API and outbox worker as separate, unprivileged runtime images.
# The API image never receives host/hypervisor access; host-agent privileges
# will be packaged and deployed separately with a much narrower boundary.
FROM golang:1.27.4-bookworm AS go-base
WORKDIR /src
COPY go.mod ./
COPY go.sum ./
RUN go mod download
# Runtime binaries only depend on application source. Keeping the build
# context explicit prevents release notes, local orchestration, test fixtures,
# and operational scripts from being copied into an image build layer.
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY api/openapi/ ./api/openapi/
ARG VERSION=dev

FROM go-base AS api-builder
RUN mkdir -p /out/image-store && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-api ./cmd/api

FROM go-base AS outbox-worker-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-outbox-worker ./cmd/worker/outbox

FROM gcr.io/distroless/static-debian13:nonroot AS outbox-worker-runtime
COPY --from=outbox-worker-builder /out/mycloud-outbox-worker /mycloud-outbox-worker
USER nonroot:nonroot
ENTRYPOINT ["/mycloud-outbox-worker"]


FROM go-base AS provisioning-worker-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-provisioning-worker ./cmd/worker/provisioning

FROM go-base AS host-agent-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-host-agent ./cmd/host-agent

FROM gcr.io/distroless/static-debian13:nonroot AS provisioning-worker-runtime
COPY --from=provisioning-worker-builder /out/mycloud-provisioning-worker /mycloud-provisioning-worker
USER nonroot:nonroot
ENTRYPOINT ["/mycloud-provisioning-worker"]

FROM go-base AS quota-expiry-worker-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-quota-expiry-worker ./cmd/worker/quota-expiry

FROM gcr.io/distroless/static-debian13:nonroot AS quota-expiry-worker-runtime
COPY --from=quota-expiry-worker-builder /out/mycloud-quota-expiry-worker /mycloud-quota-expiry-worker
USER nonroot:nonroot
ENTRYPOINT ["/mycloud-quota-expiry-worker"]
# Keep API runtime last so `docker build .` remains backward-compatible.
FROM gcr.io/distroless/static-debian13:nonroot AS api-runtime
COPY --from=api-builder /out/mycloud-api /mycloud-api
COPY --chown=nonroot:nonroot --from=api-builder /out/image-store /var/lib/mycloud/image-store
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/mycloud-api"]
