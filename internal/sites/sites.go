// Package sites resolves the names --wiki accepts to a site: a site the user
// added, a built-in site, or a host that was not added.
package sites

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"

	"github.com/mwcli/mwcli/internal/config"
	"gopkg.in/yaml.v3"
)

//go:embed builtin.yml
var builtinYAML []byte

var builtinFarms = func() map[string]*config.Farm {
	var f struct {
		Farms map[string]*config.Farm `yaml:"farms"`
	}
	if err := yaml.Unmarshal(builtinYAML, &f); err != nil {
		panic("builtin.yml: " + err.Error())
	}
	return f.Farms
}()

var builtin = func() map[string]*config.Site {
	wikis := make(map[string]*config.Site)
	for _, farm := range builtinFarms {
		if farm == nil {
			continue
		}
		for _, wiki := range farm.Sites {
			if IsPattern(wiki.Host) {
				continue
			}
			wikis[strings.ToLower(wiki.Host)] = &config.Site{API: farmSiteAPI(wiki), Aliases: wiki.Aliases}
		}
	}
	return wikis
}()

var builtinFarm = func() map[string]string {
	m := map[string]string{}
	for farm, f := range builtinFarms {
		if f == nil {
			continue
		}
		for _, wiki := range f.Sites {
			if IsPattern(wiki.Host) {
				continue
			}
			m[farmSiteAPI(wiki)] = farm
		}
	}
	return m
}()

func farmSiteAPI(w config.FarmSite) string {
	if w.API != "" {
		return w.API
	}
	return config.DefaultAPI(w.Host)
}

func defaultFarmSite(siteName string, wikis []config.FarmSite) (config.FarmSite, bool) {
	if siteName != "" {
		for _, w := range wikis {
			if IsPattern(w.Host) {
				continue
			}
			if strings.EqualFold(w.Host, siteName) || farmSiteAPI(w) == siteName {
				return w, true
			}
			for _, alias := range w.Aliases {
				if strings.EqualFold(alias, siteName) {
					return w, true
				}
			}
		}
		if strings.Contains(siteName, ".") {
			for _, w := range wikis {
				if IsPattern(w.Host) && CheckPattern(w.Host) == nil && matches(w.Host, siteName) {
					return config.FarmSite{Host: strings.ToLower(siteName), API: patternAPI(w, siteName)}, true
				}
			}
		}
	}
	for _, w := range wikis {
		if !IsPattern(w.Host) {
			return w, true
		}
	}
	return config.FarmSite{}, false
}

// Builtin returns the built-in sites by name.
func Builtin() map[string]*config.Site { return builtin }

// IsFarmName reports whether name is reserved for a built-in or user farm.
func IsFarmName(cfg *config.Config, name string) bool {
	if _, ok := builtinFarmName[strings.ToLower(name)]; ok {
		return true
	}
	if cfg == nil {
		return false
	}
	for farm, f := range cfg.Farms {
		if f != nil && strings.EqualFold(farm, name) {
			return true
		}
	}
	return false
}

// IsBuiltinFarmName reports whether name is reserved for a built-in farm.
func IsBuiltinFarmName(name string) bool {
	_, ok := builtinFarmName[strings.ToLower(name)]
	return ok
}

func builtinFarmByName(name string) (string, *config.Farm, bool) {
	for farm, f := range builtinFarms {
		if f != nil && strings.EqualFold(farm, name) {
			return farm, f, true
		}
	}
	return "", nil, false
}

// FarmAPI returns a registered validation API for a farm login key.
func FarmAPI(cfg *config.Config, name string) string {
	var uf *config.Farm
	if cfg != nil {
		for farm, f := range cfg.Farms {
			if f != nil && strings.EqualFold(farm, name) {
				uf = f
				if len(f.Sites) > 0 {
					if w, ok := defaultFarmSite(f.Site, f.Sites); ok {
						return farmSiteAPI(w)
					}
				}
				break
			}
		}
	}
	if _, bf, ok := builtinFarmByName(name); ok {
		target := bf.Site
		if uf != nil && uf.Site != "" {
			target = uf.Site
		}
		if w, ok := defaultFarmSite(target, bf.Sites); ok {
			return farmSiteAPI(w)
		}
	}
	return ""
}

