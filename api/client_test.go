package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A wiki that redirects with 307 or 308 must not receive the bot password at
// the redirect target.
func TestPostIsNotRedirected(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect, http.StatusFound} {
		var posts int
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				posts++
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"tokens": map[string]string{"logintoken": "t+\\"}}})
		}))
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/w/api.php?"+r.URL.RawQuery, status)
		}))
		api := source.URL + "/w/api.php"
		c, err := New(api, WithBotPassword("Alice@bot", "secret"))
		require.NoError(t, err)
		_, err = c.CurrentUser(context.Background())
		assert.ErrorContains(t, err, "refusing to follow a redirect of a POST request", status)
		assert.Zero(t, posts, status)
		source.Close()
		target.Close()
	}
}

func TestGetIsRedirected(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"userinfo": map[string]any{"id": 0, "name": "1.2.3.4", "anon": true}}})
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/w/api.php?"+r.URL.RawQuery, http.StatusMovedPermanently)
	}))
	defer source.Close()
	c, err := New(source.URL + "/w/api.php")
	require.NoError(t, err)
	u, err := c.CurrentUser(context.Background())
	require.NoError(t, err)
	assert.True(t, u.Anon)
	assert.Equal(t, target.URL+"/w/api.php", c.Resolved)
}

// A client names itself: the library's User-Agent by default, the caller's
// with WithUserAgent.
func TestUserAgent(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":0,"name":"1.2.3.4","anon":true}}}`))
	}))
	defer srv.Close()
	for _, opts := range [][]Option{nil, {WithUserAgent("mytool/1.0 (me@example.org)")}} {
		c, err := New(srv.URL+"/w/api.php", opts...)
		require.NoError(t, err)
		_, err = c.CurrentUser(context.Background())
		require.NoError(t, err)
	}
	assert.Equal(t, []string{DefaultUserAgent, "mytool/1.0 (me@example.org)"}, got)
}

// WithCookies sends the session cookies of a password login.
func TestWithCookies(t *testing.T) {
	var cookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ck, err := r.Cookie("session"); err == nil {
			cookie = ck.Value
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL+"/w/api.php", WithCookies(map[string]string{"session": "abc"}))
	require.NoError(t, err)
	_, err = c.User(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "abc", cookie)
}

// A request ends when its context does, such as at Ctrl-C or a deadline.
func TestContextCancels(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)
	c, err := New(srv.URL + "/w/api.php")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = c.CurrentUser(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)

	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	_, err = c.SiteInfo(ctx)
	assert.ErrorIs(t, err, context.Canceled)
}

// WithBotSession uses the stored session of a bot password while the wiki
// accepts it; a session it has ended is dropped and replaced by a new login,
// whose cookies OnBotLogin hears of.
func TestWithBotSession(t *testing.T) {
	var logins int
	var loginCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		ck, _ := r.Cookie("session")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Form.Get("meta") == "tokens":
			_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
		case r.Form.Get("action") == "login":
			logins++
			if ck != nil {
				loginCookie = ck.Value
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "new", Path: "/"})
			_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
		case ck != nil && (ck.Value == "live" || ck.Value == "new"):
			_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
		default:
			_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":0,"name":"1.2.3.4","anon":true}}}`))
		}
	}))
	defer srv.Close()
	run := func(session map[string]string) (map[string]string, *UserInfo) {
		var saved map[string]string
		c, err := New(srv.URL+"/w/api.php", WithBotPassword("Alice@bot", "secret"), WithBotSession(session), OnBotLogin(func(cookies map[string]string) { saved = cookies }))
		require.NoError(t, err)
		u, err := c.CurrentUser(context.Background())
		require.NoError(t, err)
		return saved, u
	}

	saved, u := run(map[string]string{"session": "live"})
	assert.Equal(t, "Alice", u.Name)
	assert.Zero(t, logins)
	assert.Nil(t, saved)

	saved, u = run(map[string]string{"session": "ended"})
	assert.Equal(t, "Alice", u.Name)
	assert.Equal(t, 1, logins)
	assert.Empty(t, loginCookie, "the ended session is not sent with the login")
	assert.Equal(t, map[string]string{"session": "new"}, saved)

	saved, _ = run(nil)
	assert.Equal(t, 2, logins)
	assert.Equal(t, map[string]string{"session": "new"}, saved)
}

