// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func fastPolling(t *testing.T) {
	old := pollInterval
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = old })
}

// Hardware queues last hours, and a job we stop waiting for still runs and is
// charged.
func TestPollTimeout_AllowsLongHardwareQueues(t *testing.T) {
	if pollTimeout != 24*time.Hour {
		t.Errorf("default wait %v, want 24h", pollTimeout)
	}
	for in, want := range map[string]time.Duration{"": 24 * time.Hour, "nonsense": 24 * time.Hour, "-1h": 24 * time.Hour, "0": 24 * time.Hour, "30m": 30 * time.Minute, "72h": 72 * time.Hour} {
		if got := pollTimeoutFrom(in); got != want {
			t.Errorf("QUELL_POLL_TIMEOUT=%q waits %v, want %v", in, got, want)
		}
	}
	if d := pollPause(time.Minute); d != pollInterval {
		t.Errorf("pause for a new job %v, want %v", d, pollInterval)
	}
	if d := pollPause(time.Hour); d != 30*time.Second {
		t.Errorf("pause after an hour %v, want 30s", d)
	}
}

// A provider that is unreachable for a few minutes does not lose the job.
func TestPollUntil_RidesOutAShortOutage(t *testing.T) {
	fastPolling(t)
	for _, class := range []string{ClassProviderUnavailable, ClassTimeout, ClassRateLimit} {
		calls := 0
		err := pollUntil("ibm", "job", func() (pollTick, error) {
			if calls++; calls <= 10 {
				return pollTick{}, &ProviderError{Provider: "ibm", Class: class}
			}
			return pollTick{Done: true}, nil
		})
		if err != nil {
			t.Errorf("%s: %v", class, err)
		}
	}
	calls := 0
	if err := pollUntil("ibm", "job", func() (pollTick, error) {
		calls++
		return pollTick{}, &ProviderError{Provider: "ibm", Class: ClassProviderUnavailable}
	}); err == nil || calls != pollTransientRetries+1 {
		t.Errorf("a provider that stays down: err %v after %d calls", err, calls)
	}
}

// Azure and Google logins last about an hour. A job still queued when the
// login ends is followed with a new one, through to its result.
func TestPoll_SignsInAgainWhenTheLoginExpires(t *testing.T) {
	fastPolling(t)
	run := func(t *testing.T, body string, poll func(base string, b *bearer) error) {
		polls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if polls++; polls > 2 && r.Header.Get("Authorization") != "Bearer second" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if polls < 5 {
				w.Write([]byte(`{}`))
				return
			}
			w.Write([]byte(body))
		}))
		defer srv.Close()
		renewed := 0
		b := &bearer{token: "first", renew: func() (string, error) { renewed++; return "second", nil }}
		if err := poll(srv.URL, b); err != nil {
			t.Fatal(err)
		}
		if renewed != 1 {
			t.Errorf("signed in again %d times, want once", renewed)
		}
	}
	t.Run("azure", func(t *testing.T) {
		run(t, `{"status":"Succeeded","outputDataUri":"u"}`, func(base string, b *bearer) error {
			_, err := azurePoll(b, validAzureCfg(base), "job")
			return err
		})
	})
	t.Run("google", func(t *testing.T) {
		run(t, `{"executionStatus":{"state":"SUCCESS"},"result":{"a":1}}`, func(base string, b *bearer) error {
			if err := googlePoll(base, b, "job"); err != nil {
				return err
			}
			_, err := googleFetchResult(base, b, "job")
			return err
		})
	})
}

// Credentials that are truly refused still end the wait at once.
func TestBearer_RefusedLoginIsReported(t *testing.T) {
	calls := 0
	refuse := func(string) (*http.Response, error) {
		calls++
		return nil, &ProviderError{Provider: "azure", Class: ClassAuth, Status: 401}
	}
	b := &bearer{token: "a", renew: func() (string, error) { return "b", nil }}
	if _, err := b.do(refuse); ClassOf(err) != ClassAuth || calls != 2 {
		t.Errorf("err %v after %d calls, want auth after 2", err, calls)
	}
	b.renew = func() (string, error) { return "", fmt.Errorf("connection reset") }
	if _, err := b.do(refuse); ClassOf(err) != ClassProviderUnavailable {
		t.Errorf("a passing sign-in failure is %q, want one that is retried", ClassOf(err))
	}
}
