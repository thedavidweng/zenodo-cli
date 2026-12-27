package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/thedavidweng/zenodo-cli/internal/output"
	"github.com/thedavidweng/zenodo-cli/internal/zenodo"
)

func __testNow() time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
}

func TestRequireAuthWithToken(t *testing.T) {
	var out bytes.Buffer
	r := output.Renderer{Out: &out, Err: &out}
	meta := output.RuntimeMetaInput{Command: "test"}

	client := &zenodo.Client{Token: "valid-token"}
	err := requireAuth(&r, meta, client)
	if err != nil {
		t.Errorf("expected no error with valid token, got: %v", err)
	}
}

func TestRequireAuthWithoutToken(t *testing.T) {
	var out, errBuf bytes.Buffer
	r := output.Renderer{Out: &out, Err: &errBuf, JSON: true}
	meta := output.RuntimeMetaInput{Command: "test"}

	client := &zenodo.Client{Token: ""}
	err := requireAuth(&r, meta, client)
	if err == nil {
		t.Error("expected error without token")
	}
}

func TestGateAllowReadTier(t *testing.T) {
	var out bytes.Buffer
	r := output.Renderer{Out: &out, Err: &out}
	meta := output.RuntimeMetaInput{Command: "test"}
	app := &AppContext{}
	g := newGate(app, &r, meta)

	proceed, err := g.Allow(RiskRead, Plan{})
	if err != nil {
		t.Errorf("RiskRead should always proceed: %v", err)
	}
	if !proceed {
		t.Error("RiskRead should proceed")
	}
}

func TestGateAllowMediumWriteBlockedByReadOnly(t *testing.T) {
	var out, errBuf bytes.Buffer
	r := output.Renderer{Out: &out, Err: &errBuf, JSON: true}
	meta := output.RuntimeMetaInput{Command: "test"}
	app := &AppContext{ReadOnly: true}
	g := newGate(app, &r, meta)

	_, err := g.Allow(RiskMediumWrite, Plan{HumanMsg: "Would test\n"})
	if err == nil {
		t.Error("expected error when read-only blocks medium-write")
	}
}

func TestGateAllowHighWriteRequiresConfirm(t *testing.T) {
	var out, errBuf bytes.Buffer
	r := output.Renderer{Out: &out, Err: &errBuf, JSON: true}
	meta := output.RuntimeMetaInput{Command: "test"}
	app := &AppContext{Confirm: false}
	g := newGate(app, &r, meta)

	_, err := g.Allow(RiskHighWrite, Plan{HumanMsg: "Would test\n"})
	if err == nil {
		t.Error("expected error when high-write lacks --confirm")
	}
}

func TestGateAllowHighWriteWithConfirm(t *testing.T) {
	var out bytes.Buffer
	r := output.Renderer{Out: &out, Err: &out}
	meta := output.RuntimeMetaInput{Command: "test"}
	app := &AppContext{Confirm: true}
	g := newGate(app, &r, meta)

	proceed, err := g.Allow(RiskHighWrite, Plan{HumanMsg: "Would test\n"})
	if err != nil {
		t.Errorf("expected no error with confirm, got: %v", err)
	}
	if !proceed {
		t.Error("expected to proceed with confirm")
	}
}

func TestGateAllowDryRunEmitsPlan(t *testing.T) {
	var out bytes.Buffer
	r := output.Renderer{Out: &out, Err: &out}
	meta := output.RuntimeMetaInput{Command: "test"}
	app := &AppContext{DryRun: true, Confirm: true}
	g := newGate(app, &r, meta)

	proceed, err := g.Allow(RiskHighWrite, Plan{
		Action:    "delete_draft",
		HumanMsg:  "Would delete %s\n",
		HumanArgs: []any{"12345"},
		Data:      map[string]any{"id": "12345"},
	})
	if err != nil {
		t.Fatalf("dry-run should not error: %v", err)
	}
	if proceed {
		t.Error("dry-run should not proceed")
	}
	if !strings.Contains(out.String(), "Would delete 12345") {
		t.Errorf("expected 'Would delete 12345' in output: %s", out.String())
	}
}

