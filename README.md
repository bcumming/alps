# alps

`alps` starts an interactive session on a compute node of a CSCS Alps cluster,
and lets you reach it with ssh from your own machine:

```
$ alps connect --cluster daint --time 30m --session test
connection test established

$ alps ssh test
[nid001234 ~]$
```

`alps connect` submits a Slurm job that runs a small ssh server (the *agent*)
on the compute node. The agent and your machine both join your private
[Tailscale](https://tailscale.com) network (a *tailnet*) and talk to each
other there. The login node is used only to submit the job, so a session
survives a closed laptop or a change of network, and lasts until the job's
time limit.

Status: the commands below are implemented and pass the local tests. They have
not yet been run end to end against a cluster.

## Build

You need Go 1.27.4 or later.

```
# the program for your machine
go build -o bin/alps ./cmd/alps

# the agent for the clusters
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bin/alps-linux-arm64 ./cmd/alps   # daint, santis, clariden
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/alps-linux-amd64 ./cmd/alps   # eiger

# tests
go test ./...
```

Keep the `alps-linux-<arch>` files in the same directory as `alps`.
`alps connect` finds the right one there and copies it to the cluster when the
cluster has none, or has a different build. You only need the builds for the
clusters you use.

Put `alps` in your `PATH`, or run it as `./bin/alps`.

## Set up (once)

You need the `ssh` program on your machine, and a Tailscale account. Tailscale
itself does not have to be installed, on your machine or on the cluster.

1. **Cluster access.** `ssh <cluster>` must work for each cluster you use, for
   example `ssh daint`. `alps` runs that command to submit jobs, so your own
   ssh configuration (jump host, signed key) applies.
2. **Auth key for jobs.** In the Tailscale admin console, create an auth key
   that is *reusable* and *ephemeral*. Save it in a file only you can read:

   ```
   mkdir -p ~/.config/alps
   install -m 600 /dev/null ~/.config/alps/auth-key
   $EDITOR ~/.config/alps/auth-key      # paste the key
   ```

   An auth key lasts at most 90 days; replace the file's content when it
   expires.
3. **Log in.** The first `alps connect` prints a Tailscale login URL. Open it
   in a browser and log in. The login is stored and reused.

## Use

### Start a session

```
alps connect --cluster daint --time 30m --session test
```

This submits the job, waits until it runs and the session answers, and exits.
Ctrl-C while it waits cancels the job.

| Option | Meaning | Default |
|---|---|---|
| `--cluster`, `-c` | cluster to start the session on | required |
| `--time`, `-t` | time limit: `10m`, `3h`, `1h30m`, `2d` | `30m` |
| `--partition`, `-p` | Slurm partition | `normal` |
| `--account`, `-A` | Slurm account to charge | your default account |
| `--session`, `-s` | name of the session | see below |
| `--uenv` | uenv to start in the session | none |
| `--view` | uenv view; needs `--uenv` | none |
| `--config` | take the options from a named entry of the configuration file | none |
| `--auth-key-file`, `-k` | file with the auth key for the job | `~/.config/alps/auth-key` |
| `--wait`, `-w` | give up and cancel the job if it has not started after this long | wait until it starts |

The session name is what you give to `alps ssh`. Without `--session` it is the
name of the configuration entry, or a generated name such as `daint-3f9a`. A
name must be lower-case letters, digits and `-`, and cannot be in use by a
running session.

### Named configurations

Describe the sessions you start often in `~/.config/alps/sessions.yaml`:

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

```
alps connect --config daint-debug
alps ssh daint-debug
```

An option on the command line wins over the value in the file. The file can
also set `auth-key-file:` at the top level.

### Use a session

`alps ssh <session>` runs the system `ssh` in the session. Everything after
the session name is passed on to `ssh`:

```
alps ssh test                               # interactive shell
alps ssh test hostname                      # one command
alps ssh test -N -L 8000:localhost:8000     # forward a port, no shell
rsync -e "alps ssh" -a src/ test:src/       # tools that accept an ssh command
```

Shells and commands run inside the job's allocation, with the job's
environment (`SLURM_*` variables, and the uenv if you gave one).

### Plain ssh, scp and editors (optional)

Tools that only take a host name, such as `scp`, `sftp` and VS Code, need an
entry in your ssh configuration. Run this once:

```
alps setup-ssh
```

It adds one `Include` line at the top of `~/.ssh/config`, pointing at a file
that `alps` keeps up to date. After that every running session is an ssh host:

```
ssh test
scp results.tar test:
```

`alps ssh-config <session>` prints the entry for one session, if you prefer to
manage your ssh configuration yourself.

### List and stop sessions

```
$ alps status
session  time-remaining  cluster
--------------------------------
test     21min           daint

$ alps stop test
session test stopped
```

`alps stop` cancels the job and removes the session's files from the cluster
and from your machine. A session that reaches its time limit is removed from
the list by itself. If a job ended early and the cluster cannot be reached,
`alps stop --local <session>` removes only the record on your machine.

Every command lists its flags with `--help`.

## Where things are kept

On your machine:

| Path | Content |
|---|---|
| `~/.config/alps/sessions.yaml` | named configurations |
| `~/.config/alps/auth-key` | Tailscale auth key for jobs |
| `~/.local/state/alps/tsnet/` | this machine's tailnet login |
| `~/.local/state/alps/sessions/<session>/` | the session's private key, the agent's host key and the job details |
| `~/.local/state/alps/ssh_config` | ssh entries for the running sessions, used by `alps setup-ssh` |

`$XDG_CONFIG_HOME` and `$XDG_STATE_HOME` replace `~/.config` and
`~/.local/state` when they are set.

On the cluster:

| Path | Content |
|---|---|
| `~/.local/share/alps/alps-<machine type>` | the agent build |
| `~/.local/state/alps/sessions/<session>/` | the job's output, and `agent.json` until the agent reads and deletes it |

`agent.json` holds the auth key and the session's keys. It is readable only by
you, is sent over the ssh connection and never appears on a command line.

## Troubleshooting

- **`connect` reports that the job ended before its agent joined the
  tailnet.** Read the job's output on the cluster:
  `~/.local/state/alps/sessions/<session>/job-<id>.out`. An expired auth key
  is a likely cause.
- **`alps ssh` waits, then reports that no node came online.** The job has
  probably ended. Check with `squeue` on the cluster, then remove the session
  with `alps stop --local <session>`.
- **More detail.** `alps connect --verbose` and `alps proxy --verbose
  <session>` print the tailnet library's log.
