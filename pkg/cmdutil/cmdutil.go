// Package cmdutil holds what commands share: the factory, host resolution and errors.
package cmdutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mwcli/mwcli/api"
	"github.com/mwcli/mwcli/internal/apicache"
	"github.com/mwcli/mwcli/internal/build"
	"github.com/mwcli/mwcli/internal/config"
	"github.com/mwcli/mwcli/internal/discovery"
	"github.com/mwcli/mwcli/internal/sites"
	"github.com/mwcli/mwcli/pkg/iostreams"
	"github.com/spf13/cobra"
	"golang.org/x/oauth2"
)

// Factory provides commands with streams and configuration.
type Factory struct {
	IOStreams *iostreams.IOStreams
	Config    func() (*config.Config, error)
	// Browse opens a URL for --web.
	Browse func(url string) error
	// Find discovers a site: for `mw site add`, a first login, and a host or
	// page URL that was not added, whose result the cache keeps.
	Find func(ctx context.Context, target string) (*config.Site, error)
	// Cache returns the API cache; nil loads it from its directory.
	Cache func() *apicache.Cache
	// Retry is the maximum HTTP 429 retries (--retry); RetryExplicit reports
	// whether --retry was passed on the command line.
	Retry         int
	RetryExplicit bool

	last  *Target
	cache *apicache.Cache
}

// DefaultRetry is the default value of the CLI --retry flag.
const DefaultRetry = 3

// New returns the factory for the running process.
func New() *Factory {
	var cached *config.Config
	f := &Factory{IOStreams: iostreams.System(), Browse: OpenBrowser, Find: discovery.Find, Retry: DefaultRetry}
	f.Config = func() (*config.Config, error) {
		if cached != nil {
			return cached, nil
		}
		c, err := config.Load()
		if err != nil {
			return nil, err
		}
		cached = c
		return c, nil
	}
	return f
}

// TokenEnv is the environment variable whose access token overrides stored credentials.
const TokenEnv = "MW_TOKEN"

// Target is the site a command talks to.
type Target struct {
	// Name is the site name; logins are stored under it.
	Name     string
	LoginKey string
	API      string
	Site     *config.Site
	Kind     sites.Kind
	// Cached is the cache key when the API came from the cache.
	Cached string
}

func (t Target) site() *config.Site {
	if t.Site != nil {
		return t.Site
	}
	return &config.Site{API: t.API}
}

// PageURL returns the URL of an index.php page of the target.
func (t Target) PageURL(title string) string {
	return t.site().PageURL(title)
}

// IndexURL returns the URL of index.php of the target with params.
func (t Target) IndexURL(params url.Values) string {
	return t.site().IndexURL(params)
}

// MainPageURL returns the URL of index.php with no title, which shows the
// main page of the target.
func (t Target) MainPageURL() string {
	return t.site().IndexURL(nil)
}

// SiteName picks the site name: --wiki, MW_WIKI, the default site, en.wikipedia.org.
func SiteName(cfg *config.Config, wiki string) string {
	for _, n := range []string{wiki, os.Getenv("MW_WIKI"), cfg.Context} {
		if n != "" {
			return n
		}
	}
	return config.DefaultSite
}

// Resolve picks the site of --wiki, MW_WIKI, the default site or finally
// en.wikipedia.org: a site name or alias, a host, the URL of a page of the
// wiki, or the URL of its api.php. The api.php of a host or page that was not
// added is found once and kept in the cache.
func (f *Factory) Resolve(ctx context.Context, cfg *config.Config, wiki string) (Target, error) {
	name := strings.TrimSpace(SiteName(cfg, wiki))
	if !IsURL(name) || IsAPIURL(name) {
		r, err := sites.Lookup(cfg, name)
		if err != nil {
			return Target{}, FlagErrorf("%v", err)
		}
		if r.Kind != sites.Unregistered || IsAPIURL(name) {
			return f.target(r, ""), nil
		}
	}
	cache := f.APICache()
	if e, key, ok := cache.Get(name); ok {
		return f.found(cfg, e.Site(), key)
	}
	site, err := f.Find(ctx, name)
	if err != nil {
		return Target{}, fmt.Errorf("could not find the API of %s: %w\ngive the URL of its api.php with --wiki, or add it with `mw site add NAME URL`", name, err)
	}
	if err := cache.Put(name, site); err != nil {
		fmt.Fprintf(f.IOStreams.ErrOut, "warning: could not save %s: %v\n", cache.Path(), err)
	}
	return f.found(cfg, site, "")
}

