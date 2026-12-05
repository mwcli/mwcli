package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

const v0Config = `context: docs
farms:
  docs:
    - host: wiki.example.org
      aliases: [handbook]
  acme:
    - host: '*.acme.example'
      api: https://{host}/w/api.php
logins:
  docs:
    user: Carol
    users:
      Bob:
        auth: botpassword
        bot_name: Bob@mybot
        bot_password: secret
      Carol:
        auth: oauth2
        credential_ref: carol-ref
  wiki.example.net:
    user: Jane_Doe
    users:
      Jane_Doe:
        auth: session
        cookies:
          session: abc
`

func TestLoadMigratesVersion0(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, keyring.Set(keyringService, "carol-ref", `{"oauth_token":"carol-token"}`))
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte(v0Config), 0o600))

	c, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Equal(t, Version, c.Version)
	assert.Equal(t, "docs", c.Context)
	require.Len(t, c.Farms, 3)
	assert.Equal(t, []string{"acme", "docs", "wiki.example.net"}, []string{c.Farms[0].Name, c.Farms[1].Name, c.Farms[2].Name}, "sorted by name, as version 0 looked them up")
	assert.Equal(t, []FarmSite{{Host: "*.acme.example"}}, c.Farms[0].Sites, "the usual API is not kept")
	assert.Equal(t, []FarmSite{{Host: "wiki.example.org", Aliases: []string{"handbook"}}}, c.Farms[1].Sites)

	user, a, ok := c.ActiveAccount("docs")
	require.True(t, ok)
	assert.Equal(t, "Carol", user)
	assert.Equal(t, "carol-token", a.OAuthToken, "keyring credentials still load")
	assert.Equal(t, []string{"Carol", "Bob"}, c.Farm("docs").UserNames())
	bob := c.Farm("docs").Account("Bob")
	assert.Equal(t, "secret", bob.BotPassword)
	assert.True(t, bob.InsecureStorage, "plaintext credentials stay in config.yml")
	user, a, ok = c.ActiveAccount("wiki.example.net")
	require.True(t, ok)
	assert.Equal(t, "Jane Doe", user)
	assert.Equal(t, "abc", a.Cookies["session"])

	backup, err := os.ReadFile(path + ".v0.bak")
	require.NoError(t, err)
	assert.Equal(t, v0Config, string(backup))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "version: 1\n")
	assert.NotContains(t, string(data), "logins:")

	require.NoError(t, os.Remove(path+".v0.bak"))
	again, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Len(t, again.Farms, 3)
	assert.NoFileExists(t, path+".v0.bak", "a migrated file is not migrated again")
	require.NoError(t, again.Save(), "the migrated file is what was read")
}

func TestUpdateMigratesVersion0(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("farms:\n  docs:\n    - host: wiki.example.org\n"), 0o600))
	require.NoError(t, Update(dir, func(c *Config) error {
		c.Context = "docs"
		return nil
	}))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "version: 1\ncontext: docs\nfarms:\n  - name: docs\n    sites:\n      - host: wiki.example.org\n", string(data))
	assert.FileExists(t, path+".v0.bak")
}

func TestUnversionedVersion2IsNotMigrated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("context: docs\nfarms:\n  - name: docs\n    sites:\n      - host: wiki.example.org\n"), 0o600))
	c, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Len(t, c.Farms, 1)
	assert.NoFileExists(t, path+".v0.bak")
	require.NoError(t, c.Save())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "version: 1\n", "the next save adds the version")
}

func TestLoadRejectsNewerOrInvalidVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("version: 3\nfarms: {}\n"), 0o600))
	_, err := LoadDir(dir)
	assert.ErrorContains(t, err, "newer than this mw supports")

	for _, v := range []string{"two", "'1'", "0.9", "1.9", "-1", "[1]"} {
		require.NoError(t, os.WriteFile(path, []byte("version: "+v+"\n"), 0o600))
		_, err = LoadDir(dir)
		assert.ErrorContains(t, err, "invalid version", v)
		assert.NoFileExists(t, path+".v0.bak", v)
	}
}

func TestMigrationThatWouldNotLoadLeavesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	old := "farms:\n  bad farm:\n    - host: wiki.example.org\n"
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
	_, err := LoadDir(dir)
	assert.ErrorContains(t, err, `invalid farm name "bad farm"`)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, old, string(data))
	assert.NoFileExists(t, path+".v0.bak")
}

func TestMigrationRefusesFarmsDifferingOnlyInCase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	old := `farms:
  Wiki:
    - host: one.example.org
  wiki:
    - host: two.example.org
logins:
  Wiki:
    user: Alice
    users:
      Alice:
        auth: session
  wiki:
    user: Bob
    users:
      Bob:
        auth: session
`
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
	_, err := LoadDir(dir)
	assert.ErrorContains(t, err, "duplicate farm")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, old, string(data))
	assert.NoFileExists(t, path+".v0.bak")
}

