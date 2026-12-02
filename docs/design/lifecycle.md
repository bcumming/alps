[](){#ref-design-lifecycle}
# Life of a session

## What `alps connect` does

```mermaid
sequenceDiagram
    participant C as alps connect
    participant L as login node
    participant A as agent (in the job)
    participant T as tailnet
    C->>T: join
    C->>L: probe, install the agent if it differs
    C->>C: make the session's keys
    C->>L: agent.json on stdin, sbatch
    L-->>A: job starts
    A->>T: join as the session name
    C->>T: wait for a node with that name
    C->>A: ssh login with the session's keys
    C->>C: save the session
```

1. **Options.**
    Command line, then the named configuration, then defaults.
    A session with the same name that is still running is an error.
2. **Join the tailnet.**
    This comes first because a first run needs a browser login, which should not happen while a job waits.
3. **Check the agent.**
    One script on the login node prints `uname -m` and the SHA-256 of `~/.local/share/alps/alps-$(uname -m)`.
    If that differs from the local build for that architecture, the build is copied over.
    The home directory is shared between clusters of different architectures, hence the machine type in the file name.
4. **Make the keys.**
    Two new ed25519 key pairs: one for the client to log in with, one as the agent's host key.
5. **Submit.**
    One script on the login node writes `agent.json` from standard input and runs:

    ```
    sbatch --parsable --job-name=alps-<session> --time=<minutes> --partition=<partition> \
           [--account=...] [--uenv=... [--view=...]] --output=<dir>/job-%j.out \
           --wrap "exec <agent> agent --session <dir>/agent.json"
    ```

    `exec` makes the agent the job's process, so it gets the signal when the job ends.
    `--uenv` and `--view` are options of the uenv Slurm plugin: the environment is set for the whole job.

6. **Wait.**
    Every second the client looks for an online tailnet node named after the session.
    Every 15 seconds it asks `squeue` for the job's state, and gives up if the job has left the queue.
7. **Check.**
    When the node appears, the client logs in to the agent with the session's keys and disconnects.
    The node appears shortly before the ssh server listens, so this is retried for up to 30 seconds.
8. **Save.**
    The client writes the session's directory and rewrites its `ssh_config`.

If anything fails after the job is submitted, or you press ++ctrl+c++, the job is cancelled and its directory on the cluster removed.

Every script that runs on the login node reports values as lines of the form `alps-<key>=<value>`.
Other output, such as text printed by your shell start-up files, is ignored.

[](){#ref-design-state}
## Session state

The client records each session in `~/.local/state/alps/sessions/<session>/`:

| File | Content |
|---|---|
| `session.json` | name, cluster, partition, job id, start and end time |
| `key` | the client's private key |
| `known_hosts` | the agent's host key |

The end time is the time the session first answered plus the time limit.
The client does not ask the cluster whether a session is alive: it is running until its end time.
Any command that lists sessions deletes the records of those past it.

Two consequences:

* The job started slightly before the session answered, so it ends slightly before `time-remaining` reaches zero.
* A job that ends early is still listed until its end time. `alps ssh` then fails after the proxy's 30 second wait, and `alps stop` removes the record.
