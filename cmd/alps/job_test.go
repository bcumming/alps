package main

import "time"

// testJob is the smallest job.
var testJob = jobSpec{session: "test", limit: 30 * time.Minute, partition: "debug"}
