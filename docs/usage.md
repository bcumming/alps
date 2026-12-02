[](){#ref-usage}
# Usage

A *session* is a Slurm job on a compute node that you reach with ssh.
Each session has a name, which you give to the other commands.

| Command | What it does |
|---|---|
| [`alps connect`][ref-usage-connect] | start a session |
| [`alps ssh`][ref-usage-ssh] | run ssh in a session |
| [`alps exec`][ref-usage-exec] | run a command in a session |
| [`alps status`][ref-usage-manage] | list the running sessions |
| [`alps stop`][ref-usage-manage] | end a session |
| [`alps setup-ssh`][ref-usage-plain-ssh] | let plain `ssh`, `scp` and editors reach sessions |
| [`alps ssh-config`][ref-usage-plain-ssh] | print the ssh configuration entry for a session |

All of them run on your own machine, and list their flags with `--help`.

[](){#ref-usage-connect}
## Start a session

```console
$ alps connect --cluster daint --time 30m --session test
alps: checking the agent on daint
alps: joining the tailnet
alps: submitted job 1234567
alps: job 1234567 is PENDING
alps: job 1234567 is RUNNING
alps: connecting to test
connection test established
```

`alps connect` submits the job, waits until it runs and the session answers, and exits.
The session keeps running until the job's time limit.
++ctrl+c++ while it waits cancels the job, and so does closing the terminal.

| Option | Meaning | Default |
|---|---|---|
| `--cluster`, `-c` | `daint`, `eiger`, `clariden` or `santis` | required |
| `--via` | [how to reach the cluster][ref-usage-via]: `f7t` or `ssh` | `f7t` |
| `--time`, `-t` | time limit: `10m`, `3h`, `1h30m`, `2d` | `30m` |
| `--partition`, `-p` | Slurm partition | `normal` |
| `--account`, `-A` | Slurm account to charge | your primary project |
| `--session`, `-s` | name of the session | see below |
| `--uenv` | [uenv](https://docs.cscs.ch/software/uenv/) to start in the session | none |
| `--view` | uenv view; needs `--uenv` | none |
| `--edf` | run the session in the [container][ref-usage-container] that this EDF describes | none |
| `--image` | run the session in a [container][ref-usage-container] with this image | none |
| `--config` | take the options from a [named configuration][ref-usage-config] | none |
| `--wait`, `-w` | cancel the job if the session has not started after this long, such as `10m`; includes the download of an image | wait until it starts |
| `--auth-key-file`, `-k` | file with the auth key for the job | `~/.config/alps/auth-key` |
| `--client-auth-key-file` | join your machine to the tailnet with this auth key instead of a browser login | browser login |
| `--agent-binary` | agent build to copy to the cluster | found beside `alps` |

Without `--session`, the name is that of the configuration, or a generated one such as `daint-3f9a`.
A name is made of lower-case letters, digits and `-`, at most 50 characters.
It cannot be the name of a running session, or of the cluster.

[](){#ref-usage-via}
### FirecREST or ssh

`alps connect` submits the job in one of two ways:

| `--via` | Uses | Needs |
|---|---|---|
| `f7t` | [FirecREST](https://docs.cscs.ch/access/firecrest/), the HTTP API of CSCS | [API keys][ref-quickstart-setup] |
| `ssh` | the login node | `ssh <cluster>` works, with your own ssh configuration |

The session is the same in both cases.
FirecREST sometimes fails for a few minutes, mostly because of its own connection to the cluster.
`alps` [tries again][ref-design-firecrest], for up to 3 minutes; if it takes longer, use `--via=ssh`.

To change the default, set `via: ssh` in the [configuration file][ref-usage-config].
`alps stop` uses the way in which the session was started, unless you give it `--via`.

[](){#ref-usage-container}
### Containers

A session can run in a container of the CSCS [Container Engine](https://docs.cscs.ch/software/container-engine/).
There are three ways to describe it:

```console
$ alps connect --cluster daint --image ubuntu:24.04     # an image
$ alps connect --cluster daint --edf ./pytorch.toml     # an EDF on your machine
$ alps connect --cluster daint --edf cpe-gnu-26.03      # an EDF on the cluster
```

* **`--image`** takes an image in a registry, with a name as for docker, such as `nvcr.io/nvidia/pytorch:24.01-py3`.
  `$SCRATCH` and `$STORE` are mounted, if they are set on the cluster, and the session starts in `$SCRATCH`.
  The home directory is not mounted.
* **`--edf`** takes an [environment definition file](https://docs.cscs.ch/software/container-engine/edf/), for control over mounts, variables and the rest.
  A value with a `/`, or that ends in `.toml`, is a file on your machine, which `alps` copies to the cluster for the session.
  Anything else is the name of an EDF on the cluster, in `~/.edf` or provided by CSCS.

Shells, commands, file transfer and forwarded ports are all in the container.
`--uenv`, `--edf` and `--image` exclude each other.

The first session with an image downloads it, which can take minutes and counts towards the time limit.

!!! note "Limits"
    * Files that are not in a mounted directory are lost when the session ends.
    * An image has GPUs if it sets `NVIDIA_VISIBLE_DEVICES`, as those of NVIDIA do.
      For others, set it to `all` in the `[env]` table of an EDF.
    * `srun` does not work in the container.
      For parallel programs, use a session without a container, and `alps exec test -- srun --environment=<edf> ...`.
    * Images based on Alpine Linux need an EDF with a [workaround](https://docs.cscs.ch/software/container-engine/known-issue/#compatibility-with-alpine-linux).
    * With `entrypoint = true`, the entrypoint of the image has to run the command that it is given.
    * In a local EDF, `base_environment` has to be a name or an absolute path on the cluster, because only the one file is copied.

[](){#ref-usage-config}
### Named configurations

Describe the sessions you start often in `~/.config/alps/sessions.yaml`:

```yaml title="~/.config/alps/sessions.yaml"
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

```console
$ alps connect --config daint-debug
$ alps ssh daint-debug
```

Only `name` is required in an entry.
An option on the command line wins over the value in the file.
`--uenv`, `--edf` or `--image` replaces the uenv or container in the file.
The path of an EDF is relative to the directory of `sessions.yaml`.
The file can also set these at the top level:

* `auth-key-file`: the file with the Tailscale auth key for jobs;
* `via`: `f7t` or `ssh`, for sessions that do not set it; an entry can have its own `via:`;
* `api-keys`: the name of the CSCS API key file, if it is not `default`.

A misspelled key is an error.

[](){#ref-usage-ssh}
## Use a session

`alps ssh <session>` runs the system `ssh` in the session.
Everything after the session name is passed on to `ssh`:

```console
$ alps ssh test                               # interactive shell
$ alps ssh test hostname                      # one command
$ alps ssh test -N -L 8000:localhost:8000     # forward a port, no shell
$ rsync -e "alps ssh" -a src/ test:src/       # tools that accept an ssh command
```

Shells and commands run inside the job's allocation, with the job's environment: the `SLURM_*` variables, and the uenv if you gave one.

Forwarding a port of the compute node to your machine (`-L`) works.
Remote forwarding (`-R`), ssh agent forwarding and X11 forwarding are not supported.

You can have as many connections open as you like, to one or more sessions.
They share a [background process][ref-design-shared], `alps tailnet`, which starts when it is needed and exits after 10 minutes without connections.

[](){#ref-usage-exec}
### Run a command

`alps exec <session> -- <command>` runs a command with exactly the arguments you give:

```console
$ alps exec test -- hostname
$ alps exec test -- bash                         # interactive shell
$ alps exec test -- python3 -c 'print("a  b")'   # no extra quotes needed
$ alps exec test -- bash -c 'ls *.txt | wc -l'   # pipes and wildcards need a shell
$ alps exec test -- cat a.bin > a.bin            # output to a local file
$ tar c src | alps exec test -- tar x            # input from a local command
```

The `--` is required.
With `alps ssh test <command>`, a shell on the node interprets the arguments once more.

The command gets a terminal if both standard input and output are terminals.

| Option | Meaning |
|---|---|
| `--tty` | use a terminal, even if the output is redirected; standard input has to be a terminal |
| `--no-tty` | do not use a terminal: keeps standard error separate from the output |
| `--no-stdin` | do not read standard input, for example in a `while read` loop; implies `--no-tty` |

The exit status is that of the command, 128 plus the signal number if a signal ended it, or 255 if `alps` or the connection failed.
If the connection is lost, the command is stopped.

To run in parallel, use `srun`.
`srun --pty` needs the terminal of `alps exec`, so it does not work with `--no-tty`:

```console
$ alps exec test -- srun -n 4 ./app
$ alps exec test -- srun --pty bash
```

[](){#ref-usage-plain-ssh}
### Plain ssh, scp and editors

Tools that only take a host name, such as `scp`, `sftp` and VS Code, need an entry in your ssh configuration.
Run this once:

```console
$ alps setup-ssh
```

It adds one `Include` line at the top of `~/.ssh/config`, pointing at a file that `alps` keeps up to date.
After that every running session is an ssh host:

```console
$ ssh test
$ scp results.tar test:
```

To manage your ssh configuration yourself, `alps ssh-config <session>` prints the entry for one session.

[](){#ref-usage-manage}
## List and stop sessions

```console
$ alps status
session  time-remaining  cluster
--------------------------------
test     21min           daint

$ alps stop test
session test stopped
```

`alps stop` cancels the job and removes the session's files from the cluster and from your machine.
This also works for a session that is `not started`, because its job is still in the queue.
A session that reaches its time limit leaves the list by itself.

`alps status --json` is for scripts:

```console
$ alps status --json
{
  "sessions": [
    {
      "name": "test",
      "state": "running",
      "cluster": "daint",
      "job_id": "5514809",
      "via": "f7t",
      "ends": "2026-12-02T18:37:11Z",
      "remaining_seconds": 874
    }
  ]
}
$ alps status --json | jq -r '.sessions[] | select(.state == "running") | .name'
test
```

`state` is `starting` until the session can be used, and then `running`.
While it is `starting`, `ends` and `remaining_seconds` are `null`, and so is `job_id` until the job is submitted.
Later versions can add fields.
Like the table, this is what your machine knows: a job that ended early is `running` until its time limit.

If the job ended early and the cluster cannot be reached, `alps stop --local <session>` removes only the record on your machine.

[](){#ref-usage-files}
## Files

On your machine:

| Path | Content |
|---|---|
| `~/.config/alps/sessions.yaml` | named configurations |
| `~/.config/alps/auth-key` | Tailscale auth key for jobs |
| `~/.config/cscs/api-keys/default.env` | CSCS API keys |
| `~/.local/state/alps/tsnet/` | this machine's tailnet login |
| `~/.local/state/alps/tailnet.log` | log of the background process; `tailnet.sock` and `tailnet.lock` belong to it too |
| `~/.local/state/alps/sessions/<session>/` | the session's private key, the agent's host key and the job details |
| `~/.local/state/alps/ssh_config` | ssh entries for the running sessions |

`CSCS_CLIENT_ID` and `CSCS_CLIENT_SECRET` in the environment replace the API key file.
`$XDG_CONFIG_HOME` and `$XDG_STATE_HOME` replace `~/.config` and `~/.local/state` when they are set.

On the cluster:

| Path | Content |
|---|---|
| `~/.local/share/alps/alps-<machine type>` | the agent build |
| `~/.local/state/alps/sessions/<session>/` | the job's output, in `job-<id>.out`, and the EDFs of a container |

If a session fails to start, `alps connect` prints the end of the job's output and removes the files.
`alps stop` removes them too; a session that ends at its time limit leaves them behind.
