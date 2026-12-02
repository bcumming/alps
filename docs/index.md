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
The login node is used only to submit the job, so a session survives a closed laptop or a change of network, and lasts until the job's time limit.

!!! warning "Status"
    The commands are implemented and pass the local tests.
    They have not yet been run end to end against a cluster.

* [Quick start][ref-quickstart]: build `alps` and start your first session.
* [Usage][ref-usage]: start, use, list and stop sessions.
* [Design][ref-design]: how it works.