func TestVersionAndVersion0EntriesThroughMergeKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("<<: {version: 3}\nfarms: []\n"), 0o600))
	_, err := LoadDir(dir)
	assert.ErrorContains(t, err, "newer than this mw supports")
	require.NoError(t, os.WriteFile(path, []byte("<<: {version: 1.5}\n"), 0o600))
	_, err = LoadDir(dir)
	assert.ErrorContains(t, err, "invalid version")

	require.NoError(t, os.WriteFile(path, []byte(`base: &users
  Alice:
    auth: session
    cookies: {session: abc}
sites: &sites
  docs:
    - host: wiki.example.org
farms:
  <<: *sites
logins:
  docs:
    user: Alice
    users:
      <<: *users
      Bob:
        auth: session
`), 0o600))
	c, err := LoadDir(dir)
	require.NoError(t, err)
	f := c.Farm("docs")
	require.NotNil(t, f)
	assert.Equal(t, []FarmSite{{Host: "wiki.example.org"}}, f.Sites)
	assert.Equal(t, []string{"Alice", "Bob"}, f.UserNames())
	user, a, ok := c.ActiveAccount("docs")
	require.True(t, ok)
	assert.Equal(t, "Alice", user)
	assert.Equal(t, "abc", a.Cookies["session"])
	assert.Nil(t, f.Account("<<"))
}

func TestFarmsThroughAliasAreDetected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("base: &farms {docs: [{host: wiki.example.org}]}\nfarms: *farms\n"), 0o600))
	c, err := LoadDir(dir)
	require.NoError(t, err)
	require.NotNil(t, c.Farm("docs"))
	assert.Equal(t, []FarmSite{{Host: "wiki.example.org"}}, c.Farm("docs").Sites)
	assert.FileExists(t, path+".v0.bak", "a map of farms through an alias is version 0")

	require.NoError(t, os.Remove(path+".v0.bak"))
	require.NoError(t, os.WriteFile(path, []byte("base: &farms [{name: docs, sites: [{host: wiki.example.org}]}]\nfarms: *farms\n"), 0o600))
	c, err = LoadDir(dir)
	require.NoError(t, err)
	require.NotNil(t, c.Farm("docs"))
	assert.NoFileExists(t, path+".v0.bak", "a list of farms through an alias is version 1")

	require.NoError(t, os.WriteFile(path, []byte("v: &v 3\nversion: *v\n"), 0o600))
	_, err = LoadDir(dir)
	assert.ErrorContains(t, err, "newer than this mw supports", "a version through an alias counts")
}

func TestMigrationRefusesLoginWithoutActiveAccount(t *testing.T) {
	for name, login := range map[string]string{
		"no user":      "",
		"unknown user": "    user: Carol\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, configFile)
			old := "farms:\n  docs:\n    - host: wiki.example.org\nlogins:\n  docs:\n" + login + "    users:\n      Alice:\n        auth: session\n      Bob:\n        auth: session\n"
			require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
			_, err := LoadDir(dir)
			assert.ErrorContains(t, err, `login "docs" has no active account`)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, old, string(data))
			assert.NoFileExists(t, path+".v0.bak")
		})
	}

	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	require.NoError(t, os.WriteFile(path, []byte("logins:\n  docs:\n    users: {}\n"), 0o600))
	_, err := LoadDir(dir)
	assert.NoError(t, err, "a login with no accounts needs no active one")
}

func TestMigrationRefusesUsersThatAreOneName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, configFile)
	old := `logins:
  docs:
    user: Jane Doe
    users:
      Jane Doe:
        auth: oauth2
        oauth_token: spaces
      Jane_Doe:
        auth: oauth2
        oauth_token: underscores
`
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
	_, err := LoadDir(dir)
	assert.ErrorContains(t, err, `login "docs" has users "Jane Doe" and "Jane_Doe", which are now one account`)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, old, string(data))
	assert.NoFileExists(t, path+".v0.bak")
}

func TestCurrentVersionWithVersion0EntriesIsRefused(t *testing.T) {
	for name, old := range map[string]string{
		"logins":       "version: 1\nlogins:\n  docs:\n    user: Alice\n    users:\n      Alice:\n        auth: session\n        cookies: {session: abc}\n",
		"map of farms": "version: 1\nfarms:\n  docs:\n    - host: wiki.example.org\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, configFile)
			require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
			_, err := LoadDir(dir)
			assert.ErrorContains(t, err, "version 1 has logins or a map of farms")
			err = Update(dir, func(c *Config) error {
				c.Context = "en.wikipedia.org"
				return nil
			})
			assert.ErrorContains(t, err, "version 1 has logins or a map of farms")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, old, string(data))
			assert.NoFileExists(t, path+".v0.bak")
		})
	}
}