// found resolves a site discovery found or the cache had.
func (f *Factory) found(cfg *config.Config, site *config.Site, cached string) (Target, error) {
	r, err := sites.ForAPI(cfg, site.API)
	if err != nil {
		return Target{}, FlagErrorf("%v", err)
	}
	if r.Kind == sites.Unregistered {
		r.Site = site
	}
	return f.target(r, cached), nil
}

// APICache returns the cache of APIs found for wikis that were not added.
func (f *Factory) APICache() *apicache.Cache {
	if f.cache == nil {
		if f.Cache != nil {
			f.cache = f.Cache()
		} else {
			f.cache = apicache.Load()
		}
	}
	return f.cache
}

// IsURL reports whether s is a URL rather than a name or host.
func IsURL(s string) bool { return strings.Contains(s, "://") }

// IsAPIURL reports whether s is the URL of an api.php.
func IsAPIURL(s string) bool {
	if !IsURL(s) {
		return false
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	return strings.HasSuffix(s, "/api.php")
}

func (f *Factory) target(r sites.Resolved, cached string) Target {
	t := Target{Name: r.Name, LoginKey: r.LoginKey, API: r.Site.API, Site: r.Site, Kind: r.Kind, Cached: cached}
	f.last = &t
	return t
}

// Hint adds advice to an error of the command when it talked to a site that
// was not added. An API from the cache that no longer answers as MediaWiki is
// forgotten, so that the next run looks for it again.
func (f *Factory) Hint(err error) error {
	if err == nil || f.last == nil || f.last.Kind != sites.Unregistered {
		return err
	}
	t := *f.last
	var he *api.HTTPError
	if errors.As(err, &he) && he.StatusCode == http.StatusTooManyRequests {
		return err
	}
	if !errors.As(err, &he) && !strings.Contains(err.Error(), "decode API response") {
		return err
	}
	if t.Cached != "" {
		if forgot, derr := f.APICache().Delete(t.Cached); derr == nil && forgot {
			return fmt.Errorf("%w\nmw had found the API of %s at %s and has now forgotten it; run the command again to look for it anew", err, t.Cached, t.API)
		}
	}
	return fmt.Errorf("%w\nmw tried %s; check the URL, or add the wiki with `mw site add NAME URL`", err, t.API)
}

// AuthSource says where the credentials of a client came from.
type AuthSource struct {
	User    string
	Account *config.Account
	FromEnv bool
}

// Credentials returns the credentials for t: MW_TOKEN, else the active account.
func Credentials(cfg *config.Config, t Target) (AuthSource, bool) {
	if tok := os.Getenv(TokenEnv); tok != "" {
		return AuthSource{Account: &config.Account{Auth: config.AuthOAuth2, OAuthToken: tok}, FromEnv: true}, true
	}
	user, a, ok := cfg.ActiveAccount(loginKey(t))
	if !ok {
		return AuthSource{}, false
	}
	return AuthSource{User: user, Account: a}, true
}

// Client returns an API client for t, authenticated when credentials exist.
// An ended session of a saved account password is logged in again, asking at
// the factory's prompt for a two-factor code.
func (f *Factory) Client(ctx context.Context, cfg *config.Config, t Target) (*api.Client, bool, error) {
	src, ok := Credentials(cfg, t)
	if ok && !src.FromEnv {
		if err := RefreshOAuth2IfNeeded(ctx, cfg, t, src.Account); err != nil {
			return nil, false, err
		}
		if err := f.RenewSessionIfNeeded(ctx, cfg, t, src.Account); err != nil {
			return nil, false, err
		}
	}
	opts := f.ClientOptions(src.Account)
	// The session of a bot password is kept for one api.php of the farm, the
	// one it was made at, so that the wikis of a farm do not replace it in turn.
	if ok && !src.FromEnv && src.Account.Auth == config.AuthBotPassword && (src.Account.SessionAPI == "" || src.Account.SessionAPI == t.API) {
		opts = append(opts, api.OnBotLogin(func(cookies map[string]string) {
			saveBotSession(cfg, t, src.Account, cookies)
		}))
	}
	c, err := newClient(t.API, src.Account, opts)
	return c, ok, err
}

// saveBotSession stores the session of a bot password login, so that the next
// run uses it instead of logging in again. When another mw command has changed
// config.yml since this one read it, the session is stored only while the
// account there still has the same bot password and no session of another
// api.php of the farm.
func saveBotSession(cfg *config.Config, t Target, account *config.Account, cookies map[string]string) {
	before := *account
	account.Cookies, account.SessionAPI = cookies, t.API
	err := cfg.Save()
	if !errors.Is(err, config.ErrChanged) {
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not save the bot password session for %s: %v; mw will log in again next time\n", t.Name, err)
		}
		return
	}
	err = config.Update(cfg.Dir, func(c *config.Config) error {
		stored := c.Farm(loginKey(t)).Account(account.Username)
		if stored == nil || stored.Auth != before.Auth || stored.BotName != before.BotName || stored.BotPassword != before.BotPassword ||
			(stored.SessionAPI != "" && stored.SessionAPI != t.API) {
			return config.ErrChanged
		}
		stored.Cookies, stored.SessionAPI = account.Cookies, account.SessionAPI
		return nil
	})
	if err != nil && !errors.Is(err, config.ErrChanged) {
		fmt.Fprintf(os.Stderr, "warning: could not save the bot password session for %s: %v; mw will log in again next time\n", t.Name, err)
	}
}

