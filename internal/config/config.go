// Package config reads and writes config.yml in the mw configuration directory.
// It holds wiki farms and their endpoints, the default context, and logins.
package config

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
	"gopkg.in/yaml.v3"
)

const keyringService = "mwcli"

var keyringFallbackWarning sync.Once

type keyringResult struct {
	value string
	err   error
}

func keyringGet(service, user string) (string, error) {
	result := make(chan keyringResult, 1)
	go func() {
		value, err := keyring.Get(service, user)
		result <- keyringResult{value: value, err: err}
	}()
	select {
	case r := <-result:
		return r.value, r.err
	case <-time.After(time.Minute):
		return "", errors.New("timeout while reading system keyring")
	}
}

func keyringSet(service, user, secret string) error {
	result := make(chan error, 1)
	go func() { result <- keyring.Set(service, user, secret) }()
	select {
	case err := <-result:
		return err
	case <-time.After(time.Minute):
		return errors.New("timeout while writing system keyring")
	}
}

func keyringDelete(service, user string) error {
	result := make(chan error, 1)
	go func() { result <- keyring.Delete(service, user) }()
	select {
	case err := <-result:
		return err
	case <-time.After(time.Minute):
		return errors.New("timeout while deleting from system keyring")
	}
}

const (
	// DefaultSite is used when no site is given and none is configured.
	DefaultSite = "en.wikipedia.org"

	AuthOAuth2      = "oauth2"
	AuthOAuth1      = "oauth1"
	AuthSession     = "session"
	AuthBotPassword = "botpassword"

	configFile = "config.yml"
)

// Account is one logged-in user of a site.
type Account struct {
	Username          string    `yaml:"username"`
	Auth              string    `yaml:"auth"`
	OAuthToken        string    `yaml:"oauth_token,omitempty"`
	OAuthRefreshToken string    `yaml:"oauth_refresh_token,omitempty"`
	OAuthExpiry       time.Time `yaml:"oauth_expiry,omitempty"`
	CredentialRef     string    `yaml:"credential_ref,omitempty"`
	InsecureStorage   bool      `yaml:"insecure_storage,omitempty"`
	// OAuthClientID identifies the public OAuth consumer used to obtain the
	// account's token. It is stored per wiki account, never read from env.
	OAuthClientID string            `yaml:"oauth_client_id,omitempty"`
	Cookies       map[string]string `yaml:"cookies,omitempty"`
	// CookiePaths is the path the wiki set for each of Cookies, under which
	// they are sent again.
	CookiePaths map[string]string `yaml:"cookie_paths,omitempty"`
	// BotName and BotPassword are a bot password from Special:BotPasswords:
	// BotName is the login name, such as Alice@mybot.
	BotName     string `yaml:"bot_name,omitempty"`
	BotPassword string `yaml:"bot_password,omitempty"`
	// SessionAPI is the api.php whose session Cookies hold, for a bot
	// password: they are sent only there, and a login replaces them.
	SessionAPI string `yaml:"session_api,omitempty"`
	// Password is an account password saved with --save-password, so that a
	// session that has ended is logged in again, only at PasswordAPI, the
	// api.php it was given to.
	Password    string `yaml:"password,omitempty"`
	PasswordAPI string `yaml:"password_api,omitempty"`
	// Domain is the LDAP authentication domain a bot password, or a saved
	// account password, logs in with.
	Domain string `yaml:"domain,omitempty"`
	// ConsumerKey, ConsumerSecret, AccessToken and AccessSecret are the keys of
	// an owner-only OAuth 1.0a consumer.
	ConsumerKey    string `yaml:"consumer_key,omitempty"`
	ConsumerSecret string `yaml:"consumer_secret,omitempty"`
	AccessToken    string `yaml:"access_token,omitempty"`
	AccessSecret   string `yaml:"access_secret,omitempty"`
}

// Site is one wiki: one api.php. ArticlePath comes from the wiki's siteinfo
// when it is found, so that the API cache can tell its page URLs.
type Site struct {
	API string `yaml:"api"`
	// Aliases are other names --wiki accepts for the site, such as an
	// interwiki prefix or a domain that redirects to it.
	Aliases     []string `yaml:"aliases,omitempty"`
	ArticlePath string   `yaml:"articlepath,omitempty"`
}

// PageURL returns the URL of an index.php page such as "Special:Version".
func (s *Site) PageURL(title string) string {
	return s.IndexURL(url.Values{"title": {title}})
}

