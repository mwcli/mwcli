package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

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

	c.Farms = append(c.Farms, &Farm{Name: "zeta", Sites: []FarmSite{{Host: "wiki.example.org", API: "https://wiki.example.org/api.php", Aliases: []string{"z"}}}})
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
	// Farm list order is preserved (zeta stays before wiki.example.com).
	require.Len(t, c.Farms, 2)
	assert.Equal(t, "zeta", c.Farms[0].Name)
	assert.Equal(t, "wiki.example.com", c.Farms[1].Name)
	assert.Equal(t, []string{"z"}, c.Farm("zeta").Sites[0].Aliases)
	user, a, ok := c.ActiveAccount("zeta")
	require.True(t, ok)
	assert.Equal(t, "Bob", user)
	assert.Equal(t, map[string]string{"s": "v"}, a.Cookies)
	assert.Equal(t, []string{"Bob", "Alice"}, c.Farm("zeta").UserNames())

	// Users list order is preserved across saves (users[0] stays Alice).
	require.NoError(t, c.Switch("zeta", "Alice"))
	assert.Empty(t, c.Farm("zeta").User, "switching to first user clears explicit user")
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
	require.NotNil(t, c.Farm("zeta"), "sites remain after logging out")
	assert.Len(t, c.Farm("zeta").Sites, 1)

	_, err = c.Logout("wiki.example.com", "Carol")
	require.NoError(t, err)
	assert.Nil(t, c.Farm("wiki.example.com"), "login-only farm is removed when empty")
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
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  - name: wiki.example.org\n    users:\n      - username: Jane Doe\n        auth: oauth2\n        oauth_token: legacy-token\n"), 0o600))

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
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  -\n  - name: empty.example.org\n  - name: wikimedia\n    site: ko.wikipedia.org\n  - name: wiki.example.org\n    user: Alice\n    users:\n      -\n      - auth: oauth2\n  - name: partial.example.org\n    user: Alice\n    users:\n      -\n      - auth: oauth2\n      - username: Jane Doe\n        auth: oauth2\n        oauth_token: old-tok\n      - username: Bob\n        auth: oauth2\n        oauth_token: bob-tok\n      - username: Jane Doe\n        auth: oauth2\n        oauth_token: new-tok\n"), 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Nil(t, c.Farm("empty.example.org"))
	assert.Nil(t, c.Farm("wiki.example.org"))
	require.NotNil(t, c.Farm("wikimedia"), "farm with explicit default site override stays")
	assert.Equal(t, "ko.wikipedia.org", c.Farm("wikimedia").Site)
	user, account, ok := c.ActiveAccount("wiki.example.org")
	assert.False(t, ok)
	assert.Empty(t, user)
	assert.Nil(t, account)

	require.NotNil(t, c.Farm("partial.example.org"))
	assert.Equal(t, []string{"Jane Doe", "Bob"}, c.Farm("partial.example.org").UserNames())
	user, account, ok = c.ActiveAccount("partial.example.org")
	require.True(t, ok)
	assert.Equal(t, "Jane Doe", user)
	require.NotNil(t, account)
	assert.Equal(t, "new-tok", account.OAuthToken)

	require.NoError(t, c.Save())

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "  - name: partial.example.org\n    users:\n      - username: Jane Doe\n")
	// Order of farms and users is preserved (wikimedia before partial, Jane Doe before Bob).
	assert.Less(t, strings.Index(string(data), "name: wikimedia"), strings.Index(string(data), "name: partial.example.org"))
	assert.Less(t, strings.Index(string(data), "username: Jane Doe"), strings.Index(string(data), "username: Bob"))

	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Nil(t, reloaded.Farm("empty.example.org"))
	assert.Nil(t, reloaded.Farm("wiki.example.org"))
	require.NotNil(t, reloaded.Farm("wikimedia"))
	require.NotNil(t, reloaded.Farm("partial.example.org"))
	assert.Equal(t, []string{"Jane Doe", "Bob"}, reloaded.Farm("partial.example.org").UserNames())
	user, account, ok = reloaded.ActiveAccount("partial.example.org")
	require.True(t, ok)
	assert.Equal(t, "Jane Doe", user)
	require.NotNil(t, account)
	assert.Equal(t, "new-tok", account.OAuthToken)
}

