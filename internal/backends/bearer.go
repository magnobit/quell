// Copyright 2026 Magnobit, Inc. All rights reserved.

package backends

import "net/http"

// bearer is a provider login that expires (about an hour for Google and
// Azure), often sooner than a queued hardware job finishes.
type bearer struct {
	token string
	renew func() (string, error)
}

// do makes a call that is safe to repeat. When the provider says the login is
// no longer good, it signs in again and repeats the call once.
func (b *bearer) do(call func(token string) (*http.Response, error)) (*http.Response, error) {
	resp, err := call(b.token)
	if err == nil || ClassOf(err) != ClassAuth || b.renew == nil {
		return resp, err
	}
	token, renewErr := b.renew()
	if renewErr != nil {
		// Signing in may fail for a passing reason; pollUntil tries again.
		if c := ClassOf(renewErr); c == ClassTimeout || c == ClassProviderUnavailable {
			return nil, renewErr
		}
		return nil, err
	}
	b.token = token
	return call(b.token)
}
