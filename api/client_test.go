package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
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
		c, err := New(srv.URL+"/w/api.php", WithBotPassword("Alice@bot", "secret"), WithBotSession(session), OnBotLogin(func(cookies, _ map[string]string) { saved = cookies }))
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

// A session cookie the wiki set for one path is restored under that path, so a
// redirect to another path of the same host does not carry it.
func TestCookiePaths(t *testing.T) {
	otherCookie := "unset"
	var apiCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		ck, _ := r.Cookie("session")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/w/other":
			otherCookie = ""
			if ck != nil {
				otherCookie = ck.Value
			}
			_, _ = w.Write([]byte(`{}`))
		case r.Form.Get("meta") == "tokens":
			_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
		case r.Form.Get("action") == "login":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "s1", Path: "/w/api.php"})
			http.SetCookie(w, &http.Cookie{Name: "wide", Value: "w1", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "plain", Value: "p1"})
			_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
		case r.Form.Get("redirect") != "":
			http.Redirect(w, r, "/w/other", http.StatusFound)
		default:
			apiCookie = ""
			if ck != nil {
				apiCookie = ck.Value
			}
			_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
		}
	}))
	defer srv.Close()
	api := srv.URL + "/w/api.php"
	var cookies, paths map[string]string
	c, err := New(api, WithBotPassword("Alice@bot", "secret"), OnBotLogin(func(ck, p map[string]string) { cookies, paths = ck, p }))
	require.NoError(t, err)
	_, err = c.CurrentUser(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"session": "s1", "wide": "w1", "plain": "p1"}, cookies)
	assert.Equal(t, map[string]string{"session": "/w/api.php", "wide": "/", "plain": "/w"}, paths)

	c, err = New(api, WithBotPassword("Alice@bot", "secret"), WithBotSession(cookies), WithCookiePaths(paths))
	require.NoError(t, err)
	_, err = c.CurrentUser(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "s1", apiCookie)
	assert.Equal(t, paths, c.CookiePaths())

	_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}, "redirect": {"1"}})
	require.NoError(t, err)
	assert.Empty(t, otherCookie, "the redirect to another path carried the session")
}

// Of cookies of one name with different paths, the one sent with api.php is
// stored with its own path, whatever order the wiki set them in.
func TestCookiePathsSameName(t *testing.T) {
	for _, order := range [][]*http.Cookie{
		{{Name: "session", Value: "api", Path: "/w/api.php"}, {Name: "session", Value: "other", Path: "/w/other"}},
		{{Name: "session", Value: "other", Path: "/w/other"}, {Name: "session", Value: "api", Path: "/w/api.php"}},
		{{Name: "session", Value: "api", Path: "/w/api.php"}, {Name: "session", Value: "wide", Path: "/"}},
		{{Name: "session", Value: "wide", Path: "/"}, {Name: "session", Value: "api", Path: "/w/api.php"}},
	} {
		otherCookie := "unset"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/w/other":
				otherCookie = ""
				if ck, err := r.Cookie("session"); err == nil {
					otherCookie = ck.Value
				}
				_, _ = w.Write([]byte(`{}`))
			case r.Form.Get("meta") == "tokens":
				_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
			case r.Form.Get("action") == "login":
				for _, ck := range order {
					http.SetCookie(w, ck)
				}
				_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
			case r.Form.Get("redirect") != "":
				http.Redirect(w, r, "/w/other", http.StatusFound)
			default:
				_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
			}
		}))
		api := srv.URL + "/w/api.php"
		var cookies, paths map[string]string
		c, err := New(api, WithBotPassword("Alice@bot", "secret"), OnBotLogin(func(ck, p map[string]string) { cookies, paths = ck, p }))
		require.NoError(t, err)
		_, err = c.CurrentUser(context.Background())
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"session": "api"}, cookies, order)
		assert.Equal(t, map[string]string{"session": "/w/api.php"}, paths, order)

		c, err = New(api, WithCookies(cookies), WithCookiePaths(paths))
		require.NoError(t, err)
		_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}, "redirect": {"1"}})
		require.NoError(t, err)
		assert.Empty(t, otherCookie, "the redirect to another path carried the API session")
		srv.Close()
	}
}

