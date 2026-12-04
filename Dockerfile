# Build the API and outbox worker as separate, unprivileged runtime images.
# The API image never receives host/hypervisor access; host-agent privileges
# will be packaged and deployed separately with a much narrower boundary.
FROM golang:1.27.4-bookworm AS go-base
WORKDIR /src
COPY go.mod ./
COPY go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev

FROM go-base AS api-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-api ./cmd/api

FROM go-base AS outbox-worker-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-outbox-worker ./cmd/outbox-worker

FROM gcr.io/distroless/static-debian13:nonroot AS outbox-worker-runtime
COPY --from=outbox-worker-builder /out/mycloud-outbox-worker /mycloud-outbox-worker
USER nonroot:nonroot
ENTRYPOINT ["/mycloud-outbox-worker"]

FROM go-base AS quota-expiry-worker-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/mycloud-quota-expiry-worker ./cmd/quota-expiry-worker

FROM gcr.io/distroless/static-debian13:nonroot AS quota-expiry-worker-runtime
COPY --from=quota-expiry-worker-builder /out/mycloud-quota-expiry-worker /mycloud-quota-expiry-worker
USER nonroot:nonroot
ENTRYPOINT ["/mycloud-quota-expiry-worker"]
# Keep API runtime last so `docker build .` remains backward-compatible.
FROM gcr.io/distroless/static-debian13:nonroot AS api-runtime
COPY --from=api-builder /out/mycloud-api /mycloud-api
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/mycloud-api"]