func TestGetClientWithValidConfig(t *testing.T) {
	_, cfgPath := setupFakeZenodoTest(t)

	app := &AppContext{
		ConfigFile: cfgPath,
		Profile:    "test",
		Timeout:    30 * time.Second,
		Retries:    0,
	}

	client, err := getClientForContext(t.Context(), app, true)
	if err != nil {
		t.Fatalf("getClient: %v", err)
	}
	if client.Token != testToken {
		t.Errorf("Token = %q, want %q", client.Token, testToken)
	}
}

func TestGetClientMissingConfig(t *testing.T) {
	app := &AppContext{
		ConfigFile: "/nonexistent/config.yaml",
		Profile:    "test",
		Timeout:    30 * time.Second,
		Retries:    0,
	}

	_, err := getClientForContext(t.Context(), app, true)
	if err == nil {
		t.Error("expected error for missing config")
	}
}

func TestGetClientMissingProfile(t *testing.T) {
	_, cfgPath := setupFakeZenodoTest(t)

	app := &AppContext{
		ConfigFile: cfgPath,
		Profile:    "nonexistent",
		Timeout:    30 * time.Second,
		Retries:    0,
	}

	_, err := getClientForContext(t.Context(), app, true)
	if err == nil {
		t.Error("expected error for missing profile")
	}
}

func TestGetClientWithSandboxOverride(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	_ = fz

	app := &AppContext{
		ConfigFile: cfgPath,
		Profile:    "test",
		Sandbox:    true,
		Timeout:    30 * time.Second,
		Retries:    0,
	}

	client, err := getClientForContext(t.Context(), app, true)
	if err != nil {
		t.Fatalf("getClient: %v", err)
	}
	// Sandbox override only swaps when base_url is the default, so the client
	// should still use the fake server URL.
	if client.BaseURL != fz.URL() {
		t.Errorf("BaseURL = %q, want %q (endpoint override)", client.BaseURL, fz.URL())
	}
}