// A cookie the wiki deleted gives no path to a live cookie of the same name
// and value: after /w/api.php's copy is deleted, the one of /w is stored and
// still reaches rest.php. Of two live copies, the shorter path is kept.
func TestCookiePathsRemoved(t *testing.T) {
	for name, remove := range map[string]*http.Cookie{
		"max-age": {Name: "session", Value: "x", Path: "/w/api.php", MaxAge: -1},
		"expires": {Name: "session", Value: "x", Path: "/w/api.php", Expires: time.Unix(1, 0)},
		"none":    nil,
	} {
		restCookie := "unset"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/w/rest.php":
				restCookie = ""
				if ck, err := r.Cookie("session"); err == nil {
					restCookie = ck.Value
				}
				_, _ = w.Write([]byte(`{}`))
			case r.Form.Get("meta") == "tokens":
				_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
			case r.Form.Get("action") == "login":
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "x", Path: "/w"})
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "x", Path: "/w/api.php"})
				_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
			case r.Form.Get("redirect") != "":
				http.Redirect(w, r, "/w/rest.php", http.StatusFound)
			default:
				if remove != nil {
					http.SetCookie(w, remove)
				}
				_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
			}
		}))
		api := srv.URL + "/w/api.php"
		c, err := New(api, WithBotPassword("Alice@bot", "secret"))
		require.NoError(t, err)
		_, err = c.CurrentUser(context.Background())
		require.NoError(t, err)
		cookies, paths := c.Cookies(), c.CookiePaths()
		assert.Equal(t, map[string]string{"session": "x"}, cookies, name)
		assert.Equal(t, map[string]string{"session": "/w"}, paths, name)

		c, err = New(api, WithCookies(cookies), WithCookiePaths(paths))
		require.NoError(t, err)
		_, err = c.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}, "redirect": {"1"}})
		require.NoError(t, err)
		assert.Equal(t, "x", restCookie, name)
		srv.Close()
	}
}

func TestCookieExpiry(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, c := range []struct {
		ck      http.Cookie
		expires time.Time
		removed bool
	}{
		{http.Cookie{}, time.Time{}, false},
		{http.Cookie{MaxAge: 60}, now.Add(time.Minute), false},
		{http.Cookie{MaxAge: -1}, time.Time{}, true},
		{http.Cookie{MaxAge: 60, Expires: time.Unix(1, 0)}, now.Add(time.Minute), false},
		{http.Cookie{Expires: time.Unix(2000, 0)}, time.Unix(2000, 0), false},
		{http.Cookie{Expires: time.Unix(1, 0)}, time.Unix(1, 0), true},
	} {
		expires, removed := cookieExpiry(&c.ck, now)
		assert.Equal(t, c.expires, expires, c.ck)
		assert.Equal(t, c.removed, removed, c.ck)
	}
}

