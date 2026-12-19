# lelu-extmcp: the Lelu ExtMCP processor for agentgateway.
# Build from the repository root:
#   docker build -f integrations/agentgateway/Dockerfile -t lelu-extmcp .

FROM golang:1.26-alpine AS builder
WORKDIR /build
COPY integrations/agentgateway/go.mod integrations/agentgateway/go.sum ./
RUN go mod download
COPY integrations/agentgateway/ .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/lelu-extmcp ./cmd/lelu-extmcp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/lelu-extmcp /lelu-extmcp
EXPOSE 9001
USER nonroot:nonroot
ENTRYPOINT ["/lelu-extmcp"]