// IndexURL returns the URL of index.php with the query of the API, such as
// a parameter that picks a wiki, and params. index.php is next to api.php, in
// the wiki's script path.
func (s *Site) IndexURL(params url.Values) string {
	u, err := url.Parse(s.API)
	if err != nil {
		u = &url.URL{Path: s.API}
	}
	// The last segment, api.php, becomes index.php. The escaped path keeps
	// an escaped slash such as %2F within the script path.
	escaped := strings.TrimRight(u.EscapedPath(), "/")
	escaped = escaped[:strings.LastIndex(escaped, "/")+1] + "index.php"
	if unescaped, err := url.PathUnescape(escaped); err == nil {
		u.Path, u.RawPath = unescaped, escaped
	} else {
		u.Path, u.RawPath = escaped, ""
	}
	q := u.Query()
	for k, v := range params {
		q[k] = v
	}
	u.RawQuery = q.Encode()
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// FarmSite is a wiki endpoint and the names accepted for it within a farm.
// API is empty when it is the usual one of the host (DefaultAPI, or
// DefaultPatternAPI for a pattern). Page URLs are made from the API, as
// index.php is next to api.php.
type FarmSite struct {
	Host    string   `yaml:"host"`
	Aliases []string `yaml:"aliases,omitempty"`
	API     string   `yaml:"api,omitempty"`
}

// DefaultPatternAPI is the API of a host pattern such as *.example.org that
// gives none.
const DefaultPatternAPI = "https://{host}/w/api.php"

// withoutDefaultAPI returns w with API empty when it is the usual one.
func (w FarmSite) withoutDefaultAPI() FarmSite {
	def := DefaultAPI(w.Host)
	if strings.HasPrefix(w.Host, "*.") {
		def = DefaultPatternAPI
	}
	if w.API == def {
		w.API = ""
	}
	return w
}

// Farm holds the wiki endpoints and stored accounts of one wiki farm.
// Site names the farm's default site (host, alias or API URL); when omitted,
// the first non-pattern site in Sites is the default. User names the active
// account; when omitted, the first account in Users is active.
type Farm struct {
	Name  string     `yaml:"name"`
	Site  string     `yaml:"site,omitempty"`
	Sites []FarmSite `yaml:"sites,omitempty"`
	User  string     `yaml:"user,omitempty"`
	Users []*Account `yaml:"users,omitempty"`
}

// NormalizeUsername returns the stored form of a MediaWiki user name: an
// underscore is a space, and runs of spaces become one, as on the wiki.
func NormalizeUsername(user string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(user, "_", " ")), " ")
}

func (f *Farm) accountIndex(user string) int {
	user = NormalizeUsername(user)
	if f == nil || user == "" {
		return -1
	}
	for i, a := range f.Users {
		if a != nil && NormalizeUsername(a.Username) == user {
			return i
		}
	}
	return -1
}

// Account returns the stored account for user, or nil if absent.
func (f *Farm) Account(user string) *Account {
	if i := f.accountIndex(user); i >= 0 {
		return f.Users[i]
	}
	return nil
}

// HasLogin reports whether f has at least one stored account.
func (f *Farm) HasLogin() bool { return f != nil && len(f.Users) > 0 }

// ActiveUser returns the active user of f: f.User when set, else the first
// user in f.Users.
func (f *Farm) ActiveUser() string {
	if f == nil {
		return ""
	}
	if f.User != "" {
		if a := f.Account(f.User); a != nil {
			return a.Username
		}
		return f.User
	}
	for _, a := range f.Users {
		if a != nil && a.Username != "" {
			return a.Username
		}
	}
	return ""
}

// Config is config.yml of the configuration directory.
type Config struct {
	Dir string `yaml:"-"`
	// Version is the format of config.yml. Save writes the current Version.
	Version int     `yaml:"version,omitempty"`
	Context string  `yaml:"context,omitempty"`
	Farms   []*Farm `yaml:"farms,omitempty"`
	// keyring maps the keyring entries config.yml pointed at when it was read
	// or last saved to the secrets they held, "" when unknown.
	keyring map[string]string
	// read is config.yml as it was read or last saved, to notice changes.
	read []byte
}

// ErrChanged reports that config.yml changed after it was read.
var ErrChanged = errors.New("config.yml was changed by another mw command; run the command again")

