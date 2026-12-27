package config

import (
	"fmt"
	"os"
	"strings"
)

const (
	DefaultBaseURL        = "https://zenodo.org"
	DefaultSandboxBaseURL = "https://sandbox.zenodo.org"
)

type Credentials struct {
	Token   string
	Sandbox bool
	BaseURL string
}

// CredentialsFromProfileAndEnv merges a profile with env overrides.
// Env vars take precedence: ZENODO_TOKEN, ZENODO_SANDBOX, ZENODO_API_URL.
//
// A token of the form "env:NAME" is secret indirection: it is replaced by the
// value of environment variable NAME, and it is an error if NAME is unset.
func CredentialsFromProfileAndEnv(p *Profile) (Credentials, error) {
	c := Credentials{}
	if p != nil {
		c.Token = p.Token
		c.Sandbox = p.Sandbox
		c.BaseURL = p.BaseURL
	}

	if v := os.Getenv("ZENODO_TOKEN"); v != "" {
		c.Token = v
	}
	if v := os.Getenv("ZENODO_SANDBOX"); v != "" {
		c.Sandbox = ParseBool(v)
	}
	if v := os.Getenv("ZENODO_API_URL"); v != "" {
		c.BaseURL = v
	}

	token, err := resolveSecret(c.Token)
	if err != nil {
		return Credentials{}, err
	}
	c.Token = token

	if c.BaseURL == "" {
		c.BaseURL = defaultBaseURL(c.Sandbox)
	}

	return c, nil
}

// resolveSecret expands the "env:NAME" indirection form: a value of "env:NAME"
// is replaced by the value of environment variable NAME, returning an error if
// NAME is unset. Any other value is returned unchanged.
func resolveSecret(value string) (string, error) {
	const prefix = "env:"
	if !strings.HasPrefix(value, prefix) {
		return value, nil
	}
	name := strings.TrimPrefix(value, prefix)
	if name == "" {
		return "", fmt.Errorf("token uses env indirection with an empty variable name")
	}
	resolved := os.Getenv(name)
	if resolved == "" {
		return "", fmt.Errorf("token references env var %q which is not set", name)
	}
	return resolved, nil
}

func (c Credentials) IsAuthenticated() bool {
	return c.Token != ""
}

// ResolveClientConfig loads config and resolves credentials for the given profile,
// applying CLI flag overrides. When requireProfile is true, returns an error if
// the config file or profile is missing. When false, falls back to default base URL
// with an empty token — used by public commands like search.
func ResolveClientConfig(configFile, profileName string, sandbox, requireProfile bool) (Credentials, error) {
	cfgPath := configFile
	if cfgPath == "" {
		cfgPath = DefaultConfigPath()
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		if requireProfile {
			return Credentials{}, fmt.Errorf("not configured. Run 'zenodo auth login' to get started")
		}
		return fallbackCredentials(sandbox), nil
	}
	return ResolveClientConfigFromConfig(cfg, profileName, sandbox, requireProfile)
}

// ResolveClientConfigFromConfig resolves credentials from an already loaded config.
func ResolveClientConfigFromConfig(cfg *Config, profileName string, sandbox, requireProfile bool) (Credentials, error) {
	profile, err := cfg.GetProfile(profileName)
	if err != nil {
		if requireProfile {
			return Credentials{}, fmt.Errorf("not authenticated. Run 'zenodo auth login' to get started")
		}
		return fallbackCredentials(sandbox), nil
	}

	creds, err := CredentialsFromProfileAndEnv(profile)
	if err != nil {
		return Credentials{}, err
	}
	return ApplySandboxOverride(creds, sandbox), nil
}

// ApplySandboxOverride applies the CLI sandbox flag. It only swaps the base URL
// when it is the default production URL.
func ApplySandboxOverride(creds Credentials, sandbox bool) Credentials {
	if sandbox {
		creds.Sandbox = true
		if creds.BaseURL == DefaultBaseURL {
			creds.BaseURL = DefaultSandboxBaseURL
		}
	}
	return creds
}

func fallbackCredentials(sandbox bool) Credentials {
	return Credentials{BaseURL: defaultBaseURL(sandbox), Sandbox: sandbox}
}

func defaultBaseURL(sandbox bool) string {
	if sandbox {
		return DefaultSandboxBaseURL
	}
	return DefaultBaseURL
}

// ParseBool returns true for "1", "true", "yes" (case-insensitive).
func ParseBool(s string) bool {
	s = strings.Trim(s, " \t\n\v\f\r")
	return s == "1" || strings.EqualFold(s, "true") || strings.EqualFold(s, "yes")
}
