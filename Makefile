.PHONY: build test lint privacy

build:
	go build -o dist/foyle ./cmd/foyle

test:
	go test -race ./...
	bash scripts/privacy-check_test.sh

lint:
	golangci-lint run

privacy:
	bash scripts/privacy-check.sh
