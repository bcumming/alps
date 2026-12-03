[](){#ref-design-build}
# Build and release

## One file

`alps` is installed as one file, which contains the agents for both architectures of the compute nodes.
So the client always has the agent that belongs to it, and there are no other files to find.

`make` builds it in two steps:

1. The agents, `alps-linux-arm64` and `alps-linux-amd64`, compressed, in `cmd/alps/agents/`.
2. The client, with the build tag `agents`, which embeds these files.

The agents are built without the tag, so they contain no agents themselves.
A client from a plain `go build` has none either, and then `alps connect` needs `--agent-binary`.

The agents do not contain the commit they were built from.
After a commit that does not change them, they are the same, and do not have to be copied to the clusters again.

[](){#ref-design-optimizations}
## Size

The makefile builds with `-ldflags="-s -w"`, which leaves out the symbol table and debug info.
This makes each program about a third smaller: without agents in it, the macOS client goes from 32.6 MB to 21.6 MB.
The agent is also quicker to copy to a cluster, and needs fewer [parts][ref-design-agent-install].
Most of what remains is the Tailscale node built into the program.

Stack traces from a panic are not affected, but a debugger such as `delve` needs the debug info.
To build with it, run `make ldflags=`.

The client with both agents is 40 to 42 MB, and 27 MB to download.

## Version

The file `VERSION` has the version, and is the only place where it is written.
It is embedded in the program, and `alps --version` prints it.
Between releases it ends in `-dev`.

[](){#ref-design-release}
## Releases

`make release` builds an archive for each target, and their checksums, in `dist/`:

| File | For |
|---|---|
| `alps-macos-arm64.tar.gz` | macOS on Apple silicon |
| `alps-linux-x86_64.tar.gz` | Linux on x86-64 |
| `alps-linux-arm64.tar.gz` | Linux on arm64 |
| `SHA256SUMS` | |

An archive contains `alps`, its licence, and the licences of the libraries in it, which the script `licenses` collects.
The programs are linked statically, so they work on every Linux distribution.

To make a release:

1. Set `VERSION` to the version, such as `0.1.0`, and commit it.
2. Tag the commit with `v` and the version, and push the tag: `git tag v0.1.0 && git push origin v0.1.0`.
    The workflow `release.yaml` checks that the tag matches `VERSION`, runs the tests, and publishes the files on GitHub.
3. Set `VERSION` to the next version with `-dev`, such as `0.2.0-dev`, and commit it.
