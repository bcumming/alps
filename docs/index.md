[](){#ref-index}
# alps

`alps` starts an interactive session on a compute node of a CSCS Alps cluster, and lets you reach it with ssh from your own machine.

```console
$ alps connect --cluster daint --time 30m --session test
connection test established

$ alps ssh test
[nid001234 ~]$
```

`alps connect` submits a Slurm job that runs a small ssh server, the *agent*, on the compute node.
The agent and your machine both join your private [Tailscale](https://tailscale.com) network, a *tailnet*, and talk to each other there.
The job is submitted through [FirecREST](https://docs.cscs.ch/access/firecrest/), the HTTP API of CSCS, so you do not need ssh access to the cluster.
A session survives a closed laptop or a change of network, and lasts until the job's time limit.

!!! warning "Status"
    `alps` has been tested end to end on Daint only.
    Use one connection at a time: see the [known issue][ref-usage-one-connection].

* [Quick start][ref-quickstart]: build `alps` and start your first session.
* [Usage][ref-usage]: start, use, list and stop sessions.
* [Design][ref-design]: how it works.
