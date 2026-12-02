[](){#ref-design-lifecycle}
# Life of a session

## What `alps connect` does

This describes `--via=f7t`. The steps are the same with `--via=ssh`: see [below][ref-design-via] for the differences.

```mermaid
sequenceDiagram
    participant C as alps connect
    participant F as FirecREST
    participant A as agent (in the job)
    participant T as tailnet
    C->>F: checksum of the installed agent
    C->>T: join
    C->>C: make the session's keys, record the session
    C->>F: upload the agent if it differs, and agent.json
    C->>F: submit the job
    F-->>A: job starts
    A->>T: join as alps-<session>-<random>
    C->>T: wait for a node with that name
    C->>A: ssh login with the session's keys
    C->>C: record the end time
```

1. **Options.**
    Command line, then the named configuration, then defaults.
    A session with the same name that is still running is an error.
2. **Check the agent.**
    The client asks FirecREST for the SHA-256 of `~/.local/share/alps/alps-<machine type>`, and compares it with the local build.
    The home directory is shared between clusters of different architectures, hence the machine type in the file name.
    This is the first request, so a problem with the API keys shows here.
3. **Join the tailnet.**
    The [background process][ref-design-shared] does this, unless it has joined already.
    This comes before the job is submitted because a first run needs a browser login, which should not happen while a job waits.
4. **Make the keys and the record.**
    Two new ed25519 key pairs: one for the client to log in with, one as the agent's host key.
    The client writes the [session's directory][ref-design-state], without a job id and an end time so far.
    This fails if there is a session with the name.
5. **Submit.**
    The client creates the session's directory on the cluster with mode 700, uploads the agent if it differs, uploads `agent.json`, and submits this script:

    ```sh
    #!/bin/sh
    #SBATCH --uenv=<uenv>
    #SBATCH --view=<view>
    bin=<home>/.local/share/alps/alps-<machine type>
    dir=<home>/.local/state/alps/sessions/<session>
    # if the agent was uploaded: join the parts, check the SHA-256, move it to $bin
    chmod 600 "$dir/agent.json"
    exec "$bin" agent --session "$dir/agent.json"
    ```

    `exec` makes the agent the job's process, so it gets the signal when the job ends.
    `--uenv` and `--view` are options of the uenv Slurm plugin: the environment is set for the whole job.
    The other options of the job are fields of the request.
    In a [container][ref-design-container] the last two lines are different.

6. **Wait.**
    Every second the client looks for the agent on the tailnet.
    It also asks FirecREST for the job's state, every 15 seconds at first and every 2 minutes when the job stays in the queue, and gives up if the job has ended, with the last lines of its output.
7. **Check.**
    When the node appears, the client logs in to the agent with the session's keys and disconnects.
    The node appears shortly before the ssh server listens, so this is retried for up to a minute.
8. **Finish.**
    The client records the session's end time and rewrites its `ssh_config`.

A job can be in the queue for hours, so the client does not give up its place for a failure that passes: a failed question about the job is ignored, and the tailnet may fail for 10 minutes.

If anything else fails after the job is submitted, the job is cancelled, and its directory on the cluster and the record are removed.
The same happens if you press ++ctrl+c++ or close the terminal.

The session is recorded before the job is submitted.
So `alps stop` can end it even if `alps connect` was killed, or could not cancel the job.

After an error, a submission is repeated only if it did not reach Slurm.
If it did in spite of that, the job ends at once: its `agent.json` is gone.

### The name of the agent

The agent's node on the tailnet, and the job, are called `alps-<session>-<random>`.
With the name of the session, the client could take another machine on the tailnet for the agent, or the agent of an earlier session that is still listed.

[](){#ref-design-via}
## FirecREST and ssh

The code that installs the agent and works with the job is behind one interface, `remote` in `cmd/alps/remote.go`, with two versions:

| | `f7t` | `ssh` |
|---|---|---|
| Code | `f7tremote.go`, package `internal/firecrest` | `sshremote.go` |
| Each step | HTTP requests for files and jobs | one shell script on the login node, run with the system `ssh` |
| Agent | uploaded in [parts][ref-design-agent-install], installed by the job | copied in one piece, installed at once |
| `agent.json` | uploaded file | standard input of the script |
| Job's state | from FirecREST | `squeue`, and `sacct` when the job has ended |

The job script is the same, except for the installation of the agent.

`alps` does not change from one to the other by itself.
After a failed submission that could start a second job.

See [FirecREST][ref-design-firecrest] for how its errors are handled.

[](){#ref-design-agent-install}
## Installing the agent with FirecREST

A request to FirecREST can be at most 5 MiB, and the agent is larger: 22 to 24 MB, or 8 to 9 MB compressed.
So the client compresses it and uploads it in parts of just under 5 MiB to the session's directory, and the job joins them.
FirecREST cannot run commands, which is why this is left to the job.

FirecREST also has a transfer for large files.
It goes through object storage and a second Slurm job, which has to wait in a queue of its own, so it is not used.

!!! note "Possible improvement: download the agent"
    The parts are a workaround for the upload limit.
    The job could instead download the agent from the web, for example from a release page or an Artifactory server, and check it against the SHA-256 that the client puts in the job script.
    The client would then upload only `agent.json`, and users would not need the agent builds on their own machine.
    This needs a place where every version of the agent is published, and access to it from the compute nodes.

## Clusters

FirecREST has one URL for each platform, and neither it nor a login node tells the architecture of the compute nodes.
Both are in a table in `cmd/alps/remote.go`: to support another cluster, add it there.

[](){#ref-design-state}
## Session state

The client records each session in `~/.local/state/alps/sessions/<session>/`:

| File | Content |
|---|---|
| `session.json` | name, name of the agent on the tailnet, cluster, way to reach it, job id, end time |
| `key` | the client's private key |
| `known_hosts` | the agent's host key |

The end time is the time the client first saw the job running plus the time limit.
The client does not ask the cluster whether a session is alive: it is running until its end time.
`alps status` and `alps connect` delete the records of those past it.

Two consequences:

* The job started slightly before the client saw that, so it ends slightly before `time-remaining` reaches zero.
* A job that ends early is still listed until its end time. `alps ssh` then fails after the proxy's 30 second wait, and `alps stop` removes the record.
