[](){#ref-experiments-path}
# The path to a compute node

*2 December 2026, Tailscale 1.106.1.*

**Question.** Why does the traffic of a session go through a Tailscale relay, and can we avoid that?

**Result.** Tailscale's direct connections need UDP, and Alps gets no UDP replies from the internet.
A path through a login node is faster, but we [decided against it][ref-experiments-path-decision].

## How Tailscale connects two nodes

1. Each node makes outgoing HTTPS connections to the coordination server, for keys and addresses, and to a relay, called [DERP](https://tailscale.com/kb/1232/derp-servers).
2. Traffic can flow through the relay at once.
   It is encrypted end to end: the relay cannot read it.
3. Each node asks a STUN server, over UDP, for its own public address.
   The nodes exchange the answers, and send UDP packets to each other at the same time to [open the firewalls on both sides](https://tailscale.com/blog/how-nat-traversal-works).
4. If that works the traffic moves to the direct path, otherwise it stays on the relay.

## Why it stays on the relay

We sent requests to public UDP services, and to the STUN servers of all 27 Tailscale regions:

| From | STUN, NTP, DNS, QUIC over UDP | HTTPS |
|---|---|---|
| laptop on the CSCS network | all answer | works |
| Daint compute node | no answers | works |
| Daint, Eiger, Clariden and Santis login nodes | no answers | works |

The test does not show whether the requests or the replies are dropped.
Either way step 3 fails on the compute node, whatever the laptop's network is like.
The log of `alps tailnet --verbose` agrees: it shows the session's node with `via=derp`.

We did not test compute nodes of the other clusters.

## A path through a login node

The alternative is a TCP connection from the login node to a port on the compute node, forwarded by ssh:

```console
$ ssh -W <node>:<port> daint
```

We compared the two from the same laptop, to the same Daint compute node, with two runs each:

| Path | Round trip (median) | Download | Upload |
|---|---|---|---|
| relay, as `alps` does now | 40 ms | 1.8 to 2.3 MB/s | 1.2 to 1.6 MB/s |
| login node | 5 to 6 ms | 10 to 11 MB/s | 11 to 15 MB/s |

* The relay runs include the agent's ssh server; the login node runs went to a plain TCP server.
* The laptop was on the CSCS network, which favours the login node.
  From elsewhere the difference is probably smaller.

[](){#ref-experiments-path-decision}
## Decision

**Session traffic does not go through login nodes.**
We use them only where strictly required, such as to submit the job with `--via=ssh`.
Sessions stay on the relay.

Other ways to improve the path, none of them tried:

| Option | Assessment |
|---|---|
| CSCS allows outgoing UDP from compute nodes | could make direct connections possible, if the NAT of the compute nodes cooperates |
| [our own DERP relay](https://tailscale.com/kb/1118/custom-derp-servers) close to CSCS | works over HTTPS, so needs no change at CSCS; needs a server with a public address, and is an alpha feature of Tailscale |
| [Tailscale peer relay](https://tailscale.com/docs/features/peer-relay) | does not help outside Alps, because it uses UDP; inside Alps, it would have to be reachable from the laptop over UDP |

## Rex

[Rex](https://www.superlogical.com) is a terminal multiplexer, in beta since October 2026.
We read its documentation, and did not run it.

* A server on the remote machine keeps the shells alive, and clients detach and attach again.
* It [connects](https://www.superlogical.com/rex/docs/linux/remote-access) with the system `ssh`, or over Tailscale, which it can embed as `alps` does.
  The documentation describes no relay or NAT traversal of its own, so it would use the same Tailscale relay.

Rex does not improve the path, but it could keep shells alive when a connection drops.
With [`alps setup-ssh`][ref-usage-plain-ssh], a session should be usable as an `ssh://` host in Rex.
