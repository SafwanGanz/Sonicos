package queue

import (
	"math/rand"
	"time"
)

const (
	tableName = "sonicos_message_jobs"

	// DefaultMaxAttempts bounds how many times a job is retried before it is
	// marked permanently failed.
	DefaultMaxAttempts = 5

	// Allow command cleanup and final database writes before reclaiming a job.
	DefaultLease = 6 * time.Minute
	Retention    = 24 * time.Hour

	// PollEvery is the recovery sweeper interval.
	PollEvery = 3 * time.Second

	recoverBase = 2 * time.Second
	recoverMax  = 2 * time.Minute
)

// backoff returns an exponential backoff with jitter for the given attempt.
func backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	shift := attempts - 1
	if shift > 6 {
		shift = 6
	}
	d := recoverBase << shift
	if d > recoverMax {
		d = recoverMax
	}
	// Add up to 20% jitter to avoid thundering-herd retries.
	jitter := time.Duration(rand.Int63n(int64(d)/5 + 1))
	return d + jitter
}
