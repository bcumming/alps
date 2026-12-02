[](){#ref-config}
# Configuration

`alps` works without a configuration file.
It needs a Tailscale auth key, and CSCS API keys unless you use ssh: see [Set up][ref-quickstart-setup].

| File | Content | Needed |
|---|---|---|
| [`~/.config/alps/sessions.yaml`][ref-config-sessions] | settings, and named configurations for sessions | no |
| [`~/.config/alps/auth-key`][ref-config-auth-key] | Tailscale auth key for jobs | yes |
| [`~/.config/cscs/api-keys/default.env`][ref-config-api-keys] | CSCS API keys | with `--via=f7t` |

[](){#ref-config-locations}
## Where the files are

`alps config` prints the places of these files and of everything else that `alps` keeps on your machine, and says what is missing or wrong:

```console
$ alps config
configuration:
  configuration file                /home/alice/.config/alps/sessions.yaml  (does not exist: optional)
  Tailscale auth key                /home/alice/.config/alps/auth-key
  CSCS API keys                     /home/alice/.config/cscs/api-keys/default.env
  your ssh configuration            /home/alice/.ssh/config  (does not include the sessions: see 'alps setup-ssh')

state:
  tailnet login of this machine     /home/alice/.local/state/alps/tsnet
  ...
```

It does not print the content of any file.
[Files][ref-usage-files] describes the others.

`alps config --json` is for scripts:

```console
$ alps config --json
{
  "files": {
    "auth_key": {
      "path": "/home/alice/.config/alps/auth-key",
      "exists": true,
      "note": null
    },
    ...
  }
}
$ alps config --json | jq -r .files.auth_key.path
/home/alice/.config/alps/auth-key
```

The names under `files` are `config`, `auth_key`, `api_keys`, `user_ssh_config`, `tailnet_login`, `sessions`, `ssh_config`, `tailnet_log`, `tailnet_socket`, `tailnet_lock`, `agent_arm64` and `agent_amd64`.
`path` is `null` if there is no file, such as for API keys from the environment, or if a mistake in the configuration file makes it impossible to know.
`note` is text for people: what is missing or wrong.
Later versions can add names and fields.

[](){#ref-config-sessions}
## sessions.yaml

```yaml title="~/.config/alps/sessions.yaml"
# settings for all sessions
via: ssh
auth-key-file: ~/keys/tailscale

# named configurations, for alps connect --config <name>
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
      cluster: clariden
      via: f7t
      time: 4h
      container:
          edf: ./pytorch.toml

    - name: ubuntu
      cluster: daint
      container:
          image: ubuntu:24.04
```

The file is [YAML](https://yaml.org).
A key that `alps` does not know is an error, so that a misspelled one is not ignored.

### Settings

They are at the top level, and all are optional.

| Key | Value | Default |
|---|---|---|
| `via` | how to [reach the cluster][ref-usage-via], for sessions that do not say: `f7t` or `ssh` | `f7t` |
| `auth-key-file` | path of the [Tailscale auth key][ref-config-auth-key] | `auth-key`, beside this file |
| `api-keys` | name of the [CSCS API key file][ref-config-api-keys], without directory and `.env` | `default` |
| `sessions` | list of named configurations | empty |

### Named configurations

Each entry of `sessions` is the options of one session.
Only `name` is required, and every other key is the same as the [option of `alps connect`][ref-usage-connect] in the table.

| Key | Value | Option | Default |
|---|---|---|---|
| `name` | name of the entry, used once; also the name of the session | `--session` | |
| `cluster` | `daint`, `eiger`, `clariden` or `santis` | `--cluster` | has to be given on the command line |
| `via` | `f7t` or `ssh` | `--via` | the setting `via` |
| `time` | time limit: a number with `m`, `h` or `d`, such as `10m`, `3h`, `1h30m` or `2d` | `--time` | `30m` |
| `partition` | Slurm partition | `--partition` | `normal` |
| `account` | Slurm account to charge | `--account` | your primary project |
| `uenv` | a uenv, as the next two keys | | none |
| `uenv.name` | name of the uenv | `--uenv` | |
| `uenv.view` | view of the uenv | `--view` | none |
| `container` | a [container][ref-usage-container], as one of the next two keys | | none |
| `container.edf` | path of an EDF on your machine, with a `/` or ending in `.toml`, or the name of one on the cluster | `--edf` | |
| `container.image` | image in a registry | `--image` | |

An entry can have a `uenv` or a `container`, and not both.

### Rules

* **Order.**
  An option on the command line wins over the named configuration, which wins over the setting, which wins over the default.
* **Software.**
  `--uenv`, `--edf` or `--image` on the command line replaces the whole `uenv` or `container` of the entry.
* **Paths** can start with `~/`.
  A relative one is relative to the directory of `sessions.yaml`.
  On the command line it is relative to the current directory.
* **Names** are made of lower-case letters, digits and `-`, at most 50 characters, and differ from the name of the cluster.
  To start two sessions with one configuration, give the second another name with `--session`.

[](){#ref-config-auth-key}
## Tailscale auth key

The file contains the [auth key][ref-quickstart-setup], and nothing else:

```text title="~/.config/alps/auth-key"
tskey-auth-...
```

`--auth-key-file` and the setting `auth-key-file` choose another file, in this order.
`alps` refuses the file if other users have access to it: make it private with `chmod 600`.

[](){#ref-config-api-keys}
## CSCS API keys

The file has the two keys of an application of the [Developer Portal](https://developer.cscs.ch), as variables:

```bash title="~/.config/cscs/api-keys/default.env"
CSCS_CLIENT_ID=<Consumer Key>
CSCS_CLIENT_SECRET=<Consumer Secret>
```

* Quotes around a value, `export` in front, other variables, and comments on lines of their own are allowed.
* Other users must not have access to the file.
* For more than one application, add files such as `work.env` to the directory, and choose one with the setting `api-keys: work`.

If both variables are set in the environment, they are used instead of a file.

[](){#ref-config-environment}
## Environment variables

| Variable | Effect |
|---|---|
| `$XDG_CONFIG_HOME` | used instead of `~/.config`, for all files on this page |
| `$XDG_STATE_HOME` | used instead of `~/.local/state` |
| `$CSCS_CLIENT_ID` | with the next one: the CSCS API keys |
| `$CSCS_CLIENT_SECRET` | |

The first two have to be absolute paths; others are ignored.