// Restored session cookies of an HTTPS API are never sent over plain HTTP,
// such as after a redirect to an http:// URL of the same host. The wiki is
// example.com, which the test servers' certificate names: the jar treats a
// loopback address as secure, so 127.0.0.1 would not show the difference.
func TestWithCookiesSecure(t *testing.T) {
	plainCookie := "unset"
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainCookie = ""
		if ck, err := r.Cookie("session"); err == nil {
			plainCookie = ck.Value
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":0,"name":"1.2.3.4","anon":true}}}`))
	}))
	defer plain.Close()
	var tlsCookie string
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ck, err := r.Cookie("session"); err == nil {
			tlsCookie = ck.Value
		}
		if r.URL.Query().Get("redirect") != "" {
			http.Redirect(w, r, "http://example.com/w/api.php?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
	}))
	defer secure.Close()
	tr := secure.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		target := plain.Listener.Addr().String()
		if strings.HasSuffix(addr, ":443") {
			target = secure.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}
	c, err := New("https://example.com/w/api.php", WithCookies(map[string]string{"session": "abc"}))
	require.NoError(t, err)
	c.http.Transport = tr
	_, err = c.CurrentUser(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "abc", tlsCookie)

	_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}, "meta": {"userinfo"}, "redirect": {"1"}})
	require.NoError(t, err)
	assert.Empty(t, plainCookie, "the redirect reached plain HTTP without the cookie")
}

// Stored bot session cookies go only with requests to the API's own URL: the
// same scheme, host, port and path, whatever the query.
func TestAPIJar(t *testing.T) {
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	api, _ := url.Parse("https://wiki.example/w/api.php")
	j := &apiJar{CookieJar: jar, api: api, cookies: map[string]string{"session": "x"}}
	for raw, want := range map[string]bool{
		"https://wiki.example/w/api.php":                     true,
		"https://WIKI.example/w/api.php?action=query&meta=x": true,
		"http://wiki.example/w/api.php":                      false,
		"https://wiki.example:8443/w/api.php":                false,
		"https://other.example/w/api.php":                    false,
		"https://wiki.example/w/rest.php/v1/page/Main":       false,
		"https://wiki.example/w/other":                       false,
		"https://wiki.example/w/api.php/extra":               false,
		"https://wiki.example/images/a/ab/Example.jpg":       false,
	} {
		u, _ := url.Parse(raw)
		got := j.Cookies(u)
		if want {
			assert.Equal(t, []*http.Cookie{{Name: "session", Value: "x"}}, got, raw)
		} else {
			assert.Empty(t, got, raw)
		}
	}
	// A cookie the wiki has set since replaces the stored one.
	jar.SetCookies(api, []*http.Cookie{{Name: "session", Value: "y", Path: "/"}})
	assert.Equal(t, []*http.Cookie{{Name: "session", Value: "y"}}, j.Cookies(api))
}

// A redirect from api.php elsewhere does not carry the stored session; a
// request to rest.php or a file logs in first, and later requests use the new
// session.
func TestBotSessionScope(t *testing.T) {
	var logins int
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		value := ""
		if ck, err := r.Cookie("session"); err == nil {
			value = ck.Value
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path != "/w/api.php":
			seen[r.URL.Path] = value
			_, _ = w.Write([]byte(`{}`))
		case r.Form.Get("meta") == "tokens":
			_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
		case r.Form.Get("action") == "login":
			logins++
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "new", Path: "/"})
			_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
		case r.Form.Get("redirect") != "":
			http.Redirect(w, r, r.Form.Get("redirect"), http.StatusFound)
		default:
			seen["api"] = value
			if value == "" {
				_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":0,"name":"1.2.3.4","anon":true}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	var saved map[string]string
	c, err := New(srv.URL+"/w/api.php", WithBotPassword("Alice@bot", "secret"), WithBotSession(map[string]string{"session": "old"}), OnBotLogin(func(ck map[string]string) { saved = ck }))
	require.NoError(t, err)

	u, err := c.CurrentUser(ctx)
	require.NoError(t, err)
	assert.Equal(t, "Alice", u.Name)
	assert.Equal(t, "old", seen["api"])
	assert.Zero(t, logins)

	_, err = c.Raw(ctx, http.MethodGet, url.Values{"action": {"query"}, "redirect": {"/w/other"}})
	require.NoError(t, err)
	assert.Equal(t, "", seen["/w/other"], "the redirect carried the stored session")
	assert.Zero(t, logins)

	_, err = c.REST(ctx, http.MethodGet, "/v1/page/Main", nil, nil, "")
	require.NoError(t, err)
	assert.Equal(t, 1, logins)
	assert.Equal(t, "new", seen["/w/rest.php/v1/page/Main"])
	assert.Equal(t, map[string]string{"session": "new"}, saved)

	var b strings.Builder
	_, err = c.Fetch(ctx, srv.URL+"/images/a.png", &b)
	require.NoError(t, err)
	assert.Equal(t, "new", seen["/images/a.png"])
	_, err = c.CurrentUser(ctx)
	require.NoError(t, err)
	assert.Equal(t, "new", seen["api"])
	assert.Equal(t, 1, logins)

	// A file first, with a stored session: one login, no check of the old one.
	logins, seen = 0, map[string]string{}
	c, err = New(srv.URL+"/w/api.php", WithBotPassword("Alice@bot", "secret"), WithBotSession(map[string]string{"session": "old"}))
	require.NoError(t, err)
	_, err = c.Fetch(ctx, srv.URL+"/images/a.png", &b)
	require.NoError(t, err)
	assert.Equal(t, 1, logins)
	assert.Equal(t, "new", seen["/images/a.png"])
	_, seenAPI := seen["api"]
	assert.False(t, seenAPI)
}

