package output

import (
	"testing"

	"github.com/thedavidweng/zenodo-cli/internal/model"
)

func TestErrorSpecsForAllCodes(t *testing.T) {
	tests := []struct {
		code      string
		exitCode  int
		category  string
		retryable bool
	}{
		{model.ErrValidationFailed, 1, "validation", false},
		{model.ErrAuthRequired, 2, "auth", false},
		{model.ErrAuthFailed, 2, "auth", false},
		{model.ErrZenodoAPI, 3, "api", true},
		{model.ErrNetwork, 4, "network", true},
		{model.ErrPartialSuccess, 5, "api", false},
		{model.ErrReadOnlyViolation, 6, "safety", false},
		{model.ErrConfirmationRequired, 6, "safety", false},
		{model.ErrFilesystem, 7, "filesystem", false},
		{model.ErrConfig, 8, "config", false},
		{model.ErrInterrupted, 130, "interrupted", false},
		{model.ErrResourceNotFound, 3, "not_found", false},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			spec := model.LookupErrorSpec(tt.code)
			if spec.ExitCode != tt.exitCode || spec.Category != tt.category || spec.Retryable != tt.retryable {
				t.Fatalf("LookupErrorSpec(%q) = %+v, want exit=%d category=%q retryable=%v", tt.code, spec, tt.exitCode, tt.category, tt.retryable)
			}
			if got := CategoryForCode(tt.code); got != tt.category {
				t.Errorf("CategoryForCode(%q) = %q, want %q", tt.code, got, tt.category)
			}
			if got := model.ExitCode(tt.code); got != tt.exitCode {
				t.Errorf("ExitCode(%q) = %d, want %d", tt.code, got, tt.exitCode)
			}

			body := Errorf(tt.code, "message")
			if body.Category != tt.category || body.Retryable != tt.retryable {
				t.Errorf("Errorf(%q) metadata = category %q retryable %v, want %q/%v", tt.code, body.Category, body.Retryable, tt.category, tt.retryable)
			}
		})
	}
}

func TestUnknownErrorSpec(t *testing.T) {
	spec := model.LookupErrorSpec("UNKNOWN")
	if spec.ExitCode != 1 || spec.Category != "" || spec.Retryable {
		t.Fatalf("unknown error spec = %+v, want exit=1 empty category non-retryable", spec)
	}
	body := Errorf("UNKNOWN", "message")
	if body.Category != "" || body.Retryable {
		t.Fatalf("unknown Errorf metadata = category %q retryable %v, want empty/false", body.Category, body.Retryable)
	}
}

func TestErrorWithDetailsUsesCanonicalSpec(t *testing.T) {
	details := map[string]any{"status": 503}
	body := ErrorWithDetails(model.ErrZenodoAPI, "zenodo unavailable", details)
	if body.Code != model.ErrZenodoAPI || body.Message != "zenodo unavailable" {
		t.Fatalf("unexpected error body: %+v", body)
	}
	if body.Category != "api" || !body.Retryable {
		t.Fatalf("ErrorWithDetails metadata = category %q retryable %v, want api/true", body.Category, body.Retryable)
	}
	if body.Details["status"] != 503 {
		t.Fatalf("details status = %v, want 503", body.Details["status"])
	}
}
