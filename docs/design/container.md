[](){#ref-design-container}
# Containers

With [`--edf` or `--image`][ref-usage-container] the agent itself runs in the container.
So everything that goes through it is in the container too: shells, commands, file transfer and forwarded ports.

## How the agent gets into the container

The job starts the agent with the `--environment` option that the [Container Engine](https://docs.cscs.ch/software/container-engine/) (CE) adds to `srun`:

```sh
session=$(cat "$dir/agent.json")
rm -f "$dir/agent.json"
exec srun --nodes=1 --ntasks=1 --overlap --cpu-bind=none --environment="$dir/alps.toml" \
    "$bin" agent --container --session - <<END_OF_SESSION
$session
END_OF_SESSION
```

* **Not `#SBATCH --environment`.**
  It would put the job script in the container, which CSCS [discourages](https://docs.cscs.ch/software/container-engine/known-issue/).
* **All resources.**
  The agent's step has all CPUs of the job, without binding, and `--overlap` lets other steps use them too.
* **The session file** is read into memory, deleted, and passed on standard input.
  Otherwise the auth key would stay on disk while the image downloads, or be visible in the container.
  Deleting the file while `srun` has it open is not enough: on NFS, where the home directories are, it stays under another name.
* **The end.**
  At the time limit and after `scancel`, the agent gets `SIGTERM` directly, and has 30 seconds to leave the tailnet.

## The EDF

The job writes an environment definition file (EDF) of its own, `alps.toml`, in the session's directory.
For an EDF, it adds the agent to yours and changes nothing else:

```toml
base_environment = "cpe-gnu-26.03"    # or the path of user.toml, the copy of your file
mounts = ["<agent>:<agent>:ro"]
```

For an image it is complete:

```toml
image = "ubuntu:24.04"
workdir = "<$SCRATCH>"
mounts = ["<agent>:<agent>:ro", "<$SCRATCH>:<$SCRATCH>", "<$STORE>:<$STORE>"]
```

The job writes the file because FirecREST cannot tell the client where `$SCRATCH` and `$STORE` are.

The client checks a local EDF before it submits the job, because a mistake would otherwise show only after the wait in the queue.
It checks the syntax, that there is an `image` or a `base_environment`, and that no `base_environment` is a relative path.

## The agent in a container

`--container` changes the [shell][ref-design-agent] that the agent starts:

* If `$SHELL` does not exist in the image, or is `/bin/sh`, which is CE's default, it uses `/bin/bash` if there is one.
* Interactive shells are not login shells.
  `/etc/profile` of many images sets `PATH` again, which would undo what the image or the EDF set.