func TestLoadDirRejectsInvalidOrDuplicateFarms(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "missing name",
			content: "farms:\n  - site: ko.wikipedia.org\n",
			wantErr: "missing name",
		},
		{
			name:    "invalid name",
			content: "farms:\n  - name: bad/name\n    site: ko.wikipedia.org\n",
			wantErr: "invalid farm name",
		},
		{
			name:    "duplicate name case-insensitive",
			content: "farms:\n  - name: Docs\n    sites:\n      - host: docs.example\n  - name: docs\n    sites:\n      - host: other.example\n",
			wantErr: "duplicate farm",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, configFile), []byte(tc.content), 0o600))
			_, err := LoadDir(dir)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestActiveAccountPreservesMissingUserName(t *testing.T) {
	c := &Config{
		Farms: []*Farm{
			{
				Name:  "missing.example.org",
				User:  "Alice",
				Users: []*Account{},
			},
			{
				Name:  "nil.example.org",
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

func TestEnsureFarmCaseInsensitive(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)

	first := c.EnsureFarm("Docs")
	first.Sites = []FarmSite{{Host: "docs.example"}}
	second := c.EnsureFarm("docs")
	assert.Same(t, first, second)
	assert.Len(t, c.Farms, 1)

	c.Login("docs", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "tok"})
	assert.Len(t, c.Farms, 1)
	assert.True(t, c.HasLogin("docs"))
	assert.True(t, c.HasLogin("Docs"))
	user, account, ok := c.ActiveAccount("docs")
	require.True(t, ok)
	assert.Equal(t, "Alice", user)
	assert.Equal(t, "tok", account.OAuthToken)
	require.NoError(t, c.Switch("docs", "Alice"))

	require.NoError(t, c.Save())
	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	require.Len(t, reloaded.Farms, 1)
	assert.Equal(t, "Docs", reloaded.Farms[0].Name)

	_, err = reloaded.Logout("docs", "Alice")
	require.NoError(t, err)
	assert.False(t, reloaded.HasLogin("Docs"))
}

func TestUsernameUnderscoresMatchSpaces(t *testing.T) {
	assert.Equal(t, "Jane Doe", NormalizeUsername(" Jane__Doe "))

	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  - name: wiki\n    user: Jane_Doe\n    users:\n      - username: Bob\n        auth: oauth2\n        oauth_token: bob\n      - username: Jane_Doe\n        auth: oauth2\n        oauth_token: old\n      - username: Jane Doe\n        auth: oauth2\n        oauth_token: new\n"), 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	f := c.Farm("wiki")
	require.Len(t, f.Users, 2, "Jane_Doe and Jane Doe are one account")
	assert.Equal(t, "Jane Doe", f.Users[1].Username)
	assert.Equal(t, "new", f.Users[1].OAuthToken)
	assert.Equal(t, "Jane Doe", f.User)
	user, a, ok := c.ActiveAccount("wiki")
	require.True(t, ok)
	assert.Equal(t, "Jane Doe", user)
	assert.Equal(t, "new", a.OAuthToken)
	assert.Same(t, a, f.Account("Jane_Doe"))

	require.NoError(t, c.Switch("wiki", "Bob"))
	require.NoError(t, c.Switch("wiki", "Jane_Doe"))
	assert.Equal(t, "Jane Doe", f.User)

	c.Login("wiki", "Jane_Doe", &Account{Auth: AuthOAuth2, OAuthToken: "newer"})
	require.Len(t, f.Users, 2)
	assert.Equal(t, "Jane Doe", f.Users[1].Username)
	assert.Equal(t, "newer", f.Users[1].OAuthToken)

	require.NoError(t, c.Save())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "Jane_Doe")
	assert.Contains(t, string(data), "user: Jane Doe")

	next, err := c.Logout("wiki", "Jane_Doe")
	require.NoError(t, err)
	assert.Equal(t, "Bob", next)
	assert.Nil(t, f.Account("Jane Doe"))
}

func TestUsernameMergeKeepsAccountWithKeyringCredentials(t *testing.T) {
	keyring.MockInit()
	goodRef := credentialRef("wiki", "Jane Doe")
	require.NoError(t, keyring.Set(keyringService, goodRef, `{"oauth_token":"good"}`))
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  - name: wiki\n    users:\n      - username: Jane Doe\n        auth: oauth2\n        credential_ref: "+goodRef+"\n      - username: Jane_Doe\n        auth: oauth2\n        credential_ref: missing\n"), 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	a := c.Farm("wiki").Account("Jane_Doe")
	require.NotNil(t, a)
	assert.Equal(t, "good", a.OAuthToken)
	require.Len(t, c.Farm("wiki").Users, 1)

	require.NoError(t, c.Save())
	data, err := keyring.Get(keyringService, goodRef)
	require.NoError(t, err)
	assert.Contains(t, data, "good")
	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	_, a, ok := reloaded.ActiveAccount("wiki")
	require.True(t, ok)
	assert.Equal(t, "good", a.OAuthToken)
}

func TestUsernameMergeKeepsCredentialRefWhenSaveFails(t *testing.T) {
	keyring.MockInit()
	oauthRef := credentialRef("wiki", "Jane Doe")
	require.NoError(t, keyring.Set(keyringService, oauthRef, `{"oauth_token":"good"}`))
	require.NoError(t, keyring.Set(keyringService, "session-ref", `{"cookies":{"session":"abc"}}`))
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  - name: wiki\n    users:\n      - username: Jane Doe\n        auth: oauth2\n        credential_ref: "+oauthRef+"\n      - username: Jane_Doe\n        auth: session\n        credential_ref: session-ref\n"), 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	a := c.Farm("wiki").Account("Jane Doe")
	require.NotNil(t, a)
	assert.Equal(t, AuthSession, a.Auth)
	assert.Equal(t, "session-ref", a.CredentialRef)

	failConfigWrite(t)
	require.Error(t, c.Save())
	data, err := keyring.Get(keyringService, oauthRef)
	require.NoError(t, err)
	assert.Contains(t, data, "good", "the old config's OAuth 2 credentials stay intact")
}

func TestReloginNeverOverwritesKeyringEntriesOfSavedConfig(t *testing.T) {
	keyring.MockInit()
	oauthRef := credentialRef("wiki", "Jane Doe")
	require.NoError(t, keyring.Set(keyringService, oauthRef, `{"oauth_token":"good"}`))
	require.NoError(t, keyring.Set(keyringService, "session-ref", `{"cookies":{"session":"old"}}`))
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	original := []byte("farms:\n  - name: wiki\n    users:\n      - username: Jane Doe\n        auth: oauth2\n        credential_ref: " + oauthRef + "\n      - username: Jane_Doe\n        auth: session\n        credential_ref: session-ref\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	c.Login("wiki", "Jane Doe", &Account{Auth: AuthSession, Cookies: map[string]string{"session": "new"}})

	failConfigWrite(t)
	require.Error(t, c.Save())
	data, err := keyring.Get(keyringService, oauthRef)
	require.NoError(t, err)
	assert.Contains(t, data, "good")
	data, err = keyring.Get(keyringService, "session-ref")
	require.NoError(t, err)
	assert.Contains(t, data, "old")

	writeConfigFile = writeFile
	require.NoError(t, c.Save())
	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	_, a, ok := reloaded.ActiveAccount("wiki")
	require.True(t, ok)
	assert.Equal(t, "new", a.Cookies["session"])
	assert.NotEqual(t, oauthRef, a.CredentialRef)
	assert.NotEqual(t, "session-ref", a.CredentialRef)
	for _, ref := range []string{oauthRef, "session-ref"} {
		_, err = keyring.Get(keyringService, ref)
		assert.ErrorIs(t, err, keyring.ErrNotFound, "unused entries are removed after a successful save")
	}
}

func TestSaveSkipsUnchangedKeyringEntries(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)
	c.Login("wiki", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "tok"})
	require.NoError(t, c.Save())
	ref := credentialRef("wiki", "Alice")

	loaded, err := LoadDir(dir)
	require.NoError(t, err)
	require.NoError(t, loaded.Save())
	_, a, ok := loaded.ActiveAccount("wiki")
	require.True(t, ok)
	assert.Equal(t, ref, a.CredentialRef, "an unchanged secret keeps its entry")

	a.OAuthToken = "refreshed"
	require.NoError(t, loaded.Save())
	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	_, a, ok = reloaded.ActiveAccount("wiki")
	require.True(t, ok)
	assert.Equal(t, "refreshed", a.OAuthToken)
	assert.NotEqual(t, ref, a.CredentialRef, "a changed secret moves to a new entry")
	_, err = keyring.Get(keyringService, ref)
	assert.ErrorIs(t, err, keyring.ErrNotFound)
}