func (c *Config) farmIndex(name string) int {
	if c == nil || name == "" {
		return -1
	}
	for i, f := range c.Farms {
		if f != nil && strings.EqualFold(f.Name, name) {
			return i
		}
	}
	return -1
}

// Farm returns the farm matching name case-insensitively, or nil if absent.
func (c *Config) Farm(name string) *Farm {
	if i := c.farmIndex(name); i >= 0 {
		return c.Farms[i]
	}
	return nil
}

// EnsureFarm returns the farm matching name case-insensitively, appending a new entry if absent.
func (c *Config) EnsureFarm(name string) *Farm {
	if f := c.Farm(name); f != nil {
		return f
	}
	f := &Farm{Name: name}
	c.Farms = append(c.Farms, f)
	return f
}

// DeleteFarm removes the farm named name if present.
func (c *Config) DeleteFarm(name string) {
	if i := c.farmIndex(name); i >= 0 {
		c.Farms = append(c.Farms[:i], c.Farms[i+1:]...)
	}
}

// Dir returns the configuration directory: MW_CONFIG_DIR, $XDG_CONFIG_HOME/mw,
// %AppData%\mw on Windows, else ~/.config/mw.
func Dir() string {
	if d := os.Getenv("MW_CONFIG_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "mw")
	}
	if d := os.Getenv("AppData"); runtime.GOOS == "windows" && d != "" {
		return filepath.Join(d, "mw")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".mw"
	}
	return filepath.Join(home, ".config", "mw")
}

// Path is the path of config.yml.
func (c *Config) Path() string { return filepath.Join(c.Dir, configFile) }

// Load reads the configuration directory. A missing file is an empty config.
func Load() (*Config, error) {
	return LoadDir(Dir())
}

// LoadDir reads the configuration from dir. A config.yml of an older version
// is first migrated to the current one.
func LoadDir(dir string) (*Config, error) {
	return loadDir(dir, false)
}

// loadDir reads the configuration from dir; locked tells whether the caller
// holds the lock.
func loadDir(dir string, locked bool) (*Config, error) {
	c := &Config{Dir: dir}
	b, err := os.ReadFile(c.Path())
	if err == nil {
		b, err = c.migrate(b, locked)
	}
	c.read = b
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := yaml.Unmarshal(b, c); err != nil {
			return nil, fmt.Errorf("parse %s: %w", c.Path(), err)
		}
	}
	c.keyring = map[string]string{}
	for ref := range credentialRefs(c) {
		c.keyring[ref] = ""
	}
	farms, err := cleanFarms(c.Farms)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", c.Path(), err)
	}
	c.Farms = farms
	if err := c.loadCredentials(); err != nil {
		return nil, err
	}
	for _, farm := range c.Farms {
		farm.mergeDuplicateUsers()
	}
	return c, nil
}

// cleanFarms drops empty farms and accounts, normalizes user names and checks
// farm names.
func cleanFarms(farms []*Farm) ([]*Farm, error) {
	cleanedFarms := make([]*Farm, 0, len(farms))
	seenFarms := make(map[string]bool, len(farms))
	for _, farm := range farms {
		if farm == nil {
			continue
		}
		cleaned := make([]*Account, 0, len(farm.Users))
		for _, account := range farm.Users {
			if account == nil {
				continue
			}
			account.Username = NormalizeUsername(account.Username)
			if account.Username == "" {
				continue
			}
			// Preserve credentials from older plaintext config files. A later save
			// must not silently move them to a keyring the user did not choose.
			if account.CredentialRef == "" && hasSecrets(account.secrets()) {
				account.InsecureStorage = true
			}
			cleaned = append(cleaned, account)
		}
		farm.Users = cleaned
		if farm.Name == "" {
			if len(farm.Sites) == 0 && len(farm.Users) == 0 && farm.Site == "" {
				continue
			}
			return nil, errors.New("farm entry is missing name")
		}
		if !ValidSiteName(farm.Name) {
			return nil, fmt.Errorf("invalid farm name %q", farm.Name)
		}
		key := strings.ToLower(farm.Name)
		if seenFarms[key] {
			return nil, fmt.Errorf("duplicate farm %q", farm.Name)
		}
		seenFarms[key] = true
		if len(farm.Sites) == 0 && len(farm.Users) == 0 && farm.Site == "" {
			continue
		}
		cleanedFarms = append(cleanedFarms, farm)
	}
	return cleanedFarms, nil
}

