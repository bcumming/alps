[](){#ref-design-firecrest}
# FirecREST

FirecREST returns most errors of the systems behind it to the caller, also those that pass by themselves.
What to do about an error depends on what the request is for.
So the client, the package `internal/firecrest`, has no fixed behaviour: each use gives it a *policy* that describes how to handle each kind of failure.

```go
policy := firecrest.Policy{
    On: map[firecrest.Kind]firecrest.Rule{
        firecrest.Throttled: {Retries: 4, Pause: 2 * time.Second},
        firecrest.SSHFailed: {Retries: 6, Pause: 4 * time.Second, Max: 30 * time.Second},
    },
    Notify: func(r firecrest.Retry) { /* tell the user */ },
}
api := firecrest.New(config).With(policy)
```

The pause doubles after each attempt, up to `Max`, and is longer if the server asks for that.
Without a rule, a failure is returned at once.

## Kinds of failure

| Kind | Cause | Response |
|---|---|---|
| `Throttled` | the limit of requests per minute of the API keys, about 10 was measured | 429 |
| `Unhealthy` | the last check of the cluster failed: FirecREST checks every two minutes, and refuses all requests until a check succeeds | 503, "unhealthy" |
| `SSHFailed` | the ssh connection from FirecREST to the cluster, over which it runs everything | 424 |
| `TimedOut` | a command on the cluster, most may take 5 seconds, or the request | 504, 408, none |
| `CommandFailed` | a command on the cluster, or FirecREST itself | 500 |
| `Unavailable` | a server in front of FirecREST | 502, 503, no JSON |
| `Unreachable` | the network | none |
| `LoginUnavailable` | the server that gives out access tokens | |
| `Rejected` | the request: repeating it does not help | other |

## Requests that must not be done twice

A failed request may have done its work, for example if only the answer was lost.
The client knows for which failures this is impossible, such as `Throttled`.
It repeats the submission of a job only after those, whatever the policy says.

After the others, `alps` looks for the job by its name.
If it is there, its id is used, and if not, the job is submitted again, at most twice.

## Policies of alps

They are in `cmd/alps/f7tremote.go`:

| Policy | Used for | Behaviour |
|---|---|---|
| `stepPolicy` | the steps of `alps connect` and `alps stop` | patient: about 3 minutes for `Unhealthy`, 2 for `SSHFailed`, and less for the others |
| `cancelPolicy` | ending a job | the same, but looks at the job after `CommandFailed`, because `scancel` fails for a job that has ended |
| `checkPolicy` | the state of the job while `alps connect` waits | no repetitions: the question is asked again soon |