var builtinFarmName = func() map[string]struct{} {
	m := map[string]struct{}{}
	for farm := range builtinFarms {
		m[strings.ToLower(farm)] = struct{}{}
	}
	return m
}()

// Kind says where a resolved site comes from.
type Kind int

const (
	// Added is a site in config.yml.
	Added Kind = iota
	// BuiltIn is a site of builtin.yml.
	BuiltIn
	// Unregistered is a host that is neither, used at https://HOST/w/api.php.
	Unregistered
)

// Resolved is a site and its name. Logins are stored under Name.
type Resolved struct {
	Name     string
	LoginKey string
	Site     *config.Site
	Kind     Kind
}

func resolved(cfg *config.Config, name string, site *config.Site, kind Kind) Resolved {
	key := name
	if kind == Unregistered {
		key = "api:" + site.API
		return Resolved{Name: name, LoginKey: key, Site: site, Kind: kind}
	}
	if cfg != nil {
		for farm, f := range cfg.Farms {
			if f == nil {
				continue
			}
			for _, wiki := range f.Sites {
				if IsPattern(wiki.Host) {
					continue
				}
				if farmSiteAPI(wiki) == site.API {
					key = farm
				}
			}
		}
	}
	if farm := builtinFarm[site.API]; farm != "" {
		key = farm
	}
	return Resolved{Name: name, LoginKey: key, Site: site, Kind: kind}
}

// Lookup resolves name: an added site by name or alias, a built-in site by name
// or alias, an added or built-in site whose API is on that host, else the host
// itself when name looks like one.
func Lookup(cfg *config.Config, name string) (Resolved, error) {
	if err := checkPatterns(cfg); err != nil {
		return Resolved{}, err
	}
	name = strings.TrimSpace(name)
	if strings.Contains(name, "://") {
		return ForAPI(cfg, name)
	}
	if r, ok := byFarm(cfg, name); ok {
		return r, nil
	}
	if s, ok := builtin[strings.ToLower(name)]; ok {
		return resolved(cfg, strings.ToLower(name), s, BuiltIn), nil
	}
	if r, ok := byAlias(builtin, name, BuiltIn); ok {
		return resolved(cfg, r.Name, r.Site, r.Kind), nil
	}
	if !strings.Contains(name, ".") {
		if bfName, bf, ok := builtinFarmByName(name); ok {
			if w, ok := defaultFarmSite(bf.Site, bf.Sites); ok {
				return Resolved{Name: strings.ToLower(w.Host), LoginKey: bfName, Site: farmSite(w), Kind: BuiltIn}, nil
			}
		}
		return Resolved{}, fmt.Errorf("unknown site %q; add it with `mw site add %s URL`, or give a host name", name, name)
	}
	host := strings.ToLower(name)
	if r, ok := byHost(builtin, host, BuiltIn); ok {
		return resolved(cfg, r.Name, r.Site, r.Kind), nil
	}
	if r, ok := byPattern(cfg, host); ok {
		return r, nil
	}
	return resolved(cfg, host, &config.Site{API: config.DefaultAPI(host)}, Unregistered), nil
}

