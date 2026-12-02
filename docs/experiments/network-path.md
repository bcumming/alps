[](){#ref-experiments-path}
# The path to a compute node

*2 December 2026, Tailscale 1.106.1.*

**Question.** Why does the traffic of a session go through a Tailscale relay, and can we avoid that?

**Result.** Tailscale's direct connections need UDP, and Alps gets no UDP replies from the internet.
A path through a login node is faster, but we [decided against it][ref-experiments-path-decision].
A direct connection [requires][ref-experiments-path-direct] outgoing UDP from the compute nodes, and a NAT with endpoint-independent mapping.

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

[](){#ref-experiments-path-direct}
## Requirements for a direct connection

*From the documentation and source code of Tailscale, not tested on Alps.*

A direct connection is a UDP flow between the agent's socket on the compute node and the socket of `alps tailnet` on the laptop.
Both ends send first, so neither needs an open incoming port.
It depends on the firewall, the NAT and the agent:

| Component | Now | Required |
|---|---|---|
| Firewall, compute nodes to the internet | no UDP replies arrive | stateful outgoing UDP: from source port 41641 to any address and port, and to port 3478 for STUN ([reference](https://tailscale.com/docs/reference/faq/firewall-ports)) |
| NAT of the compute nodes | behaviour for UDP unknown | endpoint-independent mapping |
| Agent | random UDP port | port 41641 (`Port` of `tsnet.Server`), if the firewall rule matches the source port |

The destination cannot be restricted, because the address and port of the laptop are those that its own NAT assigns.

### NAT mapping

With endpoint-independent mapping, one internal address and port has the same public address and port for every destination.
The address that a STUN server reports is then also valid for the laptop.
With endpoint-dependent mapping, the NAT assigns another port for the flow to the laptop, which the laptop does not know.

Tailscale calls these easy and hard NAT, and connects [as follows](https://tailscale.com/docs/reference/device-connectivity):

| Laptop | Compute node: easy NAT | Compute node: hard NAT |
|---|---|---|
| no NAT | direct | direct |
| easy NAT | direct | relay |
| hard NAT | relay | relay |

The laptop in our test was behind an easy NAT.
Without a direct path, the connection stays on the relay.

The mapping can be measured from a compute node, by sending STUN requests from one socket to several servers.
It is endpoint-independent if all of them report the same address and port.

### Peer relay

A [peer relay](https://tailscale.com/docs/features/peer-relay) is a tailnet node that forwards UDP between two others.
Tailscale prefers it to DERP when there is no direct path.

* It needs one UDP port that both the laptop and the compute node can reach.
* Both ends send to a fixed address, so the type of NAT does not matter.
* It serves the devices of one tailnet only, and the policy of the tailnet has to grant its use.
* The client side is part of the Tailscale library in `alps`.

### Custom DERP server

A [DERP server](https://tailscale.com/kb/1118/custom-derp-servers) close to the cluster would shorten the present path, without UDP between the nodes and the internet.

* It needs a public address without NAT, with TCP ports 80 and 443 and UDP port 3478 open.
* Each tailnet that uses it has to list it in its policy.
* Tailscale describes the feature as alpha.

## Rex

[Rex](https://www.superlogical.com) is a terminal multiplexer, in beta since October 2026.
We read its documentation, and did not run it.

* A server on the remote machine keeps the shells alive, and clients detach and attach again.
* It [connects](https://www.superlogical.com/rex/docs/linux/remote-access) with the system `ssh`, or over Tailscale, which it can embed as `alps` does.
  The documentation describes no relay or NAT traversal of its own, so it would use the same Tailscale relay.

Rex does not improve the path, but it could keep shells alive when a connection drops.
With [`alps setup-ssh`][ref-usage-plain-ssh], a session should be usable as an `ssh://` host in Rex.
