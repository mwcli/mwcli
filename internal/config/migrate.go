package config

import (
	"fmt"
	"os"
	"sort"

	"gopkg.in/yaml.v3"
)

// Version is the current format of config.yml.
//
// Version 0 had no version key. It kept the endpoints of each farm in a map
// from farm name to sites, and the accounts in a separate logins map from farm
// name to the active user and a map from user name to account. Version 1 keeps
// both in one ordered list of farms. mw 0.6.0 wrote version 1 without the key.
const Version = 1

// fileVersion returns the format of config.yml contents b. The top-level map
// is decoded, so a key given through a YAML merge key counts.
func fileVersion(b []byte) (int, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return 0, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return Version, nil
	}
	var root map[string]yaml.Node
	if err := doc.Content[0].Decode(&root); err != nil {
		return 0, err
	}
	_, logins := root["logins"]
	farms, ok := root["farms"]
	v0 := logins || ok && resolveAlias(&farms).Kind == yaml.MappingNode
	if node, ok := root["version"]; ok {
		value := resolveAlias(&node)
		var v int
		if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!int" || value.Decode(&v) != nil || v < 0 {
			return 0, fmt.Errorf("invalid version %q", value.Value)
		}
		// Saving would drop the version 0 entries this mw does not read.
		if v0 && v >= 1 && v <= Version {
			return 0, fmt.Errorf("version %d has logins or a map of farms, which are version 0; remove version: to convert the file, or fix it", v)
		}
		return v, nil
	}
	if v0 {
		return 0, nil
	}
	return Version, nil
}

// hasAccount reports whether users has an account.
func hasAccount(users map[string]*Account) bool {
	for _, a := range users {
		if a != nil {
			return true
		}
	}
	return false
}

// resolveAlias returns the node an alias such as *farms points at.
func resolveAlias(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

// migrate returns config.yml contents b in the current format. Older contents
// are converted and saved, and the old file is kept as config.yml.v<N>.bak.
// locked tells whether the caller holds the lock.
func (c *Config) migrate(b []byte, locked bool) ([]byte, error) {
	v, err := fileVersion(b)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", c.Path(), err)
	}
	if v > Version {
		return nil, fmt.Errorf("%s is version %d, newer than this mw supports (%d); upgrade mw", c.Path(), v, Version)
	}
	if v == Version {
		return b, nil
	}
	if !locked {
		unlock, err := lockDir(c.Dir)
		if err != nil {
			return nil, err
		}
		defer unlock()
		// Another mw command may have migrated it while we waited.
		if b, err = os.ReadFile(c.Path()); err != nil {
			return nil, err
		}
		if v, err = fileVersion(b); err != nil {
			return nil, fmt.Errorf("parse %s: %w", c.Path(), err)
		}
		if v == Version {
			return b, nil
		}
	}
	if v != 0 {
		return nil, fmt.Errorf("%s is version %d, which this mw cannot read", c.Path(), v)
	}
	migrated, err := migrateV0(b)
	if err != nil {
		return nil, fmt.Errorf("migrate %s from version 0: %w", c.Path(), err)
	}
	backup := fmt.Sprintf("%s.v%d.bak", c.Path(), v)
	if err := writeFile(backup, b); err != nil {
		return nil, err
	}
	if err := writeConfigFile(c.Path(), migrated); err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "Migrated %s to version %d; the previous file is %s\n", c.Path(), Version, backup)
	return migrated, nil
}

// migrateV0 converts version 0 contents to the current format. Version 0
// looked up an API in the farms sorted by name, and version 1 looks in the
// order listed, so the farms are sorted by name to keep which farm, and so
// which account, a request uses. Users are sorted by name too, as version 0
// kept them in a map. Farms and logins are matched by exact name, as in
// version 0; names that differ only in case are refused by the check below.
// A login with two users that are one name now, such as Jane Doe and
// Jane_Doe, is refused rather than keeping the credentials of one of them.
// A login whose user names none of its accounts, which version 0 left
// without an active account, is refused instead of making its first account
// active. Credential references stay, so accounts in the system keyring keep working.
// The result is checked as LoadDir checks it, so a file that would not load is
// not written.
func migrateV0(b []byte) ([]byte, error) {
	var old struct {
		Context string                `yaml:"context"`
		Farms   map[string][]FarmSite `yaml:"farms"`
		Logins  map[string]*struct {
			User  string              `yaml:"user"`
			Users map[string]*Account `yaml:"users"`
		} `yaml:"logins"`
	}
	if err := yaml.Unmarshal(b, &old); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(old.Farms)+len(old.Logins))
	for name := range old.Farms {
		names = append(names, name)
	}
	for name := range old.Logins {
		if _, ok := old.Farms[name]; !ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	c := &Config{Version: Version, Context: old.Context}
	for _, name := range names {
		f := &Farm{Name: name}
		for _, w := range old.Farms[name] {
			f.Sites = append(f.Sites, w.withoutDefaultAPI())
		}
		if login := old.Logins[name]; login != nil {
			// Version 0 used no account when user was empty or named no
			// account, and version 1 would use the first one.
			if a := login.Users[login.User]; a == nil && hasAccount(login.Users) {
				return nil, fmt.Errorf("login %q has no active account; set user: to one of its users, or remove the users it should not use, and run mw again", name)
			}
			f.User = login.User
			users := make([]string, 0, len(login.Users))
			for user := range login.Users {
				users = append(users, user)
			}
			sort.Strings(users)
			seen := make(map[string]string, len(users))
			for _, user := range users {
				if login.Users[user] == nil {
					continue
				}
				// Version 0 kept Jane Doe and Jane_Doe apart; version 1 merges
				// them into one account and keeps the credentials of one.
				key := NormalizeUsername(user)
				if other, ok := seen[key]; ok {
					return nil, fmt.Errorf("login %q has users %q and %q, which are now one account; remove the one it should not keep and run mw again", name, other, user)
				}
				seen[key] = user
			}
			for _, user := range users {
				if a := login.Users[user]; a != nil {
					a.Username = user
					f.Users = append(f.Users, a)
				}
			}
			if len(f.Users) > 0 && f.User == f.Users[0].Username {
				f.User = ""
			}
		}
		c.Farms = append(c.Farms, f)
	}
	b, err := encodeConfig(c)
	if err != nil {
		return nil, err
	}
	var check Config
	if err := yaml.Unmarshal(b, &check); err != nil {
		return nil, err
	}
	if _, err := cleanFarms(check.Farms); err != nil {
		return nil, fmt.Errorf("%w; fix it in the file and run mw again", err)
	}
	return b, nil
}
