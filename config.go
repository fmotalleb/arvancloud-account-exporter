package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

type config struct {
	Accounts []accountConfig `yaml:"accounts"`
}

type accountConfig struct {
	Name          string           `yaml:"name"`
	APIKey        string           `yaml:"api_key"`
	APIKeyFile    string           `yaml:"api_key_file"`
	Regions       []string         `yaml:"regions"`
	IaaSV3Regions []string         `yaml:"iaas_v3_regions"`
	Containers    []containerScope `yaml:"containers"`
	Collectors    map[string]bool  `yaml:"collectors"`
	Detail        bool             `yaml:"detail"`
}

type containerScope struct {
	Zone      string `yaml:"zone"`
	Namespace string `yaml:"namespace"`
}

var scopeName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func loadConfig(path string, known map[string]bool) (config, error) {
	file, err := os.Open(path) // #nosec G304 -- path is the operator-selected config file.
	if err != nil {
		return config{}, err
	}
	defer file.Close()

	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	var cfg config
	if err := decoder.Decode(&cfg); err != nil {
		// YAML type errors can contain inline secrets.
		return config{}, errors.New("invalid exporter YAML (check keys and value types)")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return config{}, errors.New("expected a single YAML document")
	}
	if len(cfg.Accounts) == 0 {
		return config{}, errors.New("configure at least one account")
	}
	if err := cfg.validate(path, known); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func (cfg config) validate(path string, known map[string]bool) error {
	names := make(map[string]bool)
	for i := range cfg.Accounts {
		account := &cfg.Accounts[i]
		if account.Name == "" || strings.TrimSpace(account.Name) != account.Name || names[account.Name] {
			return fmt.Errorf("account %d needs a unique nonempty name", i+1)
		}
		names[account.Name] = true
		if err := account.validate(path, known); err != nil {
			return fmt.Errorf("account %q: %w", account.Name, err)
		}
	}
	return nil
}

func (a *accountConfig) validate(path string, known map[string]bool) error {
	if (a.APIKey == "") == (a.APIKeyFile == "") {
		return errors.New("configure exactly one of api_key or api_key_file")
	}
	if a.APIKeyFile != "" && !filepath.IsAbs(a.APIKeyFile) {
		a.APIKeyFile = filepath.Join(filepath.Dir(path), a.APIKeyFile)
	}
	if _, err := a.authorization(); err != nil {
		return err
	}
	if err := a.validateScopes(); err != nil {
		return err
	}
	for name := range a.Collectors {
		if !known[name] {
			return fmt.Errorf("unknown collector %q", name)
		}
	}
	return nil
}

func (a accountConfig) validateScopes() error {
	for _, scopes := range [][]string{a.Regions, a.IaaSV3Regions} {
		regions := make(map[string]bool)
		for _, region := range scopes {
			if !scopeName.MatchString(region) || regions[region] {
				return errors.New("region lists must contain unique DNS labels")
			}
			regions[region] = true
		}
	}

	namespaces := make(map[containerScope]bool)
	for _, scope := range a.Containers {
		if !scopeName.MatchString(scope.Zone) || !scopeName.MatchString(scope.Namespace) || namespaces[scope] {
			return errors.New("container scopes must contain unique zone and namespace pairs of DNS labels")
		}
		namespaces[scope] = true
	}
	return nil
}

func (a accountConfig) authorization() (string, error) {
	key := a.APIKey
	if a.APIKeyFile != "" {
		contents, err := os.ReadFile(a.APIKeyFile)
		if err != nil {
			return "", errors.New("unable to read api_key_file")
		}
		key = string(contents)
	}
	fields := strings.Fields(key)
	if len(fields) == 2 && strings.EqualFold(fields[0], "apikey") {
		fields = fields[1:]
	}
	if len(fields) != 1 || strings.ContainsAny(fields[0], "\x00\x7f") {
		return "", errors.New("expected a machine-user API key")
	}
	return "Apikey " + fields[0], nil
}

type collectorSelection struct {
	disableDefaults bool
	overrides       map[string]bool
}

func (s collectorSelection) enabled(section collectorSection, account accountConfig) bool {
	enabled := section.defaultEnabled && !s.disableDefaults
	for _, overrides := range []map[string]bool{account.Collectors, s.overrides} {
		for _, name := range collectorPrefixes(section.name) {
			if value, ok := overrides[name]; ok {
				// Group switches toggle summary sections. Optional sections need
				// their own switch.
				enabled = value && (name == section.name || section.defaultEnabled)
			}
		}
	}
	return enabled
}

func collectorPrefixes(name string) []string {
	var prefixes []string
	for i, c := range name {
		if c == '.' {
			prefixes = append(prefixes, name[:i])
		}
	}
	return append(prefixes, name)
}
