BINARY := miranda-baby-terminal
CMD := ./cmd/miranda-baby-terminal

.PHONY: build run fmt lint test check tools deploy css

build: css
	CGO_ENABLED=0 go build -o $(BINARY) $(CMD)

run: build
	./$(BINARY)

fmt:
	gofmt -w .
	goimports -w .

lint:
	golangci-lint run ./...

test:
	go test ./... -race

check: fmt lint test

css:
	./scripts/build-css.sh

tools:
	go install golang.org/x/tools/cmd/goimports@latest
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
	./scripts/download-tailwindcli.sh

deploy:
	./scripts/deploy.sh