// ForAPI resolves an API URL: the added or built-in site with that API, else
// an unregistered site named after its host. When a site of that name exists
// with another API, such as another path of the host, the unregistered site is
// named by the URL itself, which no login can have, so the logins of the
// existing site are never sent to it.
func ForAPI(cfg *config.Config, api string) (Resolved, error) {
	if err := checkPatterns(cfg); err != nil {
		return Resolved{}, err
	}
	host, err := config.HostOf(api)
	if err != nil {
		return Resolved{}, err
	}
	for _, farm := range sortedFarmNames(cfg.Farms) {
		f := cfg.Farms[farm]
		for _, wiki := range f.Sites {
			if IsPattern(wiki.Host) {
				continue
			}
			endpoint := farmSiteAPI(wiki)
			if endpoint == api {
				name := strings.ToLower(wiki.Host)
				if farmHasHost(f.Sites, wiki.Host) {
					if len(wiki.Aliases) > 0 {
						name = wiki.Aliases[0]
					} else {
						name = endpoint
					}
				}
				return Resolved{Name: name, LoginKey: farm, Site: &config.Site{API: endpoint, Aliases: wiki.Aliases}, Kind: Added}, nil
			}
		}
	}
	for _, n := range sortedNames(builtin) {
		if builtin[n].API == api {
			return resolved(cfg, n, builtin[n], BuiltIn), nil
		}
	}
	if r, ok := patternForAPI(cfg, api); ok {
		return r, nil
	}
	name := strings.ToLower(host)
	if _, taken := builtin[name]; taken {
		name = api
	}
	return resolved(cfg, name, &config.Site{API: api}, Unregistered), nil
}

func farmHasHost(wikis []config.FarmSite, host string) bool {
	count := 0
	for _, wiki := range wikis {
		if strings.EqualFold(wiki.Host, host) {
			count++
		}
	}
	return count > 1
}

func sortedFarmNames(farms map[string]*config.Farm) []string {
	names := make([]string, 0, len(farms))
	for name, f := range farms {
		if f != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func byAlias(m map[string]*config.Site, name string, kind Kind) (Resolved, bool) {
	for _, n := range sortedNames(m) {
		for _, a := range m[n].Aliases {
			if strings.EqualFold(a, name) {
				return resolved(nil, n, m[n], kind), true
			}
		}
	}
	return Resolved{}, false
}

// byHost finds the one site whose API is on host. Two sites on one host, such
// as wikis under different paths, are ambiguous and match neither.
func byHost(m map[string]*config.Site, host string, kind Kind) (Resolved, bool) {
	var found []string
	for _, n := range sortedNames(m) {
		if h, err := config.HostOf(m[n].API); err == nil && strings.EqualFold(h, host) {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		return Resolved{}, false
	}
	return resolved(nil, found[0], m[found[0]], kind), true
}

func sortedNames(m map[string]*config.Site) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func byFarm(cfg *config.Config, name string) (Resolved, bool) {
	if cfg == nil {
		return Resolved{}, false
	}
	for _, farm := range sortedFarmNames(cfg.Farms) {
		for _, wiki := range cfg.Farms[farm].Sites {
			if IsPattern(wiki.Host) {
				continue
			}
			matched := strings.EqualFold(name, wiki.Host)
			for _, alias := range wiki.Aliases {
				matched = matched || strings.EqualFold(name, alias)
			}
			if matched {
				return Resolved{Name: name, LoginKey: farm, Site: farmSite(wiki), Kind: Added}, true
			}
		}
	}
	if !strings.Contains(name, ".") {
		for _, farm := range sortedFarmNames(cfg.Farms) {
			if !strings.EqualFold(name, farm) {
				continue
			}
			f := cfg.Farms[farm]
			if len(f.Sites) > 0 {
				if w, ok := defaultFarmSite(f.Site, f.Sites); ok {
					return Resolved{Name: name, LoginKey: farm, Site: farmSite(w), Kind: Added}, true
				}
			} else if bfName, bf, ok := builtinFarmByName(farm); ok && f.Site != "" {
				if w, ok := defaultFarmSite(f.Site, bf.Sites); ok {
					return Resolved{Name: strings.ToLower(w.Host), LoginKey: bfName, Site: farmSite(w), Kind: BuiltIn}, true
				}
			}
		}
	}
	return Resolved{}, false
}

func farmSite(w config.FarmSite) *config.Site {
	return &config.Site{API: farmSiteAPI(w), Aliases: w.Aliases, Server: w.Server, Script: w.Script, ArticlePath: w.ArticlePath}
}
