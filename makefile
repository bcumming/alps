.PHONY: all alps server test

all: alps server

# the client
alps:
	go build -o bin/alps ./cmd/alps

# the server: build both arm64 and amd64 targets
server:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bin/alps-linux-arm64 ./cmd/alps
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/alps-linux-amd64 ./cmd/alps

test:
	go test ./...
