package main

import (
	"testing"
	"time"
)

// TestStatusJSON checks the whole output: scripts depend on it.
func TestStatusJSON(t *testing.T) {
	now := time.Date(2026, 12, 2, 18, 22, 37, 500e6, time.UTC)
	live := []sessionRecord{
		{Name: "big-run", Cluster: "clariden", Via: viaSSH, JobID: "4091772"},
		{Name: "new", Cluster: "daint", Via: viaF7T},
		{Name: "test", Cluster: "daint", JobID: "5514809", Node: "alps-test-1", Ends: now.Add(874*time.Second + 600*time.Millisecond).In(time.FixedZone("CET", 3600))},
	}
	const want = `{
  "sessions": [
    {
      "name": "big-run",
      "state": "starting",
      "cluster": "clariden",
      "job_id": "4091772",
      "via": "ssh",
      "ends": null,
      "remaining_seconds": null
    },
    {
      "name": "new",
      "state": "starting",
      "cluster": "daint",
      "job_id": null,
      "via": "f7t",
      "ends": null,
      "remaining_seconds": null
    },
    {
      "name": "test",
      "state": "running",
      "cluster": "daint",
      "job_id": "5514809",
      "via": "f7t",
      "ends": "2026-12-02T18:37:12Z",
      "remaining_seconds": 874
    }
  ]
}
`
	if got, err := statusJSON(live, now); err != nil || string(got) != want {
		t.Errorf("%v, got:\n%s", err, got)
	}
	if got, err := statusJSON(nil, now); err != nil || string(got) != "{\n  \"sessions\": []\n}\n" {
		t.Errorf("no sessions: %v, %s", err, got)
	}
}

func TestStatusTable(t *testing.T) {
	const want = `session       time-remaining  cluster
--------------------------------------
a-long-name1  not started     clariden
b             21min           daint
`
	got := statusTable([]sessionRecord{{Name: "a-long-name1", Cluster: "clariden"}, {Name: "b", Cluster: "daint", Ends: time.Now().Add(21 * time.Minute)}})
	if got != want {
		t.Errorf("got:\n%s", got)
	}
}