// RefreshOAuth2IfNeeded renews an OAuth 2 token when it expires within one
// minute. Call this before using the token or checking the account.
func RefreshOAuth2IfNeeded(ctx context.Context, cfg *config.Config, t Target, account *config.Account) error {
	if account == nil || account.Auth != config.AuthOAuth2 || account.OAuthRefreshToken == "" || account.OAuthExpiry.IsZero() || time.Until(account.OAuthExpiry) >= time.Minute {
		return nil
	}
	before := *account
	endpoint, err := OAuth2Endpoint(t.API)
	if err != nil {
		return err
	}
	conf := oauth2.Config{ClientID: account.OAuthClientID, Endpoint: endpoint}
	expired := &oauth2.Token{
		AccessToken:  account.OAuthToken,
		RefreshToken: account.OAuthRefreshToken,
		Expiry:       time.Now().Add(-time.Minute),
	}
	refreshed, err := conf.TokenSource(WithUserAgent(ctx), expired).Token()
	if err != nil {
		return fmt.Errorf("refresh OAuth token for %s: %w\nrun `mw auth login --web --wiki %s` to sign in again", t.Name, err, t.Name)
	}
	account.OAuthToken = refreshed.AccessToken
	account.OAuthRefreshToken = refreshed.RefreshToken
	account.OAuthExpiry = refreshed.Expiry
	err = cfg.Save()
	if errors.Is(err, config.ErrChanged) {
		err = saveRefreshedToken(cfg.Dir, loginKey(t), &before, account)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not save refreshed OAuth credentials for %s: %v; this command can continue, but run `mw auth login --web --wiki %s` if the refreshed token is lost\n", t.Name, err, t.Name)
	}
	return nil
}

