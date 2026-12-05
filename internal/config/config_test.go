package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestDir(t *testing.T) {
	t.Setenv("MW_CONFIG_DIR", "/tmp/mwconf")
	assert.Equal(t, "/tmp/mwconf", Dir())
	t.Setenv("MW_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
	assert.Equal(t, filepath.Join("/tmp/xdg", "mw"), Dir())
}

func TestLoginLogoutSwitchSave(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, c.LoginNames())

	c.Farms["zeta"] = &Farm{Sites: []FarmSite{{Host: "wiki.example.org", API: "https://wiki.example.org/api.php", Aliases: []string{"z"}}}}
	c.Login("zeta", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "t1"})
	c.Login("zeta", "Bob", &Account{Auth: AuthSession, Cookies: map[string]string{"s": "v"}})
	c.Login("wiki.example.com", "Carol", &Account{Auth: AuthBotPassword, BotName: "Carol@b", BotPassword: "p"})
	require.NoError(t, c.Save())

	info, err := os.Stat(c.Path())
	require.NoError(t, err)
	if runtime.GOOS != "windows" { // Windows has no Unix permission bits
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	raw, err := os.ReadFile(c.Path())
	require.NoError(t, err)
	assert.Contains(t, string(raw), "user: Bob", "non-first active user is written")
	assert.NotContains(t, string(raw), "user: Carol", "first user is implicit when omitted")

	c, err = LoadDir(dir)
	require.NoError(t, err)
	assert.Equal(t, "zeta", c.Context, "the first login sets the default; later ones keep it")
	assert.Equal(t, []string{"wiki.example.com", "zeta"}, c.LoginNames())
	assert.Equal(t, []string{"z"}, c.Farms["zeta"].Sites[0].Aliases)
	user, a, ok := c.ActiveAccount("zeta")
	require.True(t, ok)
	assert.Equal(t, "Bob", user)
	assert.Equal(t, map[string]string{"s": "v"}, a.Cookies)
	assert.Equal(t, []string{"Bob", "Alice"}, c.Farms["zeta"].UserNames())

	// Users list order is preserved across saves (users[0] stays Alice).
	require.NoError(t, c.Switch("zeta", "Alice"))
	assert.Empty(t, c.Farms["zeta"].User, "switching to first user clears explicit user")
	_, a, _ = c.ActiveAccount("zeta")
	assert.Equal(t, "t1", a.OAuthToken)
	assert.Error(t, c.Switch("zeta", "Nobody"))

	next, err := c.Logout("zeta", "Alice")
	require.NoError(t, err)
	assert.Equal(t, "Bob", next)
	next, err = c.Logout("zeta", "Bob")
	require.NoError(t, err)
	assert.Empty(t, next)
	assert.False(t, c.HasLogin("zeta"))
	require.Contains(t, c.Farms, "zeta", "sites remain after logging out")
	assert.Len(t, c.Farms["zeta"].Sites, 1)

	_, err = c.Logout("wiki.example.com", "Carol")
	require.NoError(t, err)
	assert.NotContains(t, c.Farms, "wiki.example.com", "login-only farm is removed when empty")
	_, err = c.Logout("zeta", "Bob")
	assert.Error(t, err)
}

func TestEmptyConfigSavesEmptyFile(t *testing.T) {
	c, err := LoadDir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, c.Save())
	b, err := os.ReadFile(c.Path())
	require.NoError(t, err)
	assert.Empty(t, b)
}

func TestValidSiteName(t *testing.T) {
	assert.True(t, ValidSiteName("zeta"))
	assert.True(t, ValidSiteName("wiki.example.org"))
	assert.False(t, ValidSiteName(""))
	assert.False(t, ValidSiteName("farm/x"))
	assert.False(t, ValidSiteName("a b"))
}

func TestSaveStoresCredentialsInKeyring(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)
	c.Login("wiki.example.org", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "private-token"})
	require.NoError(t, c.Save())

	data, err := os.ReadFile(c.Path())
	require.NoError(t, err)
	ref := credentialRef("wiki.example.org", "Alice")
	assert.NotContains(t, string(data), "private-token")
	assert.Contains(t, string(data), "username: Alice")
	assert.Contains(t, string(data), ref)

	loaded, err := LoadDir(dir)
	require.NoError(t, err)
	_, account, ok := loaded.ActiveAccount("wiki.example.org")
	require.True(t, ok)
	assert.Equal(t, "private-token", account.OAuthToken)

	_, err = loaded.Logout("wiki.example.org", "Alice")
	require.NoError(t, err)
	require.NoError(t, loaded.Save())
	_, err = keyring.Get(keyringService, ref)
	assert.ErrorIs(t, err, keyring.ErrNotFound)
}

