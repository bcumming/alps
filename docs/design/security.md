[](){#ref-design-security}
# Security

The agent is reachable by every node on your tailnet, so it does not rely on the tailnet to decide who may log in.

* **Per-session keys.**
  Both key pairs are made by `alps connect` for one session.
  The agent accepts only that session's client key, and ssh accepts only that session's host key.
  Your own ssh keys are never sent to the compute node.
* **`agent.json`** holds the auth key, the agent's private host key and the client's public key.
  With `--via=f7t` it is uploaded through FirecREST, so the CSCS API gateway handles its content.
  With `--via=ssh` it travels on the standard input of the ssh connection, never on a command line.
  It is never part of the job script or the job's environment, because Slurm stores those.
  Its directory gets mode 700 before anything is uploaded, and the agent refuses to read the file if other users can.
  The agent deletes it on start; `alps stop`, and a failed `alps connect`, delete it if the agent never ran.
* **The CSCS API keys** let a program act as you on the clusters.
  They stay on your machine: `alps` refuses a key file that other users have access to, sends the keys only to the CSCS identity provider, and uses the access tokens it gets, which last 5 minutes, only for FirecREST.
* **The auth key** is the one long-lived secret on the cluster side, and exists there only between submission and the agent's start.
  Make it ephemeral, so that nodes it creates are removed when they go offline.
* **Private files.**
  `alps` refuses to read the auth key, the API keys and its own records of sessions if other users have access to the file.
* **Logs.**
  Uploading of the tailnet node's logs to Tailscale is disabled: they contain the names and addresses of the machines.
* **Names.**
  A session name becomes part of a tailnet host name, file paths and shell commands, so it is restricted to the characters of a DNS label.
  The names of the uenv, view, EDF and image are part of the job script, and are restricted to the characters that such names use.
* **EDFs.**
  The copy of a local EDF is a file in the session's private directory.
  It is not part of the job script, because an EDF can set variables that are secret.
* **Containers** limit what programs in a session can see of the file systems.
  With `--image` the home directory is not mounted.
  They are no protection against a malicious image: it has your rights on what is mounted, and the network.
