# Build image only; this does not grant host/hypervisor access to the API container.
FROM golang:1.27.4-bookworm AS builder
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/mycloud-api ./cmd/api

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=builder /out/mycloud-api /mycloud-api
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/mycloud-api"]
