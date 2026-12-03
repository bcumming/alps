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
other there. The job is submitted through
[FirecREST](https://docs.cscs.ch/access/firecrest/), the HTTP API of CSCS, or with
ssh. A session survives a closed laptop or a
change of network, and lasts until the job's time limit.

Status: tested on Daint, and with short sessions on Eiger and Clariden.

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

1. **Access to the cluster.** Either `ssh <cluster>` works, and you use
   `--via=ssh` (or set `via: ssh` in the configuration file), or you create API
   keys for FirecREST, the default way. For the keys, create an application in the
   [CSCS Developer Portal](https://developer.cscs.ch), subscribe it to FirecREST
   version 2 of the platforms you use (HPC: daint, eiger; ML: clariden; C&W:
   santis), and generate its keys. Save them in a file only you can read:

   ```
   mkdir -p ~/.config/cscs/api-keys
   chmod 700 ~/.config/cscs/api-keys
   install -m 600 /dev/null ~/.config/cscs/api-keys/default.env
   $EDITOR ~/.config/cscs/api-keys/default.env
   ```

   ```
   CSCS_CLIENT_ID=<Consumer Key>
   CSCS_CLIENT_SECRET=<Consumer Secret>
   ```
2. **Auth key for jobs.** The agent joins your tailnet from inside the job, where
   nobody can log in through a browser, so it uses an auth key. In the
   [Tailscale admin console](https://login.tailscale.com/admin/settings/keys),
   create one that is *reusable* and *ephemeral*. Save it in a file only you can
   read:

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
Ctrl-C while it waits cancels the job, and so does closing the terminal.

| Option | Meaning | Default |
|---|---|---|
| `--cluster`, `-c` | `daint`, `eiger`, `clariden` or `santis` | required |
| `--via` | how to submit the job: `f7t` (FirecREST) or `ssh` | `f7t` |
| `--time`, `-t` | time limit: `10m`, `3h`, `1h30m`, `2d` | `30m` |
| `--partition`, `-p` | Slurm partition | `normal` |
| `--account`, `-A` | Slurm account to charge | your primary project |
| `--session`, `-s` | name of the session | see below |
| `--uenv` | uenv to start in the session | none |
| `--view` | uenv view; needs `--uenv` | none |
| `--edf` | run in a container: an EDF on your machine (`./pytorch.toml`), or the name of one on the cluster | none |
| `--image` | run in a container with this image, such as `ubuntu:24.04`, with `$SCRATCH` and `$STORE` mounted | none |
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
    - name: pytorch
      cluster: daint
      container:
        edf: ./pytorch.toml      # or image: ubuntu:24.04
```

```
alps connect --config daint-debug
alps ssh daint-debug
```

An option on the command line wins over the value in the file. `alps config`
prints where this file, the keys and everything else are. All keys are described
in the [documentation](https://bcumming.github.io/alps/configuration/).

### Use a session

`alps ssh <session>` runs the system `ssh` in the session. Everything after
the session name is passed on to `ssh`:

```
alps ssh test                               # interactive shell
alps ssh test hostname                      # one command
alps ssh test -N -L 8000:localhost:8000     # forward a port, no shell
rsync -e "alps ssh" -a src/ test:src/       # tools that accept an ssh command
```

`alps exec <session> -- <command>` runs a command with exactly the arguments
given, without a shell on the node. It uses a terminal if its input and output
are terminals:

```
alps exec test -- hostname
alps exec test -- bash                      # interactive shell
alps exec test -- bash -c 'ls *.txt | wc'   # pipes and wildcards need a shell
alps exec test -- cat a.bin > a.bin         # output to a local file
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

`alps status --json` prints the same for scripts.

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
| `~/.config/cscs/api-keys/default.env` | CSCS API keys |
| `~/.local/state/alps/tsnet/` | this machine's tailnet login |
| `~/.local/state/alps/tailnet.log` | log of the background process |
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
you, is sent through FirecREST or ssh and is never part of the job script.

## Troubleshooting

- **`connect` reports that the job ended before its agent joined the
  tailnet.** The message includes the end of the job's output. An expired auth
  key is a likely cause.
- **`connect` reports an error of FirecREST.** It tries again for up to 3 minutes.
  If it takes longer, use `--via=ssh`.
- **`connect` reports that the application is not subscribed.** Each platform
  has its own FirecREST: subscribe your application to the one for the cluster
  in the [Developer Portal](https://developer.cscs.ch).
- **`alps ssh` waits, then reports that no node came online.** The job has
  probably ended. Remove the session with `alps stop <session>`.
- **More detail.** All connections go through a background process, `alps
  tailnet`, which exits when it is not used. Its log is in
  `~/.local/state/alps/tailnet.log`. For the tailnet library's log, run `alps
  tailnet --stop`, and then `alps tailnet --verbose` in a terminal of its own.

## License

BSD 3-Clause: see [LICENSE](LICENSE).
