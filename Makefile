BINARY_NAME=wa-api

.PHONY: tidy test build run clean

tidy:
	go mod tidy

test:
	go test -v -race ./...

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o $(BINARY_NAME) ./cmd/server

run:
	go run ./cmd/server

clean:
	rm -f $(BINARY_NAME)