func failConfigWrite(t *testing.T) {
	writeConfigFile = func(string, []byte) error { return errors.New("disk full") }
	t.Cleanup(func() { writeConfigFile = writeFile })
}

func keyringEntries(t *testing.T, c *Config) []string {
	t.Helper()
	var refs []string
	for ref := range c.keyring {
		if _, err := keyring.Get(keyringService, ref); err == nil {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	return refs
}

func TestFailedSaveRemovesNewKeyringEntries(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)
	c.Login("wiki", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "tok"})
	require.NoError(t, c.Save())
	ref := credentialRef("wiki", "Alice")

	var created []string
	setKeyring = func(service, user, secret string) error {
		created = append(created, user)
		return keyringSet(service, user, secret)
	}
	t.Cleanup(func() { setKeyring = keyringSet })
	_, a, _ := c.ActiveAccount("wiki")
	a.OAuthToken = "refreshed"
	failConfigWrite(t)
	for range 2 {
		require.Error(t, c.Save())
	}
	require.Len(t, created, 2, "each failed save wrote its own entry")
	assert.NotEqual(t, created[0], created[1])
	for _, r := range created {
		assert.NotEqual(t, ref, r)
		_, err = keyring.Get(keyringService, r)
		assert.ErrorIs(t, err, keyring.ErrNotFound, "a failed save removes the entry it created")
	}
	data, err := keyring.Get(keyringService, ref)
	require.NoError(t, err)
	assert.Contains(t, data, `"tok"`, "the saved config's entry is untouched")

	writeConfigFile = writeFile
	require.NoError(t, c.Save())
	assert.Equal(t, []string{a.CredentialRef}, keyringEntries(t, c), "only the saved entry is left")
	_, err = keyring.Get(keyringService, ref)
	assert.ErrorIs(t, err, keyring.ErrNotFound)
	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	_, a, _ = reloaded.ActiveAccount("wiki")
	assert.Equal(t, "refreshed", a.OAuthToken)
}

