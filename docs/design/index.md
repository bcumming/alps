[](){#ref-design}
# Design

`alps` is one program.
On your machine it is the *client*; in the job it runs as `alps agent`, the *agent*.
The agents are the same source compiled for the compute nodes, and the client [contains them][ref-design-build].

```mermaid
flowchart LR
    subgraph laptop [your machine]
        ssh --> proxy[alps proxy]
        proxy --> shared[alps tailnet]
        connect[alps connect] --> shared
    end
    subgraph cluster
        slurm[Slurm and file systems]
        subgraph job [Slurm job on a compute node]
            agent[alps agent] --> shell
        end
    end
    connect -- "HTTPS" --> f7t[FirecREST]
    connect -- "or ssh" --> login[login node]
    f7t -- "files, jobs" --> slurm
    login -- "files, jobs" --> slurm
    slurm -. starts .-> job
    shared == "ssh over the tailnet" ==> agent
```

There are two paths to the cluster:

* **Control**: [FirecREST](https://docs.cscs.ch/access/firecrest/), the HTTP API of CSCS, or [ssh to the login node][ref-design-via], used only to install the agent and to submit, query and cancel the job.
* **Data**: ssh from your machine straight to the agent on the compute node, over the tailnet.

The data path does not pass through FirecREST or a login node.
Both ends make outgoing connections only, which is why it works for a compute node that accepts no incoming connections and for a laptop behind NAT.

The rest of this section:

* [Life of a session][ref-design-lifecycle]: what `alps connect` does, and what the client records.
* [The agent][ref-design-agent]: the ssh server in the job.
* [How ssh reaches a session][ref-design-proxy]: the ssh options, the proxy and the background process.
* [FirecREST][ref-design-firecrest]: how its errors are handled.
* [Containers][ref-design-container]: how a session runs in a container.
* [Security][ref-design-security]: keys and secrets.
* [Build and release][ref-design-build]: how the agents get into the client, and how to make a release.
