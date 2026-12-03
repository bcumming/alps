.PHONY: all alps server release test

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

# the files of a release, in dist/: an archive for each target, and checksums
archives := dist/alps-macos-arm64.tar.gz dist/alps-linux-arm64.tar.gz dist/alps-linux-x86_64.tar.gz
release: $(archives)
	cd dist && shasum -a 256 $(notdir $(archives)) > SHA256SUMS

dist/alps-macos-arm64.tar.gz:  platform := GOOS=darwin GOARCH=arm64
dist/alps-linux-arm64.tar.gz:  platform := GOOS=linux GOARCH=arm64
dist/alps-linux-x86_64.tar.gz: platform := GOOS=linux GOARCH=amd64

.PHONY: $(archives)
$(archives): dist/alps-%.tar.gz: server
	mkdir -p dist/$*
	$(platform) $(build) -tags agents -o dist/$*/alps ./cmd/alps
	cp LICENSE dist/$*/LICENSE
	./licenses > dist/$*/THIRD-PARTY-LICENSES
	tar -czf $@ -C dist/$* alps LICENSE THIRD-PARTY-LICENSES

test:
	go test ./...
