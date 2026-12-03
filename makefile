.PHONY: all alps server test

# leave out the symbol table and debug info: makes the programs a third smaller
ldflags := -s -w

# -trimpath: the same source gives the same program in every directory
build := CGO_ENABLED=0 go build -trimpath -ldflags="$(ldflags)"

all: alps

# the client for this machine, with the agents in it
alps: server
	$(build) -tags agents -o bin/alps ./cmd/alps

# the server: the agents for arm64 and amd64, which the client contains.
# -buildvcs=false leaves out the commit: an agent that is the same after a commit
# does not have to be copied to the clusters again.
agents := cmd/alps/agents
server:
	GOOS=linux GOARCH=arm64 $(build) -buildvcs=false -o $(agents)/alps-linux-arm64 ./cmd/alps
	GOOS=linux GOARCH=amd64 $(build) -buildvcs=false -o $(agents)/alps-linux-amd64 ./cmd/alps
	gzip -9 -n < $(agents)/alps-linux-arm64 > $(agents)/alps-linux-arm64.gz
	gzip -9 -n < $(agents)/alps-linux-amd64 > $(agents)/alps-linux-amd64.gz

test:
	go test ./...
