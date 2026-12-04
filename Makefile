BINARY ?= bin/kvideo.exe
VERSION ?= 5.0.0-go

.PHONY: build run test vet lint clean linux docker

build:
	go build -o $(BINARY) ./cmd/kvideo

run: build
	DATA_DIR=./data PROXY_ALLOW_PRIVATE=true COOKIE_SECURE=false PORT=3932 \
	ADMIN_PASSWORD=${ADMIN_PASSWORD:-change-me} go run ./cmd/kvideo

test:
	go test ./...

vet:
	go vet ./...

linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/kvideo-linux ./cmd/kvideo

docker:
	docker compose up -d --build

clean:
	rm -rf bin dist testmedia/*.ts

