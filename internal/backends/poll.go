// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"fmt"
	"os"
	"time"
)

// pollInterval / pollTimeout bound every provider status loop. Tests may
// shorten them. Hardware queues can last many hours and a job left behind
// still runs and is charged, so the wait is a day unless QUELL_POLL_TIMEOUT
// (a Go duration, such as 48h or 30m) says otherwise. A timeout never claims
// the provider cancelled.
var (
	pollInterval = 4 * time.Second
	pollTimeout  = pollTimeoutFrom(os.Getenv("QUELL_POLL_TIMEOUT"))
	// Checks that may fail in a row, with growing pauses: about nine minutes
	// of a provider being unreachable or refusing us for asking too often.
	pollTransientRetries = 20
	pollRateLimitRetries = 20
)

const defaultPollTimeout = 24 * time.Hour

func pollTimeoutFrom(v string) time.Duration {
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	return defaultPollTimeout
}

type pollTick struct {
	Done    bool
	Failed  bool
	Status  string
	Message string
}

func pollUntil(provider, jobID string, tick func() (pollTick, error)) error {
	started := time.Now()
	deadline := started.Add(pollTimeout)
	transients := 0
	rateLimits := 0
	for {
		if time.Now().After(deadline) {
			return &ProviderError{
				Provider: provider,
				Class:    ClassTimeout,
				Message:  "poll deadline exceeded; provider job may still be running",
			}
		}
		result, err := tick()
		if err != nil {
			switch ClassOf(err) {
			case ClassRateLimit:
				rateLimits++
				if rateLimits > pollRateLimitRetries {
					return err
				}
				sleepPoll(pollBackoff(rateLimits))
				continue
			case ClassTimeout, ClassProviderUnavailable:
				transients++
				if transients > pollTransientRetries {
					return err
				}
				sleepPoll(pollBackoff(transients))
				continue
			default:
				return err
			}
		}
		transients = 0
		rateLimits = 0
		if result.Done {
			fmt.Print("\n")
			return nil
		}
		if result.Failed {
			msg := result.Message
			if msg == "" {
				msg = result.Status
			}
			return &ProviderError{
				Provider: provider,
				Class:    ClassProviderError,
				Message:  redactSecrets("job " + jobID + ": " + msg),
			}
		}
		status := result.Status
		if status == "" {
			status = "pending"
		}
		fmt.Printf("\r  %s job status: %-12s", provider, status)
		sleepPoll(pollPause(time.Since(started)))
	}
}

// pollPause is the time to the next check: short while a quick job may finish,
// longer once the job has been queued for a while.
func pollPause(waited time.Duration) time.Duration {
	if waited > 10*time.Minute && pollInterval < 30*time.Second {
		return 30 * time.Second
	}
	return pollInterval
}

func pollBackoff(attempt int) time.Duration {
	d := pollInterval * time.Duration(1<<uint(min(attempt-1, 3)))
	if d > 30*time.Second {
		return 30 * time.Second
	}
	if d < pollInterval {
		return pollInterval
	}
	return d
}

func sleepPoll(d time.Duration) {
	if d <= 0 {
		return
	}
	time.Sleep(d)
}
