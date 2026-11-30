// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapp_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"time"

	"github.com/bborbe/errors"
	libhttp "github.com/bborbe/http"
	"github.com/bradleyfalzon/ghinstallation/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/maintainer/githubapp"
)

const mintPath = "/app/installations/456/access_tokens"

// tokenMintServer answers the installation token mint with the given status and
// headers, and fails the test on any other path.
func tokenMintServer(status int, headers map[string]string, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != mintPath || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		for key, value := range headers {
			w.Header().Set(key, value)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
}

// newTestClient returns an App client pointed at serverURL.
func newTestClient(ctx context.Context, serverURL string) *http.Client {
	client, err := githubapp.NewClient(ctx, githubapp.Config{
		AppID:          123,
		InstallationID: 456,
		PEM:            generateRSAKey(),
		BaseURL:        serverURL,
	})
	Expect(err).NotTo(HaveOccurred())
	return client
}

// withRetry wraps client.Transport in the watchers' retry round tripper, with
// the stub host allowed and the wait suppressed.
func withRetry(client *http.Client, serverURL string) {
	u, err := url.Parse(serverURL)
	Expect(err).NotTo(HaveOccurred())
	client.Transport = libhttp.NewRoundTripperRetryWithBackoff(
		client.Transport,
		libhttp.RetryBackoffOptions{
			RetryHosts: []string{u.Hostname()},
			Sleep:      func(ctx context.Context, d time.Duration) error { return nil },
		},
	)
}

func getRepo(ctx context.Context, client *http.Client, serverURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/repos/owner/repo", nil)
	Expect(err).NotTo(HaveOccurred())
	return client.Do(req)
}

var _ = Describe("NewClient token mint rate limit", func() {
	var server *httptest.Server

	AfterEach(func() {
		if server != nil {
			server.Close()
		}
	})

	It("surfaces a rate-limited 403 token mint as a response", func(ctx context.Context) {
		server = tokenMintServer(
			http.StatusForbidden,
			map[string]string{"Retry-After": "1"},
			`{"message":"API rate limit exceeded"}`,
		)
		client := newTestClient(ctx, server.URL)

		resp, err := getRepo(ctx, client, server.URL)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp).NotTo(BeNil())
		defer resp.Body.Close()
		Expect(resp.StatusCode).To(Equal(http.StatusForbidden))
		body, err := io.ReadAll(resp.Body)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).To(ContainSubstring("rate limit"))
	})

	It("surfaces a 429 token mint as a response", func(ctx context.Context) {
		server = tokenMintServer(
			http.StatusTooManyRequests,
			map[string]string{"Retry-After": "1"},
			`{"message":"secondary rate limit"}`,
		)
		client := newTestClient(ctx, server.URL)

		resp, err := getRepo(ctx, client, server.URL)
		Expect(err).NotTo(HaveOccurred())
		Expect(resp).NotTo(BeNil())
		defer resp.Body.Close()
		Expect(resp.StatusCode).To(Equal(http.StatusTooManyRequests))
	})

	It("retries a rate-limited token mint and completes the request", func(ctx context.Context) {
		tokenCalls := 0
		apiCalls := 0
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == mintPath && r.Method == http.MethodPost:
				tokenCalls++
				w.Header().Set("Content-Type", "application/json")
				if tokenCalls == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(http.StatusForbidden)
					_, _ = io.WriteString(w, `{"message":"API rate limit exceeded"}`)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"token":"ghs_test","expires_at":"2099-01-01T00:00:00Z"}`)
			case r.URL.Path == "/repos/owner/repo" && r.Method == http.MethodGet:
				apiCalls++
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		client := newTestClient(ctx, server.URL)
		withRetry(client, server.URL)

		resp, err := getRepo(ctx, client, server.URL)
		Expect(err).NotTo(HaveOccurred())
		defer resp.Body.Close()
		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(tokenCalls).To(Equal(2))
		Expect(apiCalls).To(Equal(1))
	})

	It("does not surface or retry a non-rate-limit 403 token mint", func(ctx context.Context) {
		tokenCalls := 0
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == mintPath && r.Method == http.MethodPost {
				tokenCalls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"message":"Resource not accessible by integration"}`)
				return
			}
			http.NotFound(w, r)
		}))
		client := newTestClient(ctx, server.URL)
		withRetry(client, server.URL)

		resp, err := getRepo(ctx, client, server.URL)
		Expect(err).To(HaveOccurred())
		Expect(resp).To(BeNil())
		Expect(tokenCalls).To(Equal(1))
	})

	It("returns a 401 token mint as an error, not a response", func(ctx context.Context) {
		server = tokenMintServer(
			http.StatusUnauthorized,
			nil,
			`{"message":"Bad credentials"}`,
		)
		client := newTestClient(ctx, server.URL)

		resp, err := getRepo(ctx, client, server.URL)
		Expect(err).To(HaveOccurred())
		Expect(resp).To(BeNil())

		var httpErr *ghinstallation.HTTPError
		Expect(errors.As(err, &httpErr)).To(BeTrue())
		Expect(httpErr.Response).NotTo(BeNil())
		Expect(httpErr.Response.StatusCode).To(Equal(http.StatusUnauthorized))
	})
})