// saveRefreshedToken stores a refreshed token in config.yml as another mw
// command left it. The wiki may have replaced the refresh token, so the new
// one must not be dropped, but only while the stored account is still the one
// that was refreshed: a new login by another command wins.
func saveRefreshedToken(dir, key string, before, account *config.Account) error {
	return config.Update(dir, func(cfg *config.Config) error {
		stored := cfg.Farm(key).Account(account.Username)
		if stored == nil || stored.Auth != before.Auth || stored.OAuthClientID != before.OAuthClientID || stored.OAuthRefreshToken != before.OAuthRefreshToken {
			return config.ErrChanged
		}
		stored.OAuthToken, stored.OAuthRefreshToken, stored.OAuthExpiry = account.OAuthToken, account.OAuthRefreshToken, account.OAuthExpiry
		return nil
	})
}

// RenewSessionIfNeeded logs in again with an account password saved with
// --save-password when the wiki no longer knows the session, and saves the new
// session. The password goes only to the api.php it was saved at, not to the
// other wikis of its farm. What the wiki asks for after the password, such as
// a two-factor code, is asked at a prompt.
func RenewSessionIfNeeded(ctx context.Context, ios *iostreams.IOStreams, cfg *config.Config, t Target, account *config.Account) error {
	return renewSessionIfNeeded(ctx, ios, cfg, t, account, NewClient)
}

// RenewSessionIfNeeded renews a saved-password session using the factory's
// client options, including --retry.
func (f *Factory) RenewSessionIfNeeded(ctx context.Context, cfg *config.Config, t Target, account *config.Account) error {
	return renewSessionIfNeeded(ctx, f.IOStreams, cfg, t, account, f.NewClient)
}

func renewSessionIfNeeded(ctx context.Context, ios *iostreams.IOStreams, cfg *config.Config, t Target, account *config.Account, makeClient func(string, *config.Account) (*api.Client, error)) error {
	if account == nil || account.Auth != config.AuthSession || account.Password == "" || account.PasswordAPI != t.API {
		return nil
	}
	c, err := makeClient(t.API, account)
	if err != nil {
		return err
	}
	if _, err := c.User(ctx); !errors.Is(err, api.ErrNotLoggedIn) {
		// A live session, or an error the command will meet too.
		return nil
	}
	fresh, err := makeClient(t.API, nil)
	if err != nil {
		return err
	}
	prompt := LoginAnswer(ctx, ios)
	answer := func(message string, fields []api.LoginField) (map[string]string, error) {
		if !ios.CanPrompt() {
			return nil, &AuthError{Err: fmt.Errorf("the session for %s has ended and the wiki asks for more than the saved password to log in again: %s\nrun the command on a terminal, or `mw auth login --wiki %s`; for scripts, use a bot password", t.Name, message, t.Name)}
		}
		fmt.Fprintf(ios.ErrOut, "The session for %s has ended; logging in again as %s\n", t.Name, account.Username)
		return prompt(message, fields)
	}
	if err := fresh.Login(ctx, account.Username, account.Password, api.LoginOptions{Domain: account.Domain, Answer: answer}); err != nil {
		var ae *AuthError
		if errors.As(err, &ae) {
			return err
		}
		return &AuthError{Err: fmt.Errorf("the session for %s has ended and logging in again with the saved password failed: %w\nrun `mw auth login --wiki %s`", t.Name, err, t.Name)}
	}
	before := *account
	account.Cookies = fresh.Cookies()
	err = cfg.Save()
	if errors.Is(err, config.ErrChanged) {
		err = saveRenewedSession(cfg.Dir, loginKey(t), &before, account)
	}
	if err != nil {
		fmt.Fprintf(ios.ErrOut, "warning: could not save the new session for %s: %v; mw will log in again next time\n", t.Name, err)
	}
	return nil
}

