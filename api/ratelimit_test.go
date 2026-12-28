package api

import (
	"bytes"
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 500_000_000, time.UTC)

	tests := []struct {
		name   string
		header string
		wantD  time.Duration
		wantOK bool
	}{
		{"empty", "", 0, false},
		{"seconds", "10", 10 * time.Second, true},
		{"seconds trimmed", "  7 ", 7 * time.Second, true},
		{"zero is valid", "0", 0, true},
		{"negative is invalid", "-3", 0, false},
		{"invalid text", "soon", 0, false},
		{"overflow seconds", "99999999999999999", time.Duration(math.MaxInt64), true},
		{"overflow beyond int64", "999999999999999999999999999999", time.Duration(math.MaxInt64), true},
		{"negative overflow beyond int64", "-999999999999999999999999999999", 0, false},
		// http.TimeFormat drops subseconds: 12:00:02.0 - 12:00:00.5 = 1.5s -> ceil 2s.
		{"http-date rounded up", now.Add(2 * time.Second).UTC().Format(http.TimeFormat), 2 * time.Second, true},
		{"http-date past is valid zero", now.Add(-5 * time.Second).UTC().Format(http.TimeFormat), 0, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			if tc.header != "" {
				h.Set("Retry-After", tc.header)
			}
			gotD, gotOK := parseRetryAfter(h, now)
			assert.Equal(t, tc.wantOK, gotOK)
			assert.Equal(t, tc.wantD, gotD)
		})
	}

	// maxlag keeps its 5s fallback for missing, zero, or invalid headers.
	assert.Equal(t, 5*time.Second, retryAfter(http.Header{}))
	assert.Equal(t, 5*time.Second, retryAfter(http.Header{"Retry-After": {"0"}}))
	assert.Equal(t, 5*time.Second, retryAfter(http.Header{"Retry-After": {"soon"}}))
	assert.Equal(t, 3*time.Second, retryAfter(http.Header{"Retry-After": {"3"}}))
}

func TestRateLimitBackoffSaturation(t *testing.T) {
	assert.Equal(t, 5*time.Second, rateLimitBackoff(0))
	assert.Equal(t, 10*time.Second, rateLimitBackoff(1))
	assert.Equal(t, 20*time.Second, rateLimitBackoff(2))
	assert.Equal(t, 40*time.Second, rateLimitBackoff(3))
	assert.Equal(t, 60*time.Second, rateLimitBackoff(4))
	assert.Equal(t, 60*time.Second, rateLimitBackoff(5))
	assert.Equal(t, 60*time.Second, rateLimitBackoff(99))
	assert.Equal(t, 60*time.Second, rateLimitBackoff(1000))
}

