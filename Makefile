.PHONY: build test vet lint check

build:
	go build -o bin/newton ./cmd/newton

test:
	go test ./...

vet:
	go vet ./...

# lint échoue si un fichier Go n'est pas formaté par gofmt, puis lance go vet.
lint:
	@files=$$(gofmt -l .); if [ -n "$$files" ]; then echo "Fichiers à formater (gofmt -w) :"; echo "$$files"; exit 1; fi
	go vet ./...

check: lint test build
