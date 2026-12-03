[](){#ref-quickstart}
# Quick start

## Requirements

* macOS on Apple silicon, or Linux, with `ssh`.
* A CSCS account with access to Daint, Eiger, Clariden or Santis.
* A [Tailscale](https://tailscale.com) account.
  Tailscale does not have to be installed, on your machine or on the cluster.

[](){#ref-quickstart-install}
## Install

`alps` is one file.
Download it to a directory in your `PATH`, such as `~/.local/bin`:

=== "macOS (Apple silicon)"

    ```console
    $ mkdir -p ~/.local/bin
    $ curl -fL https://github.com/bcumming/alps/releases/latest/download/alps-macos-arm64.tar.gz | tar -xz -C ~/.local/bin alps
    ```

    macOS blocks the program if you download it with a browser instead, because it is not signed by a registered developer.

=== "Linux (x86-64)"

    ```console
    $ mkdir -p ~/.local/bin
    $ curl -fL https://github.com/bcumming/alps/releases/latest/download/alps-linux-x86_64.tar.gz | tar -xz -C ~/.local/bin alps
    ```

=== "Linux (arm64)"

    ```console
    $ mkdir -p ~/.local/bin
    $ curl -fL https://github.com/bcumming/alps/releases/latest/download/alps-linux-arm64.tar.gz | tar -xz -C ~/.local/bin alps
    ```

=== "From source"

    This needs [Go](https://go.dev/dl/) 1.27.4 or later.

    ```console
    $ git clone https://github.com/bcumming/alps.git
    $ cd alps
    $ make
    $ cp bin/alps ~/.local/bin
    ```

`alps --version` prints the version.

The file contains the [agents][ref-design-agent] for the clusters, and `alps connect` copies the right one to the cluster when it is needed.
The [releases](https://github.com/bcumming/alps/releases) also have checksums.

[](){#ref-quickstart-setup}
## Set up

### Access to the cluster

`alps` can submit jobs in two ways: you need one of them.

* `f7t`, the default: FirecREST, with API keys that you create once, as described below.
* `ssh`: `ssh <cluster>` must work, for example `ssh daint`.
  See the [CSCS ssh documentation](https://docs.cscs.ch/access/ssh/).
  Use it with `alps connect --via=ssh`, or [make it the default][ref-usage-via].

### CSCS API keys

Skip this if you use ssh.

`alps` submits jobs through [FirecREST](https://docs.cscs.ch/access/firecrest/), with the keys of an application of the [CSCS Developer Portal](https://developer.cscs.ch).
Follow the [portal's documentation](https://docs.cscs.ch/services/devportal/) to create an application, subscribe it to FirecREST version 2 and generate its keys.
Give the application 20 requests per minute or more if you can: with fewer, `alps` sometimes has to wait for the next minute.
Each platform has its own FirecREST: subscribe to the ones for the clusters you use.

| Platform | Clusters |
|---|---|
| HPC | Daint, Eiger |
| ML | Clariden |
| Climate and Weather | Santis |

Save the keys in a file that only you can read:

```console
$ mkdir -p ~/.config/cscs/api-keys
$ chmod 700 ~/.config/cscs/api-keys
$ install -m 600 /dev/null ~/.config/cscs/api-keys/default.env
$ $EDITOR ~/.config/cscs/api-keys/default.env
```

```bash title="~/.config/cscs/api-keys/default.env"
CSCS_CLIENT_ID=<Consumer Key>
CSCS_CLIENT_SECRET=<Consumer Secret>
```

### Tailscale auth key

The agent joins your tailnet from inside the job, where nobody can log in through a browser, so it uses an auth key.
Your own machine uses a browser login instead.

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