func TestSaveRefusesConfigChangedByAnotherCommand(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)
	c.Login("wiki", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "k1"})
	require.NoError(t, c.Save())

	a, err := LoadDir(dir)
	require.NoError(t, err)
	b, err := LoadDir(dir)
	require.NoError(t, err)
	_, account, _ := b.ActiveAccount("wiki")
	account.OAuthToken = "k2"
	require.NoError(t, b.Save())

	require.NoError(t, a.Switch("wiki", "Alice"))
	assert.ErrorIs(t, a.Save(), ErrChanged)
	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	_, account, ok := reloaded.ActiveAccount("wiki")
	require.True(t, ok)
	assert.Equal(t, "k2", account.OAuthToken, "the other command's credentials stay")
}

func TestUpdateHoldsTheLockFromReadToSave(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)
	c.Login("wiki", "Alice", &Account{Auth: AuthOAuth2, OAuthToken: "old", InsecureStorage: true})
	require.NoError(t, c.Save())
	other, err := LoadDir(dir)
	require.NoError(t, err)

	done := make(chan error, 1)
	require.NoError(t, Update(dir, func(c *Config) error {
		go func() {
			other.Context = "elsewhere"
			done <- other.Save()
		}()
		select {
		case err := <-done:
			return fmt.Errorf("another save finished inside Update: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		_, a, _ := c.ActiveAccount("wiki")
		a.OAuthToken = "new"
		return nil
	}))
	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrChanged, "the waiting save sees the updated config")
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting save did not finish after Update")
	}

	reloaded, err := LoadDir(dir)
	require.NoError(t, err)
	_, a, _ := reloaded.ActiveAccount("wiki")
	assert.Equal(t, "new", a.OAuthToken)
	assert.Equal(t, "wiki", reloaded.Context)

	assert.ErrorIs(t, Update(dir, func(c *Config) error {
		c.Context = "ignored"
		return ErrChanged
	}), ErrChanged)
	reloaded, err = LoadDir(dir)
	require.NoError(t, err)
	assert.Equal(t, "wiki", reloaded.Context, "a failed change saves nothing")
}