func TestInsecureStorageKeepsCredentialsInConfig(t *testing.T) {
	keyring.MockInitWithError(errors.New("keyring unavailable"))
	c, err := LoadDir(t.TempDir())
	require.NoError(t, err)
	c.Login("wiki.example.org", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "private-token", InsecureStorage: true})
	require.NoError(t, c.Save())
	require.NoError(t, c.Save())

	data, err := os.ReadFile(c.Path())
	require.NoError(t, err)
	assert.Contains(t, string(data), "private-token")
	assert.NotContains(t, string(data), "credential_ref")
}

func TestLegacyPlaintextCredentialsStayInConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  wiki.example.org:\n    users:\n      - username: Jane Doe\n        auth: oauth2\n        oauth_token: legacy-token\n"), 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	_, account, ok := c.ActiveAccount("wiki.example.org")
	require.True(t, ok)
	assert.True(t, account.InsecureStorage)
	require.NoError(t, c.Save())

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "username: Jane Doe")
	assert.Contains(t, string(data), "legacy-token")
	assert.Contains(t, string(data), "insecure_storage: true")
	assert.NotContains(t, string(data), "credential_ref")
	assert.NotContains(t, string(data), "user: Jane Doe", "first user is implicit default")
}

func TestLoadDirHandlesNilFarmsAndAccounts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  empty.example.org:\n  wikimedia:\n    site: ko.wikipedia.org\n  wiki.example.org:\n    user: Alice\n    users:\n      -\n      - auth: oauth2\n  partial.example.org:\n    user: Alice\n    users:\n      -\n      - auth: oauth2\n      - username: Jane Doe\n        auth: oauth2\n        oauth_token: old-tok\n      - username: Bob\n        auth: oauth2\n        oauth_token: bob-tok\n      - username: Jane Doe\n        auth: oauth2\n        oauth_token: new-tok\n"), 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	assert.NotContains(t, c.Farms, "empty.example.org")
	assert.NotContains(t, c.Farms, "wiki.example.org")
	require.Contains(t, c.Farms, "wikimedia", "farm with explicit default site override stays")
	assert.Equal(t, "ko.wikipedia.org", c.Farms["wikimedia"].Site)
	user, account, ok := c.ActiveAccount("wiki.example.org")
	assert.False(t, ok)
	assert.Empty(t, user)
	assert.Nil(t, account)

	require.Contains(t, c.Farms, "partial.example.org")
	assert.Equal(t, []string{"Jane Doe", "Bob"}, c.Farms["partial.example.org"].UserNames())
	user, account, ok = c.ActiveAccount("partial.example.org")
	require.True(t, ok)
	assert.Equal(t, "Jane Doe", user)
	require.NotNil(t, account)
	assert.Equal(t, "new-tok", account.OAuthToken)

	require.NoError(t, c.Save())

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "  partial.example.org:\n    users:\n      - username: Jane Doe\n")
	// Order of users is preserved (Jane Doe stays before Bob, not sorted).
	assert.Less(t, strings.Index(string(data), "username: Jane Doe"), strings.Index(string(data), "username: Bob"))

	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	assert.NotContains(t, reloaded.Farms, "empty.example.org")
	assert.NotContains(t, reloaded.Farms, "wiki.example.org")
	require.Contains(t, reloaded.Farms, "wikimedia")
	require.Contains(t, reloaded.Farms, "partial.example.org")
	assert.Equal(t, []string{"Jane Doe", "Bob"}, reloaded.Farms["partial.example.org"].UserNames())
	user, account, ok = reloaded.ActiveAccount("partial.example.org")
	require.True(t, ok)
	assert.Equal(t, "Jane Doe", user)
	require.NotNil(t, account)
	assert.Equal(t, "new-tok", account.OAuthToken)
}

func TestActiveAccountPreservesMissingUserName(t *testing.T) {
	c := &Config{
		Farms: map[string]*Farm{
			"missing.example.org": {
				User:  "Alice",
				Users: []*Account{},
			},
			"nil.example.org": {
				User:  "Alice",
				Users: []*Account{nil},
			},
		},
	}

	for _, site := range []string{"missing.example.org", "nil.example.org"} {
		user, account, ok := c.ActiveAccount(site)
		assert.False(t, ok)
		assert.Equal(t, "Alice", user)
		assert.Nil(t, account)
	}
}
