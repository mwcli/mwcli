package sites

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mwcli/mwcli/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFarmLookupAndAPIIsolation(t *testing.T) {
	cfg := &config.Config{
		Farms: []*config.Farm{
			{Name: "docs", Sites: []config.FarmSite{{Host: "wiki.example.org", Aliases: []string{"handbook"}, API: "https://wiki.example.org/docs/api.php"}}},
		},
	}
	r, err := Lookup(cfg, "handbook")
	require.NoError(t, err)
	assert.Equal(t, "docs", r.LoginKey)
	assert.Equal(t, "https://wiki.example.org/docs/api.php", r.Site.API)
	r, err = ForAPI(cfg, "https://wiki.example.org/docs/api.php")
	require.NoError(t, err)
	assert.Equal(t, "docs", r.LoginKey)

	r, err = ForAPI(cfg, "https://wiki.example.org/other/api.php")
	require.NoError(t, err)
	assert.Equal(t, "api:https://wiki.example.org/other/api.php", r.LoginKey)
}

func TestBuiltinFarmLoginKeyRequiresExactAPI(t *testing.T) {
	cfg := &config.Config{}
	r, err := Lookup(cfg, "commons")
	require.NoError(t, err)
	assert.Equal(t, "wikimedia", r.LoginKey)

	r, err = ForAPI(cfg, "https://commons.wikimedia.org/other/api.php")
	require.NoError(t, err)
	assert.Equal(t, "api:https://commons.wikimedia.org/other/api.php", r.LoginKey)
}

func TestFarmNamesAreReserved(t *testing.T) {
	cfg := &config.Config{Farms: []*config.Farm{{Name: "custom"}}}
	assert.True(t, IsFarmName(cfg, "wikimedia"))
	assert.True(t, IsFarmName(cfg, "custom"))
	assert.False(t, IsFarmName(cfg, "standalone"))
}

func TestUnregisteredHostCannotSelectSameNamedFarm(t *testing.T) {
	cfg := &config.Config{Farms: []*config.Farm{{Name: "unrelated.example.org", Sites: []config.FarmSite{{Host: "wiki.example.org"}}}}}
	r, err := Lookup(cfg, "unrelated.example.org")
	require.NoError(t, err)
	assert.Equal(t, "api:https://unrelated.example.org/w/api.php", r.LoginKey)
}

func TestFarmAliasKeepsSelectedAPIIdentity(t *testing.T) {
	cfg := &config.Config{Farms: []*config.Farm{
		{Name: "multi", Sites: []config.FarmSite{
			{Host: "wiki.example.org", Aliases: []string{"first"}, API: "https://wiki.example.org/one/api.php"},
			{Host: "wiki.example.org", Aliases: []string{"second"}, API: "https://wiki.example.org/two/api.php"},
		}},
	}}
	selected, err := Lookup(cfg, "second")
	require.NoError(t, err)
	cfg.Context = selected.Name
	restored, err := Lookup(cfg, cfg.Context)
	require.NoError(t, err)
	assert.Equal(t, "https://wiki.example.org/two/api.php", restored.Site.API)
}

func TestAPIURLDefaultDisambiguatesBuiltinHost(t *testing.T) {
	api := "https://commons.wikimedia.org/other/api.php"
	cfg := &config.Config{Farms: []*config.Farm{{Name: "custom", Sites: []config.FarmSite{{Host: "commons.wikimedia.org", API: api}}}}}
	selected, err := ForAPI(cfg, api)
	require.NoError(t, err)
	cfg.Context = api
	restored, err := Lookup(cfg, cfg.Context)
	require.NoError(t, err)
	assert.Equal(t, api, restored.Site.API)
	assert.Equal(t, "custom", restored.LoginKey)
	assert.Equal(t, selected.LoginKey, restored.LoginKey)
}