// A cookie the jar refuses, such as one for another Domain, gives no path: the
// API's session stays under /w/api.php, and a deletion the jar refuses leaves
// the path of the live cookie.
func TestCookiePathsRejected(t *testing.T) {
	foreign := &http.Cookie{Name: "session", Value: "x", Domain: "other.example", Path: "/"}
	apiOnly := &http.Cookie{Name: "session", Value: "x", Path: "/w/api.php"}
	for _, c := range []struct {
		name          string
		login, later  []*http.Cookie
		path          string
		otherHasValue bool
	}{
		{"foreign after", []*http.Cookie{apiOnly, foreign}, nil, "/w/api.php", false},
		{"foreign before", []*http.Cookie{foreign, apiOnly}, nil, "/w/api.php", false},
		{"foreign deletion", []*http.Cookie{{Name: "session", Value: "x", Path: "/w"}},
			[]*http.Cookie{{Name: "session", Value: "x", Domain: "other.example", Path: "/w", MaxAge: -1}}, "/w", true},
	} {
		otherCookie := "unset"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/w/other":
				otherCookie = ""
				if ck, err := r.Cookie("session"); err == nil {
					otherCookie = ck.Value
				}
				_, _ = w.Write([]byte(`{}`))
			case r.Form.Get("meta") == "tokens":
				_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
			case r.Form.Get("action") == "login":
				for _, ck := range c.login {
					http.SetCookie(w, ck)
				}
				_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
			case r.Form.Get("redirect") != "":
				http.Redirect(w, r, "/w/other", http.StatusFound)
			default:
				for _, ck := range c.later {
					http.SetCookie(w, ck)
				}
				_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
			}
		}))
		api := srv.URL + "/w/api.php"
		c0, err := New(api, WithBotPassword("Alice@bot", "secret"))
		require.NoError(t, err)
		_, err = c0.CurrentUser(context.Background())
		require.NoError(t, err)
		cookies, paths := c0.Cookies(), c0.CookiePaths()
		assert.Equal(t, map[string]string{"session": "x"}, cookies, c.name)
		assert.Equal(t, map[string]string{"session": c.path}, paths, c.name)

		c1, err := New(api, WithCookies(cookies), WithCookiePaths(paths))
		require.NoError(t, err)
		_, err = c1.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}, "redirect": {"1"}})
		require.NoError(t, err)
		if c.otherHasValue {
			assert.Equal(t, "x", otherCookie, c.name)
		} else {
			assert.Empty(t, otherCookie, c.name)
		}
		srv.Close()
	}
}

// A deletion of a cookie of another domain leaves the record of the host-only
// cookie of the same name and path, as the jar keeps them apart; a deletion
// for the host itself is the jar's same cookie, and removes it. The wiki is
// wiki.example.com, as the jar treats Domain on an IP address as host-only.
func TestCookiePathsDomain(t *testing.T) {
	for _, c := range []struct {
		name    string
		delete  *http.Cookie
		cookies map[string]string
		paths   map[string]string
	}{
		{"parent domain", &http.Cookie{Name: "session", Value: "x", Domain: "example.com", Path: "/w/api.php", MaxAge: -1},
			map[string]string{"session": "x"}, map[string]string{"session": "/w/api.php"}},
		{"own host", &http.Cookie{Name: "session", Value: "x", Domain: ".Wiki.Example.com", Path: "/w/api.php", MaxAge: -1},
			map[string]string{}, map[string]string{}},
	} {
		otherCookie := "unset"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/w/other":
				otherCookie = ""
				if ck, err := r.Cookie("session"); err == nil {
					otherCookie = ck.Value
				}
				_, _ = w.Write([]byte(`{}`))
			case r.Form.Get("meta") == "tokens":
				_, _ = w.Write([]byte(`{"query":{"tokens":{"logintoken":"t+\\"}}}`))
			case r.Form.Get("action") == "login":
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "x", Path: "/w/api.php"})
				_, _ = w.Write([]byte(`{"login":{"result":"Success"}}`))
			case r.Form.Get("redirect") != "":
				http.Redirect(w, r, "/w/other", http.StatusFound)
			default:
				http.SetCookie(w, c.delete)
				_, _ = w.Write([]byte(`{"query":{"userinfo":{"id":7,"name":"Alice"}}}`))
			}
		}))
		tr := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}}
		api := "http://wiki.example.com/w/api.php"
		c0, err := New(api, WithBotPassword("Alice@bot", "secret"))
		require.NoError(t, err)
		c0.http.Transport = tr
		_, err = c0.CurrentUser(context.Background())
		require.NoError(t, err)
		cookies, paths := c0.Cookies(), c0.CookiePaths()
		assert.Equal(t, c.cookies, cookies, c.name)
		assert.Equal(t, c.paths, paths, c.name)

		c1, err := New(api, WithCookies(cookies), WithCookiePaths(paths))
		require.NoError(t, err)
		c1.http.Transport = tr
		_, err = c1.Raw(context.Background(), http.MethodGet, url.Values{"action": {"query"}, "redirect": {"1"}})
		require.NoError(t, err)
		assert.Empty(t, otherCookie, c.name)
		srv.Close()
	}
}
