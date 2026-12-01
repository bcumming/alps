# alps (Go)

The tool described in `../DESIGN.md`, with the command line interface described
in `../interface.md`.

## build

```
# for this machine
go build -o bin/alps ./cmd/alps

# the agent for the clusters: aarch64 (daint, santis) and x86_64 (eiger)
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bin/alps-linux-arm64 ./cmd/alps
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/alps-linux-amd64 ./cmd/alps

go test ./...
```

`alps connect` copies the agent build to the cluster itself. It looks for
`alps-linux-<arch>` in the directory of the `alps` program.

## set up (once)

1. `ssh <cluster>` must work for each cluster you use.
2. Create a Tailscale auth key (reusable, ephemeral) and save it in
   `~/.config/alps/auth-key`, readable only by you. Jobs use it to join your
   tailnet.
3. Optional: describe the sessions you use often in
   `~/.config/alps/sessions.yaml`:

```yaml
sessions:
    - name: daint-debug
      cluster: daint
      partition: debug
      time: 30m
      account: csstaff
      uenv:
        name: prgenv-gnu/25.6:v2
        view: default
```

The first `connect` on a machine prints a Tailscale login URL. The identity is
then stored in `$XDG_STATE_HOME/alps` (`~/.local/state/alps` if that is not
set) and reused.

## use

```
# start a session; returns when the job runs and the session is ready
alps connect --config daint-debug
alps connect --cluster daint --time 30m --session test

# a shell, one command, a port forward: all arguments go to the system ssh
alps ssh test
alps ssh test hostname
alps ssh test -N -L 8000:localhost:8000

# tools that accept an ssh command
rsync -e "alps ssh" -a src/ test:src/

# running sessions and the time they have left
alps status

# cancel the job and remove the session
alps stop test
```

To let plain `ssh test`, `scp`, `sftp` and editors reach sessions by name, run
`alps setup-ssh` once. It adds one `Include` line to `~/.ssh/config`.

Every command lists its flags with `--help`.

## where things are kept

On your machine, in `$XDG_STATE_HOME/alps`:

- `tsnet/`: this machine's tailnet identity
- `sessions/<session>/`: the session's private key, the agent's host key
  (`known_hosts`) and the job details (`session.json`)
- `ssh_config`: an entry for each running session, for `alps setup-ssh`

On the cluster:

- `~/.local/share/alps/alps-<machine type>`: the agent build
- `~/.local/state/alps/sessions/<session>/`: the job's output, and `agent.json`
  until the agent reads and deletes it. `agent.json` holds the auth key.
  `alps stop` removes the directory.