func TestFarmDefaultSiteSelection(t *testing.T) {
	// Built-in wikimedia farm defaults to foundation.wikimedia.org; wikipedia and foundation keep their aliases.
	assert.Equal(t, "https://foundation.wikimedia.org/w/api.php", FarmAPI(nil, "wikimedia"))
	r, err := Lookup(nil, "wikimedia")
	require.NoError(t, err)
	assert.Equal(t, Resolved{Name: "foundation.wikimedia.org", LoginKey: "wikimedia", Site: &config.Site{API: "https://foundation.wikimedia.org/w/api.php", Aliases: []string{"foundation"}}, Kind: BuiltIn}, r)
	r, err = Lookup(nil, "wikipedia")
	require.NoError(t, err)
	assert.Equal(t, "https://en.wikipedia.org/w/api.php", r.Site.API)
	r, err = Lookup(nil, "foundation")
	require.NoError(t, err)
	assert.Equal(t, Resolved{Name: "foundation.wikimedia.org", LoginKey: "wikimedia", Site: &config.Site{API: "https://foundation.wikimedia.org/w/api.php", Aliases: []string{"foundation"}}, Kind: BuiltIn}, r)

	// Explicit site overrides the default on a user farm (by alias or host) and falls back to first non-pattern site.
	cfg := &config.Config{Farms: []*config.Farm{
		{
			Name: "docs",
			Site: "handbook",
			Sites: []config.FarmSite{
				{Host: "*.docs.example", API: "https://{host}/api.php"},
				{Host: "docs.example", API: "https://docs.example/w/api.php"},
				{Host: "wiki.example.org", Aliases: []string{"handbook"}, API: "https://wiki.example.org/docs/api.php"},
			},
		},
		{
			Name: "wikimedia",
			Site: "kowiki",
		},
	}}
	r, err = Lookup(cfg, "docs")
	require.NoError(t, err)
	assert.Equal(t, "https://wiki.example.org/docs/api.php", r.Site.API)
	assert.Equal(t, "https://wiki.example.org/docs/api.php", FarmAPI(cfg, "docs"))

	cfg.Farm("docs").Site = ""
	r, err = Lookup(cfg, "docs")
	require.NoError(t, err)
	assert.Equal(t, "https://docs.example/w/api.php", r.Site.API)
	assert.Equal(t, "https://docs.example/w/api.php", FarmAPI(cfg, "docs"))

	// Built-in farm site override via alias or pattern host.
	r, err = Lookup(cfg, "wikimedia")
	require.NoError(t, err)
	assert.Equal(t, "ko.wikipedia.org", r.Name)
	assert.Equal(t, "https://ko.wikipedia.org/w/api.php", r.Site.API)
	assert.Equal(t, "https://ko.wikipedia.org/w/api.php", FarmAPI(cfg, "wikimedia"))

	cfg.Farm("wikimedia").Site = "fr.wikipedia.org"
	r, err = Lookup(cfg, "wikimedia")
	require.NoError(t, err)
	assert.Equal(t, "fr.wikipedia.org", r.Name)
	assert.Equal(t, "https://fr.wikipedia.org/w/api.php", r.Site.API)
}

func TestForAPIKeepsVersion0FarmAfterMigration(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yml"), []byte(`farms:
  zeta:
    - host: wiki.example.org
  alpha:
    - host: wiki.example.org
      aliases: [alpha-wiki]
logins:
  zeta:
    user: Zed
    users:
      Zed:
        auth: session
  alpha:
    user: Al
    users:
      Al:
        auth: session
`), 0o600))
	cfg, err := config.LoadDir(dir)
	require.NoError(t, err)
	r, err := ForAPI(cfg, "https://wiki.example.org/w/api.php")
	require.NoError(t, err)
	assert.Equal(t, "alpha", r.LoginKey, "version 0 took the first farm by name")
	user, _, ok := cfg.ActiveAccount(r.LoginKey)
	require.True(t, ok)
	assert.Equal(t, "Al", user)
}