// A stored bot session of an HTTPS API does not follow a redirect to plain
// HTTP on the same host and path. example.com is the name the test servers'
// certificate carries.
func TestBotSessionNotOverHTTP(t *testing.T) {
	plainCookie := "unset"
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainCookie = ""
		if ck, err := r.Cookie("session"); err == nil {
			plainCookie = ck.Value
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("redirect") != "" {
			http.Redirect(w, r, "http://example.com/w/api.php?action=query", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
	}))
	defer secure.Close()
	tr := secure.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		target := plain.Listener.Addr().String()
		if strings.HasSuffix(addr, ":443") {
			target = secure.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}
	c, err := New("https://example.com/w/api.php", WithBotPassword("Alice@bot", "secret"), WithBotSession(map[string]string{"session": "abc"}))
	require.NoError(t, err)
	c.http.Transport = tr
	_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}, "redirect": {"1"}})
	require.NoError(t, err)
	assert.Empty(t, plainCookie)
}

// A wiki that deletes the stored session cookie, in the answer to the check
// or later, ends the stored session even while it answers as logged in: the
// deleted value is not sent again, and the client logs in before the next
// request. A deletion that does not reach api.php, such as under another
// path, leaves the stored session in use.
func TestBotSessionDeleted(t *testing.T) {
	for _, c := range []struct {
		name     string
		deleteAt int
		path     string
		want     []string
		logins   int
	}{
		{"check", 1, "/", []string{"old", "new", "new", "new"}, 1},
		{"later", 2, "/", []string{"old", "old", "new", "new"}, 1},
		{"api path", 1, "/w/api.php", []string{"old", "new", "new", "new"}, 1},
		{"other path at check", 1, "/legacy", []string{"old", "old", "old", "old"}, 0},
		{"other path later", 2, "/legacy", []string{"old", "old", "old", "old"}, 0},
	} {
		var logins, apiRequests int
		var sent []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			value := ""
			if ck, err := r.Cookie("session"); err == nil {
				value = ck.Value
			}
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Form.Get("meta") == "tokens":
				_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
			case r.Form.Get("action") == "login":
				logins++
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "new", Path: "/"})
				_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
			default:
				apiRequests++
				sent = append(sent, value)
				if value == "old" && apiRequests == c.deleteAt {
					http.SetCookie(w, &http.Cookie{Name: "session", Value: "", Path: c.path, MaxAge: -1})
				}
				_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
			}
		}))
		var saved map[string]string
		cl, err := New(srv.URL+"/w/api.php", WithBotPassword("Alice@bot", "secret"), WithBotSession(map[string]string{"session": "old"}), OnBotLogin(func(ck map[string]string) { saved = ck }))
		require.NoError(t, err)
		for range 3 {
			_, err = cl.CurrentUser(context.Background())
			require.NoError(t, err)
		}
		assert.Equal(t, c.want, sent, c.name)
		assert.Equal(t, c.logins, logins, c.name)
		if c.logins > 0 {
			assert.Equal(t, map[string]string{"session": "new"}, saved, c.name)
		} else {
			assert.Nil(t, saved, c.name)
		}
		srv.Close()
	}
}