func TestIsMediaWikiRateLimited(t *testing.T) {
	assert.True(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited"}}, nil))
	assert.True(t, isMediaWikiRateLimited(http.Header{}, []byte(`{"error":{"code":"ratelimited","info":"slow"}}`)))
	assert.True(t, isMediaWikiRateLimited(http.Header{}, []byte(`{"errors":[{"code":"ratelimited"}]}`)))
	assert.True(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited, ratelimited"}}, []byte(`{"error":{"code":"ratelimited"},"errors":[{"code":"ratelimited"}]}`)))

	// Composite errors in header or JSON must not retry.
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited"}}, []byte(`{"errors":[{"code":"ratelimited"},{"code":"editconflict"}]}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited"}}, []byte(`{"error":{"code":"editconflict"}}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited, badtoken"}}, []byte(`{"error":{"code":"ratelimited"}}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited", "badtoken"}}, []byte(`{"error":{"code":"ratelimited"}}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{}, []byte(`{"error":{"code":"ratelimited"},"errors":[{"code":"badtoken"}]}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{}, []byte(`{"error":{"code":"ratelimited"},"errors":[{}]}`)))

	// Explicit action success payloads or non-error JSON objects must not retry.
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited"}}, []byte(`{"edit":{"result":"Success","newrevid":123}}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited"}}, []byte(`{"upload":{"result":"Success","filename":"A.png"}}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited"}}, []byte(`{"edit":{"result":"Success","newrevid":123},"error":{"code":"ratelimited"}}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{"Mediawiki-Api-Error": {"ratelimited"}}, []byte(`{"ok":true}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{}, []byte(`{"ok":true}`)))
	assert.False(t, isMediaWikiRateLimited(http.Header{}, nil))
}

func TestRateLimitLong429BodyInspection(t *testing.T) {
	pad := strings.Repeat("x", 1500)

	t.Run("long pure ratelimited retries and keeps displayed body capped", func(t *testing.T) {
		calls := 0
		longJSON := `{"error":{"info":"` + pad + `","code":"ratelimited"}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(longJSON))
		}))
		defer srv.Close()

		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(1))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		var he *HTTPError
		require.ErrorAs(t, err, &he)
		assert.Equal(t, 2, calls)
		assert.LessOrEqual(t, len(he.Body), maxHTTPErrorBodyBytes)
	})

	t.Run("long composite error past 1024 bytes does not retry", func(t *testing.T) {
		calls := 0
		longJSON := `{"error":{"info":"` + pad + `","code":"ratelimited"},"errors":[{"code":"badtoken"}]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("MediaWiki-API-Error", "ratelimited")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(longJSON))
		}))
		defer srv.Close()

		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		var he *HTTPError
		require.ErrorAs(t, err, &he)
		assert.Equal(t, 1, calls)
	})

	t.Run("truncated body over inspection limit does not retry", func(t *testing.T) {
		calls := 0
		hugeJSON := `{"error":{"info":"` + strings.Repeat("y", maxRateLimitInspectBytes+200) + `","code":"ratelimited"}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("MediaWiki-API-Error", "ratelimited")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(hugeJSON))
		}))
		defer srv.Close()

		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		var he *HTTPError
		require.ErrorAs(t, err, &he)
		assert.Equal(t, 1, calls)
		assert.LessOrEqual(t, len(he.Body), maxHTTPErrorBodyBytes)
	})

	t.Run("partial body read error does not retry POST", func(t *testing.T) {
		calls := 0
		c, err := New("http://example.invalid/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Status:     "429 Too Many Requests",
				Header: http.Header{
					"Content-Type": {"application/json"},
					http.CanonicalHeaderKey("MediaWiki-API-Error"): {"ratelimited"},
					"Retry-After": {"1"},
				},
				Body:    io.NopCloser(&partialErrReader{data: []byte(`{"error":{"code":"ratelimited"`), err: io.ErrUnexpectedEOF}),
				Request: r,
			}, nil
		})
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		var he *HTTPError
		require.ErrorAs(t, err, &he)
		assert.False(t, he.mwRateLimited)
		assert.Equal(t, 1, calls)
	})
}

type partialErrReader struct {
	data []byte
	sent bool
	err  error
}

func (r *partialErrReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, r.data)
		return n, r.err
	}
	return 0, r.err
}

func TestHTTPErrorFormatting429(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	mkResp := func(status int, contentType, body, retryAfter string) *http.Response {
		h := http.Header{}
		if contentType != "" {
			h.Set("Content-Type", contentType)
		}
		if retryAfter != "" {
			h.Set("Retry-After", retryAfter)
		}
		return &http.Response{
			StatusCode: status,
			Status:     strconv.Itoa(status) + " " + http.StatusText(status),
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}

	e := newHTTPErrorAt(mkResp(429, "application/json", `{"error":{"code":"ratelimited","info":"slow down"}}`, "10"), now)
	assert.Equal(t, 10*time.Second, e.RetryAfter)
	assert.Equal(t, `MediaWiki returned 429 Too Many Requests: {"error":{"code":"ratelimited","info":"slow down"}} (rate limited; retry after 10s)`, e.Error())

	e = newHTTPErrorAt(mkResp(429, "text/plain", "", "10"), now)
	assert.Equal(t, `MediaWiki returned 429 Too Many Requests (rate limited; retry after 10s)`, e.Error())

	e = newHTTPErrorAt(mkResp(429, "text/html", "<html>429</html>", ""), now)
	assert.Equal(t, "HTML error page", e.Body)
	assert.Equal(t, 1, strings.Count(e.Error(), "rate limited"))
	assert.Equal(t, `MediaWiki returned 429 Too Many Requests: HTML error page (rate limited; wait a moment and try again)`, e.Error())

	// Regression checks for non-429 HTML errors.
	e = newHTTPErrorAt(mkResp(413, "text/html", "<html>413</html>", ""), now)
	assert.Contains(t, e.Error(), "limits the size")
	e = newHTTPErrorAt(mkResp(500, "text/html", "<html>500</html>", ""), now)
	assert.Contains(t, e.Error(), "blocking this client")
}

func TestRateLimitLibraryDefaultIsZero(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	c, err := New(srv.URL + "/w/api.php")
	require.NoError(t, err)
	_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}})
	var he *HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, http.StatusTooManyRequests, he.StatusCode)
	assert.Equal(t, 1, calls)
}