// mergeDuplicateUsers keeps one account per user name, after credentials are
// loaded: the later entry, unless only the earlier one has credentials.
func (f *Farm) mergeDuplicateUsers() {
	merged := make([]*Account, 0, len(f.Users))
	seen := make(map[string]int, len(f.Users))
	for _, account := range f.Users {
		if pos, ok := seen[account.Username]; ok {
			if hasSecrets(account.secrets()) || !hasSecrets(merged[pos].secrets()) {
				merged[pos] = account
			}
			continue
		}
		seen[account.Username] = len(merged)
		merged = append(merged, account)
	}
	f.Users = merged
	if a := f.Account(f.User); a != nil {
		f.User = a.Username
	} else {
		f.User = ""
	}
}

// Save writes config.yml with owner-only permissions. Credentials go in the
// system keyring unless an account explicitly requests insecure storage.
func (c *Config) Save() error {
	unlock, err := lockDir(c.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	return c.save()
}

// Update reads config.yml, applies change and saves the result while holding
// the lock, so no other mw command saves in between. A change that returns an
// error saves nothing.
func Update(dir string, change func(*Config) error) error {
	unlock, err := lockDir(dir)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := loadDir(dir, true)
	if err != nil {
		return err
	}
	if err := change(c); err != nil {
		return err
	}
	return c.save()
}

// save writes config.yml; the caller holds the lock.
func (c *Config) save() error {
	current, err := os.ReadFile(c.Path())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !bytes.Equal(current, c.read) {
		return ErrChanged
	}
	inUse := credentialRefs(parseConfig(current))
	for ref := range c.keyring {
		inUse[ref] = true
	}
	persisted, saved := c.withStoredCredentials(inUse)
	persisted.Version = Version
	b, err := encodeConfig(persisted)
	if err == nil {
		err = writeConfigFile(c.Path(), b)
	}
	if err != nil {
		// The new entries are not in any config.yml; the old file still
		// points at the entries it had, which were left alone.
		for _, s := range saved {
			if s.written {
				_ = keyringDelete(keyringService, s.ref)
			}
		}
		return err
	}
	c.read = b
	newRefs := credentialRefs(persisted)
	c.keyring = map[string]string{}
	for ref := range newRefs {
		c.keyring[ref] = ""
	}
	for account, s := range saved {
		account.CredentialRef = s.ref
		c.keyring[s.ref] = s.data
	}
	for ref := range inUse {
		if !newRefs[ref] {
			if err := keyringDelete(keyringService, ref); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				fmt.Fprintf(os.Stderr, "warning: could not remove an unused credential from the system keyring: %v\n", err)
			}
		}
	}
	return nil
}

type accountSecrets struct {
	OAuthToken        string            `json:"oauth_token,omitempty"`
	OAuthRefreshToken string            `json:"oauth_refresh_token,omitempty"`
	Cookies           map[string]string `json:"cookies,omitempty"`
	BotPassword       string            `json:"bot_password,omitempty"`
	Password          string            `json:"password,omitempty"`
	ConsumerSecret    string            `json:"consumer_secret,omitempty"`
	AccessToken       string            `json:"access_token,omitempty"`
	AccessSecret      string            `json:"access_secret,omitempty"`
}

func (a *Account) secrets() accountSecrets {
	return accountSecrets{OAuthToken: a.OAuthToken, OAuthRefreshToken: a.OAuthRefreshToken, Cookies: a.Cookies, BotPassword: a.BotPassword, Password: a.Password, ConsumerSecret: a.ConsumerSecret, AccessToken: a.AccessToken, AccessSecret: a.AccessSecret}
}

func (a *Account) setSecrets(s accountSecrets) {
	a.OAuthToken, a.OAuthRefreshToken, a.Cookies, a.BotPassword, a.Password = s.OAuthToken, s.OAuthRefreshToken, s.Cookies, s.BotPassword, s.Password
	a.ConsumerSecret, a.AccessToken, a.AccessSecret = s.ConsumerSecret, s.AccessToken, s.AccessSecret
}

func (a *Account) clearSecrets() { a.setSecrets(accountSecrets{}) }

func hasSecrets(s accountSecrets) bool {
	return s.OAuthToken != "" || s.OAuthRefreshToken != "" || len(s.Cookies) != 0 || s.BotPassword != "" || s.Password != "" || s.ConsumerSecret != "" || s.AccessToken != "" || s.AccessSecret != ""
}

