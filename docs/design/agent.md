[](){#ref-design-agent}
# The agent

`alps agent` is a single-user ssh server.
It runs as you, with no privileges, as the process of the job.

On start it:

1. reads `agent.json` and deletes it, or reads it from standard input in a [container][ref-design-container];
2. joins the tailnet as an ephemeral node, with the [name][ref-design-lifecycle] that the client chose, using the auth key, with its state in a temporary directory;
3. listens for ssh on port 22 of its tailnet address.
   That port exists only inside the agent process: it is not a port of the compute node.

If it has not joined after 3 minutes, it gives up, and the job ends.

It accepts one client key, and ignores the user name.
For that client it serves:

| Request | What the agent does |
|---|---|
| shell | runs `$SHELL -l` on a pseudo-terminal, or the first of `/bin/bash` and `/bin/sh` that exists if there is no such shell |
| command | runs `$SHELL -c <command>` |
| `sftp` subsystem | serves your files, for `scp` and `sftp` |
| `direct-tcpip` | connects to a port of the node, for `ssh -L` |

A command without a terminal runs in a process group of its own.
When the client goes away, the group gets `SIGTERM`, and `SIGKILL` after 5 seconds.
With a terminal it gets a hangup, `SIGHUP`.

Each process starts with the agent's own environment, so it sees what the job sees, plus any variables the client sends.

If the node has no terminfo entry for the client's terminal, the agent sets `TERM` to `xterm-256color`.
Otherwise new terminals such as Ghostty (`xterm-ghostty`) are unknown to programs on the cluster.

On `SIGTERM`, at the time limit or from `scancel`, the agent closes the server, logs out of the tailnet so that its node is removed at once, and deletes its state.