func TestRateLimitRetriesSuccessAndNotice(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls <= 2 {
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"ratelimited"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":1,"name":"Alice"}}}`))
	}))
	defer srv.Close()

	var waits []time.Duration
	var codes []int
	var attempts []int
	var maxs []int
	c, err := New(srv.URL+"/w/api.php",
		WithRateLimitRetries(3),
		OnRateLimit(func(statusCode int, wait time.Duration, attempt, maxRetries int) {
			codes = append(codes, statusCode)
			attempts = append(attempts, attempt)
			maxs = append(maxs, maxRetries)
		}),
	)
	require.NoError(t, err)
	c.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }

	u, err := c.User(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Alice", u.Name)
	assert.Equal(t, 3, calls)
	assert.Equal(t, []time.Duration{10 * time.Second, 10 * time.Second}, waits)
	assert.Equal(t, []int{429, 429}, codes)
	assert.Equal(t, []int{1, 2}, attempts)
	assert.Equal(t, []int{3, 3}, maxs)
}

func TestRateLimitSharedCounterAcross200And429(t *testing.T) {
	seq := []string{"200rl", "429rl", "200rl", "ok"}
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := seq[i]
		i++
		w.Header().Set("Content-Type", "application/json")
		switch step {
		case "200rl":
			w.Header().Set("MediaWiki-API-Error", "ratelimited")
			_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow down"}}`))
		case "429rl":
			w.Header().Set("MediaWiki-API-Error", "ratelimited")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow down"}}`))
		case "ok":
			_, _ = w.Write([]byte(`{"edit":{"result":"Success"}}`))
		}
	}))
	defer srv.Close()

	var waits []time.Duration
	var codes []int
	c, err := New(srv.URL+"/w/api.php",
		WithRateLimitRetries(3),
		OnRateLimit(func(statusCode int, wait time.Duration, _, _ int) {
			codes = append(codes, statusCode)
		}),
	)
	require.NoError(t, err)
	c.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }

	body, err := c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
	require.NoError(t, err)
	assert.Contains(t, string(body), "Success")
	assert.Equal(t, 4, i)
	assert.Equal(t, []int{200, 429, 200}, codes)
	assert.Equal(t, []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}, waits)
}

func TestRateLimitMixed200And429ExhaustedAndMaxlagIndependent(t *testing.T) {
	t.Run("exhausts shared retry budget", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("MediaWiki-API-Error", "ratelimited")
			if calls%2 == 0 {
				w.WriteHeader(http.StatusTooManyRequests)
			}
			_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
		}))
		defer srv.Close()

		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		var he *HTTPError
		require.ErrorAs(t, err, &he)
		assert.Equal(t, http.StatusTooManyRequests, he.StatusCode)
		assert.Equal(t, 4, calls)
	})

	t.Run("independent from maxlag", func(t *testing.T) {
		seq := []string{"200rl", "maxlag", "429", "maxlag", "ok"}
		i := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			step := seq[i]
			i++
			switch step {
			case "200rl":
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "2")
				_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
			case "429":
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
			case "maxlag":
				w.Header().Set("Retry-After", "1")
				w.Header().Set("X-Database-Lag", "6")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"error":{"code":"maxlag","info":"lag"}}`))
			case "ok":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":1,"name":"Bob"}}}`))
			}
		}))
		defer srv.Close()

		var rlWaits, lagWaits []time.Duration
		c, err := New(srv.URL+"/w/api.php",
			WithRateLimitRetries(2),
			OnRateLimit(func(_ int, w time.Duration, _, _ int) { rlWaits = append(rlWaits, w) }),
			OnMaxlag(func(w time.Duration, _ string) { lagWaits = append(lagWaits, w) }),
		)
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }

		u, err := c.User(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "Bob", u.Name)
		assert.Equal(t, 5, i)
		assert.Equal(t, []time.Duration{2 * time.Second, 2 * time.Second}, rlWaits)
		assert.Equal(t, []time.Duration{1 * time.Second, 1 * time.Second}, lagWaits)
	})
}

