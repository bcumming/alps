[](){#ref-design-security}
# Security

The agent is reachable by every node on your tailnet, so it does not rely on the tailnet to decide who may log in.

* **Per-session keys.**
  Both key pairs are made by `alps connect` for one session.
  The agent accepts only that session's client key, and ssh accepts only that session's host key.
  Your own ssh keys are never sent to the compute node.
* **`agent.json`** holds the auth key, the agent's private host key and the client's public key.
  It travels on the standard input of the ssh connection to the login node, never on a command line.
  It is written under `umask 077`, and the agent refuses to read it if other users can.
  The agent deletes it on start; `alps stop`, and a failed `alps connect`, delete it if the agent never ran.
* **The auth key** is the one long-lived secret on the cluster side, and exists there only between submission and the agent's start.
  Make it ephemeral, so that nodes it creates are removed when they go offline.
* **Logs.**
  Uploading of the tailnet node's logs to Tailscale is disabled: they contain the names and addresses of the machines.
* **Names.**
  A session name becomes a tailnet host name and part of file paths and shell commands, so it is restricted to a DNS label.
  Other values put into the `sbatch` command are shell-quoted.
