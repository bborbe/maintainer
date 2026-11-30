// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapp

import (
	stderrors "errors"
	"net/http"

	"github.com/bradleyfalzon/ghinstallation/v2"
)

// newResponseSurfacingTransport wraps inner so that a rate-limited token mint
// reaches the caller as a response rather than an error.
//
// ghinstallation mints the installation access token lazily, on the first round
// trip, and reports a non-2xx token response as an *HTTPError carrying that
// response. A retry round tripper above this one can only classify a response,
// so without this wrapper a throttled token refresh is returned as an error and
// every API call in the poll cycle fails instead of waiting out the limit.
//
// Only a 403 or 429 token response is surfaced. A 401, a network failure, or a
// non-2xx on the request itself passes through unchanged, so a genuine auth
// failure still fails fast.
func newResponseSurfacingTransport(inner http.RoundTripper) http.RoundTripper {
	return &responseSurfacingTransport{inner: inner}
}

type responseSurfacingTransport struct {
	inner http.RoundTripper
}

// RoundTrip implements http.RoundTripper.
func (t *responseSurfacingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.inner.RoundTrip(req)
	if err == nil {
		return resp, nil
	}
	var httpErr *ghinstallation.HTTPError
	if stderrors.As(err, &httpErr) && isRateLimitStatus(httpErr.Response) {
		return httpErr.Response, nil
	}
	return resp, err
}

// isRateLimitStatus reports whether resp carries a status a rate-limit-aware
// retry layer can classify. The class itself is decided by that layer from the
// response headers and body, never here.
func isRateLimitStatus(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	return resp.StatusCode == http.StatusForbidden ||
		resp.StatusCode == http.StatusTooManyRequests
}