func TestRateLimitWaitCapBoundaryAndZeroBackoff(t *testing.T) {
	for _, tc := range []struct {
		name      string
		header    string
		wantCalls int
		wantWait  []time.Duration
		wantErr   bool
	}{
		{"60s allowed", "60", 2, []time.Duration{60 * time.Second}, false},
		{"61s rejected immediately", "61", 1, nil, true},
		{"0 uses backoff", "0", 2, []time.Duration{5 * time.Second}, false},
		{"overflow rejected immediately", "999999999999999999", 1, nil, true},
		{"overflow beyond int64 rejected immediately", "999999999999999999999999999999", 1, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					w.Header().Set("Retry-After", tc.header)
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()

			var waits []time.Duration
			c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
			require.NoError(t, err)
			c.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }

			_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}})
			if tc.wantErr {
				var he *HTTPError
				require.ErrorAs(t, err, &he)
				assert.Equal(t, http.StatusTooManyRequests, he.StatusCode)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantCalls, calls)
			assert.Equal(t, tc.wantWait, waits)
		})
	}
}

func TestRateLimitBackoffSequenceAndCancel(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	var waits []time.Duration
	c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(100))
	require.NoError(t, err)
	c.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(waits) == 7 {
			return context.Canceled
		}
		return nil
	}

	_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []time.Duration{
		5 * time.Second,
		10 * time.Second,
		20 * time.Second,
		40 * time.Second,
		60 * time.Second,
		60 * time.Second,
		60 * time.Second,
	}, waits)
}

