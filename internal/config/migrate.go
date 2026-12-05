package config

import (
	"errors"
	"fmt"
	"os"
	"sort"

	"gopkg.in/yaml.v3"
)

// Version is the current format of config.yml.
//
// Version 1 had no version key. It kept the endpoints of each farm in a map
// from farm name to sites, and the accounts in a separate logins map from farm
// name to the active user and a map from user name to account. Version 2 keeps
// both in one ordered list of farms. mw 0.6.0 wrote version 2 without the key.
const Version = 2

// fileVersion returns the format of config.yml contents b.
func fileVersion(b []byte) (int, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return 0, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return Version, nil
	}
	root := doc.Content[0]
	v1 := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		switch key.Value {
		case "version":
			var v int
			if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!int" || value.Decode(&v) != nil || v < 1 {
				return 0, fmt.Errorf("invalid version %q", value.Value)
			}
			return v, nil
		case "logins":
			v1 = true
		case "farms":
			if value.Kind == yaml.MappingNode {
				v1 = true
			}
		}
	}
	if v1 {
		return 1, nil
	}
	return Version, nil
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
	if v != 1 {
		return nil, fmt.Errorf("%s is version %d, which this mw cannot read", c.Path(), v)
	}
	migrated, err := migrateV1(b)
	if err != nil {
		return nil, fmt.Errorf("migrate %s from version 1: %w", c.Path(), err)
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

// migrateV1 converts version 1 contents to the current format. Version 1
// looked up an API in the farms sorted by name, and version 2 looks in the
// order listed, so the farms are sorted by name to keep which farm, and so
// which account, a request uses. Credential references stay, so accounts in
// the system keyring keep working. The result is checked as LoadDir checks it,
// so a file that would not load is not written.
func migrateV1(b []byte) ([]byte, error) {
	var old struct {
		Context string    `yaml:"context"`
		Farms   yaml.Node `yaml:"farms"`
		Logins  yaml.Node `yaml:"logins"`
	}
	if err := yaml.Unmarshal(b, &old); err != nil {
		return nil, err
	}
	c := &Config{Version: Version, Context: old.Context}
	if err := eachEntry(&old.Farms, func(name string, value *yaml.Node) error {
		var sites []FarmSite
		if err := value.Decode(&sites); err != nil {
			return fmt.Errorf("farm %q: %w", name, err)
		}
		f := c.EnsureFarm(name)
		f.Sites = append(f.Sites, sites...)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := eachEntry(&old.Logins, func(name string, value *yaml.Node) error {
		var login struct {
			User  string    `yaml:"user"`
			Users yaml.Node `yaml:"users"`
		}
		if err := value.Decode(&login); err != nil {
			return fmt.Errorf("login %q: %w", name, err)
		}
		f := c.EnsureFarm(name)
		f.User = login.User
		return eachEntry(&login.Users, func(user string, value *yaml.Node) error {
			a := &Account{}
			if err := value.Decode(a); err != nil {
				return fmt.Errorf("login %q user %q: %w", name, user, err)
			}
			a.Username = user
			f.Users = append(f.Users, a)
			return nil
		})
	}); err != nil {
		return nil, err
	}
	sort.SliceStable(c.Farms, func(i, j int) bool { return c.Farms[i].Name < c.Farms[j].Name })
	for _, f := range c.Farms {
		if len(f.Users) > 0 && f.User == f.Users[0].Username {
			f.User = ""
		}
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

// eachEntry calls fn for each key of mapping node n in order. An empty or
// null node has no entries.
func eachEntry(n *yaml.Node, fn func(string, *yaml.Node) error) error {
	switch {
	case n.Kind == 0 || n.Tag == "!!null":
		return nil
	case n.Kind != yaml.MappingNode:
		return errors.New("expected a map")
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if err := fn(n.Content[i].Value, n.Content[i+1]); err != nil {
			return err
		}
	}
	return nil
}