func TestSaveLockFileIsHidden(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadDir(dir)
	require.NoError(t, err)
	c.Context = "wiki"
	require.NoError(t, c.Save())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.ElementsMatch(t, []string{configFile, "." + configFile + ".lock"}, names)
}

func TestSaveOmitsDefaultAPIAndDropsPageURLKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte(`version: 1
farms:
  - name: docs
    sites:
      - host: wiki.example.org
        api: https://wiki.example.org/w/api.php
        server: https://wiki.example.org
        script: /w/index.php
        articlepath: /wiki/$1
      - host: other.example.org
        api: https://other.example.org/docs/api.php
      - host: '*.example.net'
        api: https://{host}/w/api.php
      - host: '*.example.com'
        api: https://{host}/api.php
`), 0o600))
	c, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Equal(t, "https://wiki.example.org/w/api.php", c.Farm("docs").Sites[0].API, "loaded values stay as written")
	c.Context = "docs"
	require.NoError(t, c.Save())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, `version: 1
context: docs
farms:
  - name: docs
    sites:
      - host: wiki.example.org
      - host: other.example.org
        api: https://other.example.org/docs/api.php
      - host: '*.example.net'
      - host: '*.example.com'
        api: https://{host}/api.php
`, string(data))
	assert.Equal(t, "https://wiki.example.org/w/api.php", c.Farm("docs").Sites[0].API, "saving leaves the loaded config alone")
}

func TestPageURLKeepsTheQueryOfTheAPI(t *testing.T) {
	s := &Site{API: "https://wiki.example.org/w/api.php?wiki=docs"}
	assert.Equal(t, "https://wiki.example.org/w/index.php?title=Main_Page&wiki=docs", s.PageURL("Main_Page"))
	assert.Equal(t, "https://wiki.example.org/w/index.php?wiki=docs", s.IndexURL(nil))
	s = &Site{API: "https://wiki.example.org/w/api.php"}
	assert.Equal(t, "https://wiki.example.org/w/index.php?title=Special%3AVersion", s.PageURL("Special:Version"))
	assert.Equal(t, "https://wiki.example.org/w/index.php", s.IndexURL(nil))
	assert.Equal(t, "http://wiki.example.org:8080/index.php?title=A+B", (&Site{API: "http://wiki.example.org:8080/api.php"}).PageURL("A B"))
	assert.Equal(t, "https://wiki.example.org/w/index.php?title=Main_Page", (&Site{API: "https://wiki.example.org/w/api.php/"}).PageURL("Main_Page"), "a trailing slash is not a directory")
	assert.Equal(t, "https://wiki.example.org/a%2Fb/index.php?title=Main_Page", (&Site{API: "https://wiki.example.org/a%2Fb/api.php"}).PageURL("Main_Page"), "the script path keeps its escaping")
	assert.Equal(t, "https://wiki.example.org/index.php", (&Site{API: "https://wiki.example.org"}).IndexURL(nil))
}

func TestSaveKeepsExplicitAPIOfPattern(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	old := "version: 1\nfarms:\n  - name: patterns\n    sites:\n      - host: '*.example.net'\n        api: https://*.example.net/w/api.php\n"
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
	c, err := LoadDir(dir)
	require.NoError(t, err)
	require.NoError(t, c.Save())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, old, string(data), "only https://{host}/w/api.php is the default of a pattern")
}