func credentialRef(site, user string) string {
	h := sha256.Sum256([]byte(site + "\x00" + user))
	return hex.EncodeToString(h[:])
}

func (c *Config) loadCredentials() error {
	for _, farm := range c.Farms {
		for _, account := range farm.Users {
			if account.CredentialRef == "" {
				continue
			}
			data, err := keyringGet(keyringService, account.CredentialRef)
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: credentials for %s account %s are unavailable in the system keyring; log in again: %v\n", farm.Name, account.Username, err)
				continue
			}
			var secrets accountSecrets
			if err := json.Unmarshal([]byte(data), &secrets); err != nil {
				fmt.Fprintf(os.Stderr, "warning: could not decode credentials for %s account %s from the system keyring; log in again: %v\n", farm.Name, account.Username, err)
				continue
			}
			account.setSecrets(secrets)
			if b, err := json.Marshal(secrets); err == nil {
				c.keyring[account.CredentialRef] = string(b)
			}
		}
	}
	return nil
}

// unusedCredentialRef returns a keyring entry name that no saved config uses.
func unusedCredentialRef(site, user string) string {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	h := sha256.Sum256([]byte(site + "\x00" + user + "\x00" + hex.EncodeToString(nonce)))
	return hex.EncodeToString(h[:])
}

type savedSecrets struct {
	ref, data string
	written   bool
}

func encodeConfig(c *Config) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	if c.Context == "" && len(c.Farms) == 0 {
		return nil, nil
	}
	return buf.Bytes(), nil
}

func parseConfig(b []byte) *Config {
	var c Config
	if yaml.Unmarshal(b, &c) != nil {
		return &Config{}
	}
	return &c
}

// lockDir holds .config.yml.lock, hidden like the temporary files of
// writeFile, so that saves from several mw commands do not
// interleave between checking config.yml and removing unused keyring entries.
func lockDir(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "."+configFile+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// withStoredCredentials moves secrets to the keyring. Until config.yml is
// replaced, the old file still points at inUse, so a changed secret goes to a
// new entry instead of overwriting one of those. It returns the entry of each
// account kept in the keyring.
func (c *Config) withStoredCredentials(inUse map[string]bool) (*Config, map[*Account]savedSecrets) {
	saved := map[*Account]savedSecrets{}
	stored := *c
	stored.Farms = make([]*Farm, 0, len(c.Farms))
	for _, farm := range c.Farms {
		if farm == nil || farm.Name == "" {
			continue
		}
		f := *farm
		f.Sites = make([]FarmSite, 0, len(farm.Sites))
		for _, w := range farm.Sites {
			f.Sites = append(f.Sites, w.withoutDefaultAPI())
		}
		f.Users = make([]*Account, 0, len(farm.Users))
		for _, account := range farm.Users {
			if account == nil || account.Username == "" {
				continue
			}
			a := *account
			secrets := a.secrets()
			if hasSecrets(secrets) {
				if a.InsecureStorage {
					a.CredentialRef = ""
				} else {
					ref := a.CredentialRef
					if ref == "" {
						ref = credentialRef(farm.Name, a.Username)
					}
					data, err := json.Marshal(secrets)
					written := false
					if err == nil && (ref != a.CredentialRef || string(data) != c.keyring[ref]) {
						if inUse[ref] {
							ref = unusedCredentialRef(farm.Name, a.Username)
						}
						err = setKeyring(keyringService, ref, string(data))
						written = err == nil
					}
					if err == nil {
						a.clearSecrets()
						a.CredentialRef = ref
						saved[account] = savedSecrets{ref: ref, data: string(data), written: written}
					} else {
						a.CredentialRef = ""
						keyringFallbackWarning.Do(func() {
							fmt.Fprintf(os.Stderr, "warning: could not save credentials in the system keyring; saving them in config.yml instead: %v; log in again after the keyring is available to move them there\n", err)
						})
					}
				}
			}
			f.Users = append(f.Users, &a)
		}
		if len(f.Users) == 0 {
			f.User = ""
		} else if f.User == f.Users[0].Username {
			f.User = ""
		}
		if len(f.Sites) == 0 && len(f.Users) == 0 && f.Site == "" {
			continue
		}
		stored.Farms = append(stored.Farms, &f)
	}
	return &stored, saved
}

func credentialRefs(c *Config) map[string]bool {
	refs := map[string]bool{}
	for _, farm := range c.Farms {
		if farm == nil {
			continue
		}
		for _, account := range farm.Users {
			if account != nil && account.CredentialRef != "" {
				refs[account.CredentialRef] = true
			}
		}
	}
	return refs
}

var writeConfigFile = writeFile

var setKeyring = keyringSet

func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ValidSiteName reports whether name may name a site: not empty, and without
// "/" or whitespace, which other names use.
func ValidSiteName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/ \t\n")
}

