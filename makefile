.PHONY: all alps server test

# leave out the symbol table and debug info: makes the programs a third smaller
ldflags := -s -w

all: alps server

# the client
alps:
	go build -ldflags="$(ldflags)" -o bin/alps ./cmd/alps

# the server: build both arm64 and amd64 targets
server:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="$(ldflags)" -o bin/alps-linux-arm64 ./cmd/alps
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="$(ldflags)" -o bin/alps-linux-amd64 ./cmd/alps

test:
	go test ./...
