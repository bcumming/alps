[](){#ref-quickstart}
# Quick start

## Requirements

* macOS or Linux, with `ssh` and [Go](https://go.dev/dl/) 1.27.4 or later.
* `ssh <cluster>` must log you in to each cluster you use, for example `ssh daint`.
  See the [CSCS ssh documentation](https://docs.cscs.ch/access/ssh/).
* A [Tailscale](https://tailscale.com) account.
  Tailscale does not have to be installed, on your machine or on the cluster.

[](){#ref-quickstart-install}
## Install

There are no released binaries yet: build from source.

```console
$ git clone https://github.com/bcumming/alps.git
$ cd alps
$ make
```

This builds three files in `bin/`:

| File | What it is |
|---|---|
| `alps` | the program you run on your machine |
| `alps-linux-arm64` | the [agent][ref-design-agent] for Daint, Santis and Clariden |
| `alps-linux-amd64` | the agent for Eiger |

Put `alps` in your `PATH`, or run it as `./bin/alps`.
Keep the agent files in the same directory as `alps`: `alps connect` copies the right one to the cluster when it is needed.

[](){#ref-quickstart-setup}
## Set up

In the [Tailscale admin console](https://login.tailscale.com/admin/settings/keys), create an auth key that is **reusable** and **ephemeral**.
Save it in a file that only you can read:

```console
$ mkdir -p ~/.config/alps
$ install -m 600 /dev/null ~/.config/alps/auth-key
$ $EDITOR ~/.config/alps/auth-key      # paste the key
```

An auth key lasts at most 90 days: replace the content of the file when it expires.

## First session

```console
$ alps connect --cluster daint --time 30m --session test
connection test established

$ alps ssh test
[nid001234 ~]$ exit

$ alps stop test
session test stopped
```

The first `alps connect` prints a Tailscale login URL.
Open it in a browser and log in; the login is stored and reused.

See [Usage][ref-usage] for the rest.
