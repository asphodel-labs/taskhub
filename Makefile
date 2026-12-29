.PHONY: build test lint demo

build:
	go build -o bin/taskhub ./cmd/taskhub

test:
	go test ./...
	@if command -v node >/dev/null 2>&1; then node --test web/logic.test.mjs; else echo "node not installed, the tests of the page are skipped"; fi

lint:
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	go vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; else echo "golangci-lint not installed, skipped"; fi

demo:
	go run ./cmd/taskhub serve --demo