// saveRenewedSession stores a renewed session in config.yml as another mw
// command left it, while the stored account still has the same password.
func saveRenewedSession(dir, key string, before, account *config.Account) error {
	return config.Update(dir, func(cfg *config.Config) error {
		stored := cfg.Farm(key).Account(account.Username)
		if stored == nil || stored.Auth != before.Auth || stored.Password != before.Password || stored.PasswordAPI != before.PasswordAPI {
			return config.ErrChanged
		}
		stored.Cookies = account.Cookies
		return nil
	})
}

// OAuth2Endpoint derives MediaWiki's OAuth 2 REST endpoints from api.php.
func OAuth2Endpoint(apiURL string) (oauth2.Endpoint, error) {
	u, err := url.Parse(apiURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || !strings.HasSuffix(u.Path, "api.php") {
		return oauth2.Endpoint{}, fmt.Errorf("cannot derive OAuth endpoints from HTTPS API URL %q", apiURL)
	}
	root := *u
	root.RawQuery = ""
	root.Fragment = ""
	root.Path = strings.TrimSuffix(u.Path, "api.php") + "rest.php/oauth2/"
	root.RawPath = ""
	authURL := root
	authURL.Path += "authorize"
	tokenURL := root
	tokenURL.Path += "access_token"
	return oauth2.Endpoint{AuthURL: authURL.String(), TokenURL: tokenURL.String(), AuthStyle: oauth2.AuthStyleInParams}, nil
}

// WithUserAgent gives OAuth token endpoints the same User-Agent as mw API calls.
func WithUserAgent(ctx context.Context) context.Context {
	var base http.RoundTripper = http.DefaultTransport
	if client, ok := ctx.Value(oauth2.HTTPClient).(*http.Client); ok && client.Transport != nil {
		base = client.Transport
	}
	client := &http.Client{Transport: userAgentTransport{base: base}}
	return context.WithValue(ctx, oauth2.HTTPClient, client)
}

type userAgentTransport struct{ base http.RoundTripper }

func (t userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("User-Agent", build.UserAgent())
	return t.base.RoundTrip(clone)
}

// AddWikiFlag adds --wiki to cmd.
func AddWikiFlag(cmd *cobra.Command, wiki *string, usage string) {
	cmd.Flags().StringVar(wiki, "wiki", "", usage)
}

// AddTargetFlags adds --wiki to a command that talks to a wiki.
func AddTargetFlags(cmd *cobra.Command, wiki *string) {
	AddWikiFlag(cmd, wiki, "The `wiki`: a site name, a host such as mediawiki.org, an interwiki prefix such as wikipedia, or a URL of the wiki or its api.php")
}

// LoginError returns the not-logged-in error when the wiki refused a write
// with assert=user because the login expired, else nil.
func LoginError(err error, t Target) error {
	var ae *api.APIError
	if errors.As(err, &ae) && ae.Code == "assertuserfailed" {
		return NotLoggedIn(t.Name)
	}
	return nil
}

// FlagError is a usage error; it exits with status 2.
type FlagError struct{ Err error }

func (e *FlagError) Error() string { return e.Err.Error() }
func (e *FlagError) Unwrap() error { return e.Err }

// FlagErrorf returns a *FlagError.
func FlagErrorf(format string, a ...any) error {
	return &FlagError{Err: fmt.Errorf(format, a...)}
}

// AuthError means the command needs a login; it exits with status 4.
type AuthError struct{ Err error }

func (e *AuthError) Error() string { return e.Err.Error() }
func (e *AuthError) Unwrap() error { return e.Err }

// NotLoggedIn returns the error for a command that needs a login on host.
func NotLoggedIn(host string) error {
	return &AuthError{Err: fmt.Errorf("not logged in to %s; run `mw auth login --wiki %s`", host, host)}
}

// ExitError exits with Code after printing Err, unless Err is nil.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit status %d", e.Code)
	}
	return e.Err.Error()
}
func (e *ExitError) Unwrap() error { return e.Err }

