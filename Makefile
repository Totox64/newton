.PHONY: build test vet

build:
	go build -o bin/newton ./cmd/newton

test:
	go test ./...

vet:
	go vet ./...
