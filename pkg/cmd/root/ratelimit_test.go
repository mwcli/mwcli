package root

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mwcli/mwcli/internal/apicache"
	"github.com/mwcli/mwcli/internal/config"
	"github.com/mwcli/mwcli/pkg/cmdutil"
	"github.com/mwcli/mwcli/pkg/iostreams"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runWithFactory(t *testing.T, f *cmdutil.Factory, args ...string) (*bytes.Buffer, *bytes.Buffer, error) {
	t.Helper()
	var out, errBuf bytes.Buffer
	f.IOStreams = &iostreams.IOStreams{In: strings.NewReader(""), Out: &out, ErrOut: &errBuf}
	cmd := NewCmdRoot(f)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return &out, &errBuf, err
}

func testFactory(t *testing.T, apiURL string, acc *config.Account) (*cmdutil.Factory, *config.Config) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.LoadDir(dir)
	require.NoError(t, err)
	cfg.Context = "testwiki"
	cfg.Farms = append(cfg.Farms, &config.Farm{
		Name:  "testwiki",
		Sites: []config.FarmSite{{Host: "testwiki.example", API: apiURL}},
	})
	if acc != nil {
		acc.InsecureStorage = true
		cfg.Login("testwiki", "Alice", acc)
	}
	require.NoError(t, cfg.Save())
	t.Setenv("MW_CACHE_DIR", t.TempDir())
	cache := apicache.Load()
	f := &cmdutil.Factory{
		Config: func() (*config.Config, error) { return cfg, nil },
		Cache:  func() *apicache.Cache { return cache },
		Retry:  cmdutil.DefaultRetry,
	}
	return f, cfg
}

func TestRetryFlagHelpAndNegative(t *testing.T) {
	f, _ := testFactory(t, "http://127.0.0.1:1/w/api.php", nil)
	out, _, err := runWithFactory(t, f, "page", "edit", "--help")
	require.NoError(t, err)
	assert.Contains(t, out.String(), "--retry int")
	assert.Contains(t, out.String(), "generic HTTP 429 write requests")

	_, _, err = runWithFactory(t, f, "page", "view", "Main", "--retry", "-1")
	require.Error(t, err)
	assert.Equal(t, 2, cmdutil.ExitCode(err))
}

func TestCLI429RetryPageView(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n <= 2 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"ratelimited"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":{"pages":[{"pageid":1,"ns":0,"title":"Main Page","revisions":[{"revid":1,"slots":{"main":{"content":"hello"}}}]}]}}`))
	}))
	defer srv.Close()

	f, _ := testFactory(t, srv.URL+"/w/api.php", nil)
	out, errBuf, err := runWithFactory(t, f, "page", "view", "Main Page")
	require.NoError(t, err)
	assert.Contains(t, out.String(), "hello")
	assert.Equal(t, int32(3), calls.Load())
	assert.Contains(t, errBuf.String(), "HTTP 429: rate limited. Retrying in 1s (1/3)...")
	assert.Contains(t, errBuf.String(), "HTTP 429: rate limited. Retrying in 1s (2/3)...")
}

func TestCLI429PostPolicies(t *testing.T) {
	newEditServer := func(mode string, succeedOn int32) (*httptest.Server, *atomic.Int32) {
		var edits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			if r.Form.Get("action") == "query" {
				w.Header().Set("Content-Type", "application/json")
				if r.Form.Get("meta") == "tokens" {
					_, _ = w.Write([]byte(`{"query":{"tokens":{"csrftoken":"tok+\\"}}}`))
					return
				}
				_, _ = w.Write([]byte(`{"query":{"pages":[{"pageid":1,"ns":0,"title":"Sand","lastrevid":10}]}}`))
				return
			}
			n := edits.Add(1)
			if n < succeedOn {
				w.Header().Set("Retry-After", "1")
				switch mode {
				case "mw429":
					w.Header().Set("MediaWiki-API-Error", "ratelimited")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
				case "mw200":
					w.Header().Set("MediaWiki-API-Error", "ratelimited")
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"error":{"code":"ratelimited","info":"slow"}}`))
				default:
					w.WriteHeader(http.StatusTooManyRequests)
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"edit":{"result":"Success","title":"Sand","newrevid":11}}`))
		}))
		t.Cleanup(srv.Close)
		return srv, &edits
	}

	tok := &config.Account{Auth: config.AuthOAuth2, OAuthToken: "t"}

	t.Run("default skips generic 429 POST", func(t *testing.T) {
		srv, edits := newEditServer("generic429", 2)
		f, _ := testFactory(t, srv.URL+"/w/api.php", tok)
		_, _, err := runWithFactory(t, f, "page", "edit", "Sand", "--text", "hi")
		require.Error(t, err)
		assert.Equal(t, 1, cmdutil.ExitCode(err))
		assert.Equal(t, int32(1), edits.Load())
	})

	t.Run("default retries POST on MediaWiki 429 ratelimited", func(t *testing.T) {
		srv, edits := newEditServer("mw429", 2)
		f, _ := testFactory(t, srv.URL+"/w/api.php", tok)
		_, errBuf, err := runWithFactory(t, f, "page", "edit", "Sand", "--text", "hi")
		require.NoError(t, err)
		assert.Equal(t, int32(2), edits.Load())
		assert.Contains(t, errBuf.String(), "HTTP 429: rate limited. Retrying in 1s (1/3)...")
	})

	t.Run("default retries POST on MediaWiki HTTP 200 ratelimited", func(t *testing.T) {
		srv, edits := newEditServer("mw200", 2)
		f, _ := testFactory(t, srv.URL+"/w/api.php", tok)
		_, errBuf, err := runWithFactory(t, f, "page", "edit", "Sand", "--text", "hi")
		require.NoError(t, err)
		assert.Equal(t, int32(2), edits.Load())
		assert.Contains(t, errBuf.String(), "MediaWiki API rate limited. Retrying in 1s (1/3)...")
	})

	t.Run("explicit --retry 3 retries generic 429 POST", func(t *testing.T) {
		srv, edits := newEditServer("generic429", 2)
		f, _ := testFactory(t, srv.URL+"/w/api.php", tok)
		_, _, err := runWithFactory(t, f, "page", "edit", "Sand", "--text", "hi", "--retry", "3")
		require.NoError(t, err)
		assert.Equal(t, int32(2), edits.Load())
	})
}