func TestGetClientSandboxNonDefaultURL(t *testing.T) {
	// When base_url is NOT the default zenodo.org URL, sandbox flag
	// should NOT swap the URL (it only swaps when base_url == "https://zenodo.org")
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.yaml")
	cfgContent := `current_profile: test
profiles:
  test:
    token: some-token
    base_url: https://sandbox.zenodo.org
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	app := &AppContext{
		ConfigFile: cfgPath,
		Profile:    "test",
		Sandbox:    true,
		Timeout:    30 * time.Second,
		Retries:    0,
	}

	client, err := getClientForContext(t.Context(), app, true)
	if err != nil {
		t.Fatalf("getClient: %v", err)
	}
	// base_url was already sandbox.zenodo.org, so sandbox flag should not change it
	if client.BaseURL != "https://sandbox.zenodo.org" {
		t.Errorf("BaseURL = %q, want https://sandbox.zenodo.org (no swap expected)", client.BaseURL)
	}
}

func TestWithAuthGetClientError(t *testing.T) {
	// withAuth should return error when getClient fails (nonexistent config)
	wrapped := withAuth("test.command", func(ctx *CmdContext) error {
		t.Error("handler should not be called")
		return nil
	})

	app := &AppContext{
		ConfigFile: "/nonexistent/config.yaml",
		Profile:    "test",
		Timeout:    30 * time.Second,
		Retries:    0,
		StartedAt:  time.Now(),
		RequestID:  "test",
	}

	cmd := &cobra.Command{Use: "test"}
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	ctx := WithAppContext(context.Background(), app)
	cmd.SetContext(ctx)

	err := wrapped(cmd, nil)
	if err == nil {
		t.Error("expected error when getClient fails")
	}
}

func TestGateAllowDryRunNeedsNoConfirm(t *testing.T) {
	var out bytes.Buffer
	r := output.Renderer{Out: &out, Err: &out}
	app := &AppContext{DryRun: true}
	g := newGate(app, &r, output.RuntimeMetaInput{Command: "test"})

	proceed, err := g.Allow(RiskHighWrite, Plan{HumanMsg: "Would do %s\n", HumanArgs: []any{"x"}})
	if err != nil {
		t.Fatalf("dry-run without --confirm should not error: %v", err)
	}
	if proceed {
		t.Error("dry-run should not proceed")
	}
}

func TestGateAllowReadOnlyStillBlocksDryRun(t *testing.T) {
	var out bytes.Buffer
	r := output.Renderer{Out: &out, Err: &out}
	app := &AppContext{DryRun: true, ReadOnly: true}
	g := newGate(app, &r, output.RuntimeMetaInput{Command: "test"})

	if _, err := g.Allow(RiskHighWrite, Plan{HumanMsg: "x\n"}); err == nil {
		t.Error("--read-only should still block")
	}
}

func TestRaceDraftPublishedReadPrefersDraft(t *testing.T) {
	got, err := raceDraftPublishedRead(context.Background(),
		func(ctx context.Context) (string, error) {
			time.Sleep(20 * time.Millisecond)
			return "draft", nil
		},
		func(ctx context.Context) (string, error) {
			return "published", nil
		},
	)
	if err != nil {
		t.Fatalf("race: %v", err)
	}
	if got != "draft" {
		t.Fatalf("winner = %q, want draft", got)
	}
}

func TestRaceDraftPublishedReadFallsBackOnDraft404(t *testing.T) {
	got, err := raceDraftPublishedRead(context.Background(),
		func(ctx context.Context) (string, error) {
			return "", &zenodo.APIError{StatusCode: 404, Message: "no draft"}
		},
		func(ctx context.Context) (string, error) {
			return "published", nil
		},
	)
	if err != nil {
		t.Fatalf("race: %v", err)
	}
	if got != "published" {
		t.Fatalf("winner = %q, want published", got)
	}
}

func TestRaceDraftPublishedReadReturnsNon404Early(t *testing.T) {
	earlyErr := errors.New("draft backend failed")
	start := time.Now()
	_, err := raceDraftPublishedRead(context.Background(),
		func(ctx context.Context) (string, error) {
			return "", earlyErr
		},
		func(ctx context.Context) (string, error) {
			time.Sleep(200 * time.Millisecond)
			return "published", nil
		},
	)
	if !errors.Is(err, earlyErr) {
		t.Fatalf("error = %v, want %v", err, earlyErr)
	}
	if elapsed := time.Since(start); elapsed >= 150*time.Millisecond {
		t.Fatalf("non-404 error was not returned early: %v", elapsed)
	}
}

func TestInvocationConfigResolverLoadsOnce(t *testing.T) {
	_, cfgPath := setupFakeZenodoTest(t)
	resolver := &invocationConfigResolver{configFile: cfgPath, profileName: "test"}

	cfg, err := resolver.load()
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte("invalid: ["), 0o600); err != nil {
		t.Fatalf("corrupt config: %v", err)
	}
	again, err := resolver.load()
	if err != nil {
		t.Fatalf("cached load: %v", err)
	}
	if again != cfg {
		t.Fatal("resolver reloaded config instead of reusing invocation-scoped config")
	}
}

func TestWithPublicClientReportsCredentialError(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.yaml")
	cfgContent := `current_profile: test
profiles:
  test:
    token: "env:ZENODO_TEST_MISSING_PUBLIC_TOKEN"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	_ = os.Unsetenv("ZENODO_TEST_MISSING_PUBLIC_TOKEN")

	wrapped := withPublicClient("test.public", func(ctx *CmdContext) error {
		t.Fatal("handler should not run when credentials cannot resolve")
		return nil
	})
	cmd := &cobra.Command{Use: "test"}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(WithAppContext(context.Background(), &AppContext{
		ConfigFile: cfgPath,
		Profile:    "test",
		StartedAt:  time.Now(),
		RequestID:  "test",
	}))

	if err := wrapped(cmd, nil); err == nil {
		t.Fatal("expected credential resolution error")
	}
}