// LoginNames returns the sites with logins in sorted order.
func (c *Config) LoginNames() []string {
	names := make([]string, 0, len(c.Farms))
	for _, farm := range c.Farms {
		if farm != nil && farm.HasLogin() {
			names = append(names, farm.Name)
		}
	}
	sort.Strings(names)
	return names
}

// HasLogin reports whether site has at least one stored account.
func (c *Config) HasLogin(site string) bool {
	return c.Farm(site).HasLogin()
}

// UserNames returns the users of a farm in sorted order, active user first.
func (f *Farm) UserNames() []string {
	if f == nil {
		return nil
	}
	active := f.ActiveUser()
	names := make([]string, 0, len(f.Users))
	hasActive := false
	for _, a := range f.Users {
		if a == nil || a.Username == "" {
			continue
		}
		if a.Username == active {
			hasActive = true
			continue
		}
		names = append(names, a.Username)
	}
	sort.Strings(names)
	if hasActive {
		names = append([]string{active}, names...)
	}
	return names
}

// DefaultAPI is the usual MediaWiki API endpoint of a host.
func DefaultAPI(host string) string {
	return "https://" + host + "/w/api.php"
}

// HostOf returns the host name of an API URL.
func HostOf(api string) (string, error) {
	u, err := url.Parse(api)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("invalid API URL %q", api)
	}
	return u.Host, nil
}

// ActiveAccount returns the active user and account of site.
func (c *Config) ActiveAccount(site string) (string, *Account, bool) {
	f := c.Farm(site)
	if f == nil {
		return "", nil, false
	}
	user := f.ActiveUser()
	if user == "" {
		return "", nil, false
	}
	a := f.Account(user)
	return user, a, a != nil
}

// Login stores an account and makes it active on site. The site becomes the
// default only when there is none yet; `mw site default` changes it later.
func (c *Config) Login(site, user string, a *Account) {
	if a == nil || site == "" || user == "" {
		return
	}
	user = NormalizeUsername(user)
	if user == "" {
		return
	}
	f := c.EnsureFarm(site)
	a.Username = user
	if i := f.accountIndex(user); i >= 0 {
		f.Users[i] = a
	} else {
		f.Users = append(f.Users, a)
	}
	if f.Users[0].Username == user {
		f.User = ""
	} else {
		f.User = user
	}
	if c.Context == "" {
		c.Context = site
	}
}

// Logout removes a user from site. It returns the user that became active, if any.
func (c *Config) Logout(site, user string) (string, error) {
	f := c.Farm(site)
	if !f.HasLogin() {
		return "", fmt.Errorf("not logged in to %s", site)
	}
	i := f.accountIndex(user)
	if i < 0 {
		return "", fmt.Errorf("not logged in to %s account %s", site, user)
	}
	user = f.Users[i].Username
	wasActive := f.ActiveUser() == user
	f.Users = append(f.Users[:i], f.Users[i+1:]...)
	if len(f.Users) == 0 {
		f.User = ""
		if len(f.Sites) == 0 && f.Site == "" {
			c.DeleteFarm(site)
		}
		return "", nil
	}
	if wasActive {
		f.User = ""
		return f.ActiveUser(), nil
	}
	if f.User == f.Users[0].Username {
		f.User = ""
	}
	return "", nil
}

// Switch makes user the active account of site.
func (c *Config) Switch(site, user string) error {
	f := c.Farm(site)
	if !f.HasLogin() {
		return fmt.Errorf("not logged in to %s", site)
	}
	i := f.accountIndex(user)
	if i < 0 {
		return fmt.Errorf("not logged in to %s account %s", site, user)
	}
	user = f.Users[i].Username
	if f.Users[0].Username == user {
		f.User = ""
	} else {
		f.User = user
	}
	return nil
}
