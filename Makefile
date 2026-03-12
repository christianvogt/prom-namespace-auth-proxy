IMAGE ?= quay.io/christianvogt/prom-namespace-auth-proxy:latest
VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo "dev")
BINARY := bin/proxy

.PHONY: build test lint image push image-push generate verify clean

## build: Compile the proxy binary to bin/proxy
build:
	CGO_ENABLED=0 go build -ldflags="-X main.version=$(VERSION)" -o $(BINARY) ./cmd/proxy

## test: Run all unit tests
test:
	go test -race -count=1 ./...

## lint: Run golangci-lint
lint:
	golangci-lint run ./...

## image: Build container image
image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

## push: Push container image
push:
	docker push $(IMAGE)

## image-push: Build and push container image
image-push: image push

## generate: Run code generation (placeholder)
generate:
	go generate ./...

## verify: Ensure generated files are committed (CI gate)
verify:
	hack/verify.sh

## clean: Remove build artifacts
clean:
	rm -rf bin/

## help: Show this help
help:
	@grep -E '^## ' Makefile | sed 's/## //' | column -t -s ':'