// ErrSilent exits with status 1 without printing anything.
var ErrSilent = &ExitError{Code: 1}

// ExitCode maps an error to the process exit status.
func ExitCode(err error) int {
	var ee *ExitError
	var fe *FlagError
	var ae *AuthError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.Code
	case errors.As(err, &fe):
		return 2
	case errors.As(err, &ae):
		return 4
	}
	return 1
}

func loginKey(t Target) string {
	if t.LoginKey != "" {
		return t.LoginKey
	}
	return t.Name
}

// NewClient returns an API client for apiURL with mw's User-Agent,
// authenticated with account when it is not nil.
func NewClient(apiURL string, account *config.Account) (*api.Client, error) {
	return newClient(apiURL, account, ClientOptions(account))
}

// NewClient returns an API client configured with the factory's options,
// including --retry and stderr retry notifications.
func (f *Factory) NewClient(apiURL string, account *config.Account) (*api.Client, error) {
	return newClient(apiURL, account, f.ClientOptions(account))
}

// ClientOptions returns API client options for account with the factory's
// HTTP 429 retry settings and stderr progress output.
func (f *Factory) ClientOptions(account *config.Account) []api.Option {
	opts := ClientOptions(account)
	errOut := io.Writer(os.Stderr)
	if f.IOStreams != nil && f.IOStreams.ErrOut != nil {
		errOut = f.IOStreams.ErrOut
	}
	return append(opts,
		api.WithRateLimitRetries(f.Retry),
		api.WithRateLimitRetryWrites(f.RetryExplicit && f.Retry > 0),
		api.OnRateLimit(func(statusCode int, wait time.Duration, attempt, maxRetries int) {
			if statusCode == http.StatusTooManyRequests {
				fmt.Fprintf(errOut, "HTTP 429: rate limited. Retrying in %s (%d/%d)...\n", wait, attempt, maxRetries)
				return
			}
			fmt.Fprintf(errOut, "MediaWiki API rate limited. Retrying in %s (%d/%d)...\n", wait, attempt, maxRetries)
		}),
	)
}

// newClient adds to opts the stored session of a bot password, when it is the
// session of apiURL.
func newClient(apiURL string, account *config.Account, opts []api.Option) (*api.Client, error) {
	if account != nil && account.Auth == config.AuthBotPassword && account.SessionAPI == apiURL {
		opts = append(opts, api.WithBotSession(account.Cookies))
	}
	return api.New(apiURL, opts...)
}

// ClientOptions turns a stored account into the options of an API client.
func ClientOptions(account *config.Account) []api.Option {
	opts := []api.Option{api.WithUserAgent(build.UserAgent()), api.OnMaxlag(func(wait time.Duration, lag string) {
		// A request the wiki refused for lag is sent again after the wait.
		if lag != "" {
			lag = " (" + lag + " s)"
		}
		fmt.Fprintf(os.Stderr, "The wiki's database is lagging%s; trying again in %s\n", lag, wait)
	})}
	if account == nil {
		return opts
	}
	switch account.Auth {
	case config.AuthOAuth2:
		opts = append(opts, api.WithOAuth2Token(account.OAuthToken))
	case config.AuthOAuth1:
		opts = append(opts, api.WithOAuth1(api.OAuth1{ConsumerKey: account.ConsumerKey, ConsumerSecret: account.ConsumerSecret, AccessToken: account.AccessToken, AccessSecret: account.AccessSecret}))
	case config.AuthBotPassword:
		opts = append(opts, api.WithBotPassword(account.BotName, account.BotPassword))
		if account.Domain != "" {
			opts = append(opts, api.WithLoginDomain(account.Domain))
		}
	default:
		opts = append(opts, api.WithCookies(account.Cookies))
	}
	return opts
}
