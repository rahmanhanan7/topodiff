# syntax=docker/dockerfile:1

FROM golang:1.23-alpine AS builder
WORKDIR /src

ARG VERSION=dev
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/topodiff ./cmd/topodiff

FROM alpine:3.21
RUN apk add --no-cache git ca-certificates \
    && adduser -D -u 10001 topodiff

COPY --from=builder /out/topodiff /usr/local/bin/topodiff

USER topodiff
WORKDIR /workspace
ENTRYPOINT ["topodiff"]
