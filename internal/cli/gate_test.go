package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func testActionContext(app *AppContext, out *bytes.Buffer) *CmdContext {
	app.StartedAt = time.Now()
	app.RequestID = "test-request"
	cmd := &cobra.Command{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetContext(context.Background())
	r := newRenderer(app, cmd)
	meta := metaInput(app, "test.action")
	return &CmdContext{App: app, Cmd: cmd, R: r, Meta: meta, Gate: newGate(app, &r, meta)}
}

func TestRunGatedErrorActionRequiresConfirm(t *testing.T) {
	var out bytes.Buffer
	ctx := testActionContext(&AppContext{}, &out)
	called := false

	err := runGatedErrorAction(ctx, RiskHighWrite, Plan{HumanMsg: "Would mutate\n"}, func(context.Context) error {
		called = true
		return nil
	}, map[string]any{"ok": true}, func() {})
	if err == nil {
		t.Fatal("expected confirmation error")
	}
	if called {
		t.Fatal("mutation ran without --confirm")
	}
}

func TestRunGatedErrorActionDryRunSkipsMutation(t *testing.T) {
	var out bytes.Buffer
	ctx := testActionContext(&AppContext{DryRun: true}, &out)
	called := false

	err := runGatedErrorAction(ctx, RiskHighWrite, Plan{HumanMsg: "Would mutate\n"}, func(context.Context) error {
		called = true
		return nil
	}, map[string]any{"ok": true}, func() {})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if called {
		t.Fatal("mutation ran during dry-run")
	}
	if !strings.Contains(out.String(), "Would mutate") {
		t.Fatalf("dry-run plan missing from output: %q", out.String())
	}
}

func TestRunGatedErrorActionJSONKeys(t *testing.T) {
	var out bytes.Buffer
	ctx := testActionContext(&AppContext{Confirm: true, JSON: true}, &out)

	err := runGatedErrorAction(ctx, RiskHighWrite, Plan{HumanMsg: "Would mutate\n"}, func(context.Context) error {
		return nil
	}, map[string]any{"record_id": "123", "action": "tested"}, func() {})
	if err != nil {
		t.Fatalf("gated action: %v", err)
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal output %q: %v", out.String(), err)
	}
	if envelope.Data["record_id"] != "123" || envelope.Data["action"] != "tested" {
		t.Fatalf("unexpected data keys: %#v", envelope.Data)
	}
}