func TestRateLimitPostPolicies(t *testing.T) {
	t.Run("default skips generic 429 POST", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		assert.Error(t, err)
		assert.Equal(t, 1, calls)
	})

	t.Run("default retries HTTP 200 ratelimited POST", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			if calls == 1 {
				w.Header().Set("MediaWiki-API-Error", "ratelimited")
				_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"edit":{"result":"Success"}}`))
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		body, err := c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		require.NoError(t, err)
		assert.Contains(t, string(body), "Success")
		assert.Equal(t, 2, calls)
	})

	t.Run("default retries HTTP 429 with MediaWiki-API-Error header", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("MediaWiki-API-Error", "ratelimited")
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(`{"edit":{"result":"Success"}}`))
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		body, err := c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		require.NoError(t, err)
		assert.Contains(t, string(body), "Success")
		assert.Equal(t, 2, calls)
	})

	t.Run("default retries HTTP 429 with JSON ratelimited code", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"edit":{"result":"Success"}}`))
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		body, err := c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		require.NoError(t, err)
		assert.Contains(t, string(body), "Success")
		assert.Equal(t, 2, calls)
	})

	t.Run("composite error with other code does not retry", func(t *testing.T) {
		for _, status := range []int{http.StatusOK, http.StatusTooManyRequests} {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("MediaWiki-API-Error", "ratelimited")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"errors":[{"code":"ratelimited"},{"code":"editconflict"}]}`))
			}))
			c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
			require.NoError(t, err)
			c.sleep = func(context.Context, time.Duration) error { return nil }
			_, _ = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
			srv.Close()
			assert.Equal(t, 1, calls, "status %d composite error must not retry", status)
		}
	})

	t.Run("MediaWiki ratelimited checked per response", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("MediaWiki-API-Error", "ratelimited")
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			// Second 429 is a generic 429: must stop immediately on POST.
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		_, err = c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		var he *HTTPError
		require.ErrorAs(t, err, &he)
		assert.Equal(t, 2, calls)
	})

	t.Run("explicit write retries enabled for generic 429", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(`{"edit":{"result":"Success"}}`))
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3), WithRateLimitRetryWrites(true))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		body, err := c.Raw(context.Background(), http.MethodPost, url.Values{"action": {"edit"}})
		require.NoError(t, err)
		assert.Contains(t, string(body), "Success")
		assert.Equal(t, 2, calls)
	})

	t.Run("generic non-POST REST write methods require explicit write retries", func(t *testing.T) {
		for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
			t.Run(method, func(t *testing.T) {
				calls := 0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(http.StatusTooManyRequests)
				}))
				defer srv.Close()

				c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
				require.NoError(t, err)
				c.sleep = func(context.Context, time.Duration) error { return nil }
				_, err = c.REST(context.Background(), method, "/v1/page/Test", nil, nil, "")
				require.NoError(t, err)
				assert.Equal(t, 1, calls)

				calls = 0
				c, err = New(srv.URL+"/w/api.php", WithRateLimitRetries(3), WithRateLimitRetryWrites(true))
				require.NoError(t, err)
				c.sleep = func(context.Context, time.Duration) error { return nil }
				_, err = c.REST(context.Background(), method, "/v1/page/Test", nil, nil, "")
				require.NoError(t, err)
				assert.Equal(t, 4, calls)
			})
		}
	})
}

type trackCloseBody struct {
	io.Reader
	closed bool
}

func (b *trackCloseBody) Close() error {
	b.closed = true
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRESTAndFetchClose429BodyBeforeSleep(t *testing.T) {
	for _, kind := range []string{"REST", "Fetch"} {
		t.Run(kind, func(t *testing.T) {
			var firstBody *trackCloseBody
			closedBeforeSleep := false
			calls := 0
			c, err := New("http://example.invalid/w/api.php", WithRateLimitRetries(1))
			require.NoError(t, err)
			c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					firstBody = &trackCloseBody{Reader: strings.NewReader("too many")}
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Status:     "429 Too Many Requests",
						Header:     http.Header{"Retry-After": {"1"}},
						Body:       firstBody,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				}, nil
			})
			c.sleep = func(context.Context, time.Duration) error {
				closedBeforeSleep = firstBody != nil && firstBody.closed
				return nil
			}
			if kind == "REST" {
				resp, err := c.REST(context.Background(), http.MethodGet, "/v1/page/Main", nil, nil, "")
				require.NoError(t, err)
				assert.Equal(t, `{"ok":true}`, string(resp.Body))
			} else {
				var buf bytes.Buffer
				_, err := c.Fetch(context.Background(), "http://example.invalid/file.bin", &buf)
				require.NoError(t, err)
				assert.Equal(t, `{"ok":true}`, buf.String())
			}
			assert.True(t, closedBeforeSleep, "%s must close 429 response body before sleeping", kind)
		})
	}
}

func TestRESTFetchAndUploadRateLimitRetries(t *testing.T) {
	t.Run("REST retries and returns only final body", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("Retry-After", "1")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"intermediate"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		resp, err := c.REST(context.Background(), http.MethodGet, "/v1/page/Main", nil, nil, "")
		require.NoError(t, err)
		assert.Equal(t, 200, resp.StatusCode)
		assert.Equal(t, `{"ok":true}`, string(resp.Body))
		assert.Equal(t, 2, calls)
	})

	t.Run("Fetch retries before writing", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte("slow down"))
				return
			}
			_, _ = w.Write([]byte("file-bytes"))
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		var buf bytes.Buffer
		_, err = c.Fetch(context.Background(), srv.URL+"/file.bin", &buf)
		require.NoError(t, err)
		assert.Equal(t, "file-bytes", buf.String())
		assert.Equal(t, 2, calls)
	})

	t.Run("Upload chunk retry on HTTP 200 and 429 ratelimited preserves offset and content", func(t *testing.T) {
		data := []byte(strings.Repeat("0123456789abcdef", 600)) // 9600 bytes
		type seen struct {
			offset  string
			content string
		}
		var chunks []seen
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("action") == "query" || r.FormValue("action") == "query" {
				_, _ = w.Write([]byte(`{"query":{"tokens":{"csrftoken":"t+\\"}}}`))
				return
			}
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
				require.NoError(t, r.ParseMultipartForm(1<<20))
				f, _, err := r.FormFile("chunk")
				require.NoError(t, err)
				b, err := io.ReadAll(f)
				require.NoError(t, err)
				f.Close()
				chunks = append(chunks, seen{offset: r.FormValue("offset"), content: string(b)})
				if len(chunks) == 1 {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("MediaWiki-API-Error", "ratelimited")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
					return
				}
				if len(chunks) == 2 {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"upload":{"result":"Continue","filekey":"fk1"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"upload":{"result":"Success","filename":"Test.bin","imageinfo":{"url":"https://example/Test.bin"}}}`))
		}))
		defer srv.Close()
		c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(3), WithOAuth2Token("tok"))
		require.NoError(t, err)
		c.sleep = func(context.Context, time.Duration) error { return nil }
		res, err := c.Upload(context.Background(), "Test.bin", bytes.NewReader(data), int64(len(data)), UploadOptions{ChunkSize: 5000})
		require.NoError(t, err)
		assert.Equal(t, "Test.bin", res.FileName)
		require.Len(t, chunks, 4)
		assert.Equal(t, "0", chunks[0].offset)
		assert.Equal(t, "0", chunks[1].offset)
		assert.Equal(t, "0", chunks[2].offset)
		assert.Equal(t, chunks[0].content, chunks[2].content)
		assert.Equal(t, "5000", chunks[3].offset)
		assert.Equal(t, string(data), chunks[2].content+chunks[3].content)
	})
}

func TestRateLimitZeroDisablesRetries(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c, err := New(srv.URL+"/w/api.php", WithRateLimitRetries(0))
	require.NoError(t, err)
	_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}})
	var he *HTTPError
	require.ErrorAs(t, err, &he)
	assert.Equal(t, http.StatusTooManyRequests, he.StatusCode)
	assert.Equal(t, 1, calls)
}
