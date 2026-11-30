// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapp

import (
	"bytes"
	"io"
	"net/http"

	"github.com/bborbe/errors"
	libhttp "github.com/bborbe/http"
	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/golang/glog"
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
// Only a response that classifies as a rate limit is surfaced. Every other
// failure — a 401, a non-rate-limit 403 such as a missing App permission, a
// network error, or a non-2xx on the request itself — passes through unchanged,
// so a genuine auth failure still fails fast.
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
	surfaced, ok := rateLimitedTokenResponse(req, err)
	if !ok {
		return nil, err
	}
	return surfaced, nil
}

// rateLimitedTokenResponse returns the token-mint response carried by err when
// that response classifies as a rate limit.
//
// The response body is read and closed here, then restored on the returned
// copy: ghinstallation leaves a non-2xx token response body open for the caller,
// and a retry layer above reads the body again to classify it.
func rateLimitedTokenResponse(req *http.Request, err error) (*http.Response, bool) {
	var httpErr *ghinstallation.HTTPError
	if !errors.As(err, &httpErr) || httpErr.Response == nil {
		return nil, false
	}

	body, readErr := io.ReadAll(httpErr.Response.Body)
	closeErr := httpErr.Response.Body.Close()
	if readErr != nil || closeErr != nil {
		return nil, false
	}

	if libhttp.ClassifyRateLimitResponse(httpErr.Response, body) == libhttp.RateLimitClassNone {
		return nil, false
	}

	glog.V(2).Infof(
		"githubapp: token mint rate limited installation_id=%d status=%d — surfacing the response for retry",
		httpErr.InstallationID,
		httpErr.Response.StatusCode,
	)

	out := *httpErr.Response
	out.Body = io.NopCloser(bytes.NewReader(body))
	out.ContentLength = int64(len(body))
	out.Request = req
	return &out, true
}
