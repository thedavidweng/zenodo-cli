package config

import (
	"strings"
	"testing"
)

func clearZenodoEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ZENODO_TOKEN", "")
	t.Setenv("ZENODO_SANDBOX", "")
	t.Setenv("ZENODO_API_URL", "")
}

func TestCredentialsFromProfile(t *testing.T) {
	clearZenodoEnv(t)
	p := &Profile{
		Token:   "profile-token",
		Sandbox: true,
		BaseURL: "https://sandbox.zenodo.org/api",
	}

	c, err := CredentialsFromProfileAndEnv(p)
	if err != nil {
		t.Fatalf("CredentialsFromProfileAndEnv: %v", err)
	}
	if c.Token != "profile-token" {
		t.Errorf("token = %q, want profile-token", c.Token)
	}
	if !c.Sandbox {
		t.Error("expected sandbox=true")
	}
	if c.BaseURL != "https://sandbox.zenodo.org/api" {
		t.Errorf("base_url = %q, want https://sandbox.zenodo.org/api", c.BaseURL)
	}
}

func TestCredentialsEnvOverridesProfile(t *testing.T) {
	clearZenodoEnv(t)
	t.Setenv("ZENODO_TOKEN", "env-token")
	t.Setenv("ZENODO_SANDBOX", "true")
	t.Setenv("ZENODO_API_URL", "https://env.example.com/api")

	p := &Profile{
		Token:   "profile-token",
		Sandbox: false,
		BaseURL: "https://zenodo.org/api",
	}

	c, err := CredentialsFromProfileAndEnv(p)
	if err != nil {
		t.Fatalf("CredentialsFromProfileAndEnv: %v", err)
	}
	if c.Token != "env-token" {
		t.Errorf("token = %q, want env-token", c.Token)
	}
	if !c.Sandbox {
		t.Error("expected sandbox=true from env")
	}
	if c.BaseURL != "https://env.example.com/api" {
		t.Errorf("base_url = %q, want https://env.example.com/api", c.BaseURL)
	}
}

func TestCredentialsEnvOnly(t *testing.T) {
	clearZenodoEnv(t)
	t.Setenv("ZENODO_TOKEN", "env-token")

	c, err := CredentialsFromProfileAndEnv(&Profile{})
	if err != nil {
		t.Fatalf("CredentialsFromProfileAndEnv: %v", err)
	}
	if c.Token != "env-token" {
		t.Errorf("token = %q, want env-token", c.Token)
	}
	if c.Sandbox {
		t.Error("expected sandbox=false (default)")
	}
	if c.BaseURL != "https://zenodo.org" {
		t.Errorf("base_url = %q, want https://zenodo.org", c.BaseURL)
	}
}

func TestCredentialsDefaults(t *testing.T) {
	clearZenodoEnv(t)

	c, err := CredentialsFromProfileAndEnv(&Profile{})
	if err != nil {
		t.Fatalf("CredentialsFromProfileAndEnv: %v", err)
	}
	if c.Sandbox {
		t.Error("expected sandbox=false (default)")
	}
	if c.BaseURL != "https://zenodo.org" {
		t.Errorf("base_url = %q, want https://zenodo.org", c.BaseURL)
	}
}

func TestCredentialsSandboxDefault(t *testing.T) {
	clearZenodoEnv(t)

	c, err := CredentialsFromProfileAndEnv(&Profile{Sandbox: true})
	if err != nil {
		t.Fatalf("CredentialsFromProfileAndEnv: %v", err)
	}
	if !c.Sandbox {
		t.Error("expected sandbox=true")
	}
	if c.BaseURL != "https://sandbox.zenodo.org" {
		t.Errorf("base_url = %q, want https://sandbox.zenodo.org", c.BaseURL)
	}
}

func TestCredentialsNilProfile(t *testing.T) {
	clearZenodoEnv(t)

	c, err := CredentialsFromProfileAndEnv(nil)
	if err != nil {
		t.Fatalf("CredentialsFromProfileAndEnv(nil): %v", err)
	}
	if c.Token != "" {
		t.Errorf("token = %q, want empty", c.Token)
	}
	if c.Sandbox {
		t.Error("expected sandbox=false")
	}
	if c.BaseURL != DefaultBaseURL {
		t.Errorf("base_url = %q, want %q", c.BaseURL, DefaultBaseURL)
	}
}

func TestIsAuthenticated(t *testing.T) {
	c := Credentials{Token: "abc"}
	if !c.IsAuthenticated() {
		t.Error("expected authenticated with token")
	}

	c = Credentials{Token: ""}
	if c.IsAuthenticated() {
		t.Error("expected not authenticated without token")
	}
}

func TestCredentialsSandboxEnvBoolParsing(t *testing.T) {
	clearZenodoEnv(t)

	tests := []struct {
		envVal string
		want   bool
	}{
		{"true", true},
		{"1", true},
		{"TRUE", true},
		{"false", false},
		{"0", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Setenv("ZENODO_SANDBOX", tt.envVal)
		c, err := CredentialsFromProfileAndEnv(&Profile{})
		if err != nil {
			t.Fatalf("CredentialsFromProfileAndEnv: %v", err)
		}
		if c.Sandbox != tt.want {
			t.Errorf("ZENODO_SANDBOX=%q: got sandbox=%v, want %v", tt.envVal, c.Sandbox, tt.want)
		}
	}
}

func TestParseBoolTrimsASCIIWhitespace(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{" yes ", true},
		{"\ttrue\n", true},
		{"\v1\r", true},
		{" yes\u00a0", false},
	}
	for _, tt := range tests {
		if got := ParseBool(tt.input); got != tt.want {
			t.Errorf("ParseBool(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestCredentialsEnvIndirectionResolves(t *testing.T) {
	clearZenodoEnv(t)
	t.Setenv("ZENODO_CI_TOKEN", "resolved-secret")

	c, err := CredentialsFromProfileAndEnv(&Profile{Token: "env:ZENODO_CI_TOKEN"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.Token != "resolved-secret" {
		t.Errorf("token = %q, want resolved-secret", c.Token)
	}
}

func TestCredentialsEnvIndirectionUnsetErrors(t *testing.T) {
	clearZenodoEnv(t)
	t.Setenv("ZENODO_MISSING_TOKEN", "")

	_, err := CredentialsFromProfileAndEnv(&Profile{Token: "env:ZENODO_MISSING_TOKEN"})
	if err == nil {
		t.Fatal("expected error when env var is unset, got nil")
	}
	if !strings.Contains(err.Error(), "ZENODO_MISSING_TOKEN") {
		t.Errorf("error %q should name the missing env var", err)
	}
}

func TestCredentialsEmptyEnvIndirectionErrors(t *testing.T) {
	clearZenodoEnv(t)

	_, err := CredentialsFromProfileAndEnv(&Profile{Token: "env:"})
	if err == nil {
		t.Fatal("expected error for empty env indirection, got nil")
	}
	if !strings.Contains(err.Error(), "empty variable name") {
		t.Errorf("error %q should describe the empty variable name", err)
	}
}

func TestCredentialsNoIndirectionForPlainToken(t *testing.T) {
	clearZenodoEnv(t)

	c, err := CredentialsFromProfileAndEnv(&Profile{Token: "plain-literal-token"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.Token != "plain-literal-token" {
		t.Errorf("token = %q, want plain-literal-token", c.Token)
	}
}
