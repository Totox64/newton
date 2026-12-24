.PHONY: build test vet lint check test-scripts essai

# build construit Newton et le faux CLI de l'instance de test.
LDFLAGS = -X main.commit=$(shell git rev-parse HEAD 2>/dev/null) -X main.sourceDir=$(CURDIR)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/newton ./cmd/newton
	go build -o bin/fakeclaude ./cmd/fakeclaude

# essai lance une instance de test (127.0.0.1:7778, données temporaires, faux CLI). ARGS pour d'autres drapeaux.
essai: build
	./bin/newton serve --test $(ARGS)

test:
	go test -timeout 0 ./...

vet:
	go vet ./...

# lint échoue si un fichier Go n'est pas formaté par gofmt, puis lance go vet.
lint:
	@files=$$(gofmt -l .); if [ -n "$$files" ]; then echo "Fichiers à formater (gofmt -w) :"; echo "$$files"; exit 1; fi
	go vet ./...

# test-scripts teste les scripts du dépôt (installation du Docker réservé, à blanc).
test-scripts:
	sh scripts/docker-agents_test.sh

check: lint test test-scripts build