func TestCLI429RESTAndHintCachePreservation(t *testing.T) {
	t.Run("REST retry prints only final body with --jq", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"intermediate"}`))
				return
			}
			_, _ = w.Write([]byte(`{"latest":{"id":42}}`))
		}))
		defer srv.Close()

		f, _ := testFactory(t, srv.URL+"/w/api.php", nil)
		out, errBuf, err := runWithFactory(t, f, "api", "/v1/page/Main/bare", "--jq", ".latest.id")
		require.NoError(t, err)
		assert.Equal(t, "42\n", out.String())
		assert.NotContains(t, out.String(), "intermediate")
		assert.Contains(t, errBuf.String(), "HTTP 429: rate limited. Retrying in 1s (1/3)...")
	})

	t.Run("REST final 429 preserves stdout body and reports rate limit error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"too fast"}`))
		}))
		defer srv.Close()

		f, _ := testFactory(t, srv.URL+"/w/api.php", nil)
		out, _, err := runWithFactory(t, f, "api", "/v1/page/Main/bare", "--retry", "0")
		require.Error(t, err)
		assert.Equal(t, 1, cmdutil.ExitCode(err))
		assert.Equal(t, `{"error":"too fast"}`+"\n", out.String())
		assert.Contains(t, err.Error(), "rate limited; retry after 10s")
	})

	t.Run("unregistered wiki 429 keeps API cache without URL hint", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		u, err := url.Parse(srv.URL)
		require.NoError(t, err)
		dir := t.TempDir()
		cfg, err := config.LoadDir(dir)
		require.NoError(t, err)
		t.Setenv("MW_CACHE_DIR", t.TempDir())
		cache := apicache.Load()
		require.NoError(t, cache.Put(u.Host, &config.Site{API: srv.URL + "/w/api.php"}))
		f := &cmdutil.Factory{
			Config: func() (*config.Config, error) { return cfg, nil },
			Cache:  func() *apicache.Cache { return cache },
			Retry:  0,
		}
		_, _, err = runWithFactory(t, f, "api", "--wiki", u.Host, "--retry", "0", "action=query")
		require.Error(t, err)
		hinted := f.Hint(err)
		assert.NotContains(t, hinted.Error(), "forgotten it")
		_, _, ok := cache.Get(u.Host)
		assert.True(t, ok, "429 must not delete cached API entry")
	})

	t.Run("REST 404 on unregistered wiki keeps existing cache behavior", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}))
		defer srv.Close()

		u, err := url.Parse(srv.URL)
		require.NoError(t, err)
		cfg, err := config.LoadDir(t.TempDir())
		require.NoError(t, err)
		t.Setenv("MW_CACHE_DIR", t.TempDir())
		cache := apicache.Load()
		require.NoError(t, cache.Put(u.Host, &config.Site{API: srv.URL + "/w/api.php"}))
		f := &cmdutil.Factory{
			Config: func() (*config.Config, error) { return cfg, nil },
			Cache:  func() *apicache.Cache { return cache },
		}
		_, _, err = runWithFactory(t, f, "api", "--wiki", u.Host, "/v1/page/Missing")
		require.Error(t, err)
		assert.EqualError(t, err, "MediaWiki returned 404 Not Found")
		hinted := f.Hint(err)
		assert.EqualError(t, hinted, "MediaWiki returned 404 Not Found")
		_, _, ok := cache.Get(u.Host)
		assert.True(t, ok)
	})
}

func TestCLI429AuthStatusAndSessionRenewalRespectRetryZero(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	acc := &config.Account{
		Auth:        config.AuthSession,
		Cookies:     map[string]string{"s": "v"},
		Password:    "pw",
		PasswordAPI: srv.URL + "/w/api.php",
	}
	f, _ := testFactory(t, srv.URL+"/w/api.php", acc)
	out, _, err := runWithFactory(t, f, "auth", "status", "--retry", "0")
	require.Error(t, err)
	assert.Equal(t, 1, cmdutil.ExitCode(err))
	// RenewSessionIfNeeded calls User() once, then status calls User() once; neither retries.
	assert.Equal(t, int32(2), calls.Load())
	assert.Contains(t, out.String(), "rate limited; retry after 10s")
}
