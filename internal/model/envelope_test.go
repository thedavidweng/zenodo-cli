package model

import "testing"

func TestLookupErrorSpec(t *testing.T) {
	tests := []struct {
		code      string
		exitCode  int
		category  string
		retryable bool
	}{
		{ErrValidationFailed, 1, "validation", false},
		{ErrAuthRequired, 2, "auth", false},
		{ErrAuthFailed, 2, "auth", false},
		{ErrZenodoAPI, 3, "api", true},
		{ErrNetwork, 4, "network", true},
		{ErrPartialSuccess, 5, "api", false},
		{ErrReadOnlyViolation, 6, "safety", false},
		{ErrConfirmationRequired, 6, "safety", false},
		{ErrFilesystem, 7, "filesystem", false},
		{ErrConfig, 8, "config", false},
		{ErrInterrupted, 130, "interrupted", false},
		{ErrResourceNotFound, 3, "not_found", false},
		{"unknown_code", 1, "", false},
	}
	for _, tt := range tests {
		spec := LookupErrorSpec(tt.code)
		if spec.ExitCode != tt.exitCode || spec.Category != tt.category || spec.Retryable != tt.retryable {
			t.Errorf("LookupErrorSpec(%q) = %+v, want exit=%d category=%q retryable=%v", tt.code, spec, tt.exitCode, tt.category, tt.retryable)
		}
		if got := ExitCode(tt.code); got != tt.exitCode {
			t.Errorf("ExitCode(%q) = %d, want %d", tt.code, got, tt.exitCode)
		}
	}
}

func TestMetaFullNilWarnings(t *testing.T) {
	meta := Meta{Command: "records.list", SchemaVersion: SchemaVersion}
	full := meta.Full()
	if full.Warnings == nil {
		t.Fatal("Full() warnings = nil, want empty slice")
	}
	if len(full.Warnings) != 0 {
		t.Fatalf("Full() warnings len = %d, want 0", len(full.Warnings))
	}

	allocs := testing.AllocsPerRun(100, func() {
		_ = meta.Full()
	})
	if allocs != 0 {
		t.Fatalf("Full() with nil warnings allocs = %v, want 0", allocs)
	}
}
