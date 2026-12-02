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

`alps proxy <session>` joins the tailnet with the machine's stored login, waits up to 30 seconds for the session's node to be online, connects to its port 22, and copies between that connection and standard input and output.

The tailnet node is part of the `alps` process, built with Tailscale's `tsnet` library.
Nothing is installed and no network interface is created, on either side.
Tailscale connects the two nodes directly when it can, and through its relays when it cannot.

`alps setup-ssh` writes the same options as one `Host` block for each running session to `~/.local/state/alps/ssh_config`, and adds an `Include` of that file at the top of `~/.ssh/config`.
The file is rewritten by `connect`, `status` and `stop`.
