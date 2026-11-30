// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package githubapp_test

import (
	"context"
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/bradleyfalzon/ghinstallation/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/maintainer/githubapp"
)

// tokenMintServer answers the installation token mint with the given status and
// headers, and fails the test on any other path.
func tokenMintServer(status int, headers map[string]string, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app/installations/456/access_tokens" || r.Method != http.MethodPost {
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

var _ = Describe("NewClient token mint rate limit", func() {
	var server *httptest.Server

	AfterEach(func() {
		if server != nil {
			server.Close()
		}
	})

	doRequest := func(client *http.Client, baseURL string) (*http.Response, error) {
		req, err := http.NewRequest(http.MethodGet, baseURL+"/repos/owner/repo", nil)
		Expect(err).NotTo(HaveOccurred())
		return client.Do(req)
	}

	It(
		"surfaces a 403 token mint as a response so a retry layer can retry it",
		func(ctx context.Context) {
			server = tokenMintServer(
				http.StatusForbidden,
				map[string]string{"Retry-After": "1"},
				`{"message":"API rate limit exceeded"}`,
			)
			client, err := githubapp.NewClient(ctx, githubapp.Config{
				AppID:          123,
				InstallationID: 456,
				PEM:            generateRSAKey(),
				BaseURL:        server.URL,
			})
			Expect(err).NotTo(HaveOccurred())

			resp, err := doRequest(client, server.URL)
			Expect(err).NotTo(HaveOccurred())
			Expect(resp).NotTo(BeNil())
			defer resp.Body.Close()
			Expect(resp.StatusCode).To(Equal(http.StatusForbidden))
			body, err := io.ReadAll(resp.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("rate limit"))
		},
	)

	It(
		"surfaces a 429 token mint as a response so a retry layer can retry it",
		func(ctx context.Context) {
			server = tokenMintServer(
				http.StatusTooManyRequests,
				map[string]string{"Retry-After": "1"},
				`{"message":"secondary rate limit"}`,
			)
			client, err := githubapp.NewClient(ctx, githubapp.Config{
				AppID:          123,
				InstallationID: 456,
				PEM:            generateRSAKey(),
				BaseURL:        server.URL,
			})
			Expect(err).NotTo(HaveOccurred())

			resp, err := doRequest(client, server.URL)
			Expect(err).NotTo(HaveOccurred())
			Expect(resp).NotTo(BeNil())
			defer resp.Body.Close()
			Expect(resp.StatusCode).To(Equal(http.StatusTooManyRequests))
		},
	)

	It("returns a 401 token mint as an error, not a response", func(ctx context.Context) {
		server = tokenMintServer(
			http.StatusUnauthorized,
			nil,
			`{"message":"Bad credentials"}`,
		)
		client, err := githubapp.NewClient(ctx, githubapp.Config{
			AppID:          123,
			InstallationID: 456,
			PEM:            generateRSAKey(),
			BaseURL:        server.URL,
		})
		Expect(err).NotTo(HaveOccurred())

		resp, err := doRequest(client, server.URL)
		Expect(err).To(HaveOccurred())
		Expect(resp).To(BeNil())

		var httpErr *ghinstallation.HTTPError
		Expect(stderrors.As(err, &httpErr)).To(BeTrue())
		Expect(httpErr.Response).NotTo(BeNil())
		Expect(httpErr.Response.StatusCode).To(Equal(http.StatusUnauthorized))
	})
})
