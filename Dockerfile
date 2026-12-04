# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/kvideo ./cmd/kvideo

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 65532 kvideo
WORKDIR /app
COPY --from=build /out/kvideo /usr/local/bin/kvideo
USER 65532:65532
ENV ADDR=:3000 DATA_DIR=/data TZ=Asia/Shanghai
EXPOSE 3000
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
  CMD wget -qO- http://127.0.0.1:3000/api/ping >/dev/null 2>&1 || exit 1
ENTRYPOINT ["/usr/local/bin/kvideo"]
