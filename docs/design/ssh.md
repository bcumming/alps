[](){#ref-design-proxy}
# How ssh reaches a session

`alps ssh <session> ...` replaces itself with the system `ssh`, with these options put first so that they win:

```
ProxyCommand          '<path to alps>' proxy <session>
IdentityFile          ~/.local/state/alps/sessions/<session>/key
IdentitiesOnly        yes
UserKnownHostsFile    ~/.local/state/alps/sessions/<session>/known_hosts
GlobalKnownHostsFile  /dev/null
StrictHostKeyChecking yes
HostKeyAlias          <session>
```

`alps proxy <session>` asks the [background process][ref-design-shared] for a connection to port 22 of the session's node, and copies between that and standard input and output.
The process waits up to 30 seconds to join the tailnet, if it has to, and then as long for the node to be online.

The tailnet nodes are part of `alps`, built with Tailscale's `tsnet` library.
Nothing is installed and no network interface is created, on either side.
Tailscale connects the two nodes directly when it can, and through its relays when it cannot.
On Daint it is [always a relay][ref-experiments-path], because compute nodes cannot use UDP to the internet.

`alps setup-ssh` writes the same options as one `Host` block for each running session to `~/.local/state/alps/ssh_config`, and adds an `Include` of that file at the top of `~/.ssh/config`.
The file is rewritten by `connect`, `status` and `stop`.

`alps exec` runs `ssh` with the same options.
ssh joins the arguments of a command with spaces, and the agent passes the result to a shell.
So `alps exec` quotes each argument, and puts `exec` in front: the shell replaces itself with the command, which then receives the signals itself.

[](){#ref-design-shared}
## The background process

Your machine has one identity on the tailnet, and only one process can use it at a time.
With two, the traffic for both goes to one of them, and both freeze.
So one process, `alps tailnet`, holds the tailnet node, and `connect` and `proxy` use it through a unix socket.

* **Start.** A command that cannot connect to the socket starts the process, detached from the terminal, and tries again.
  If several do so at once, a lock file lets one of the new processes live.
* **End.** It exits after 10 minutes without connections.
  If it is killed, its connections are lost, and the next command starts a new one.
* **Login.** If your machine has to log in, the process passes the login URL to the command that waits for it, which prints it.
* **Requests.** Each is one connection with one line of JSON: `join`, `online`, `dial` or `stop`.
  After the answer to `dial`, the connection carries the ssh traffic.

The socket and its directory are accessible only to you.
Someone who can use the socket can reach the nodes of your tailnet, but still needs a session's key to log in to it.

`alps tailnet --stop` ends the process, with all connections.
A process that is running does not change when you install a new version of `alps`: stop it to use the new one.
To see the log of the tailnet library, stop it and run `alps tailnet --verbose` in a terminal of its own.
