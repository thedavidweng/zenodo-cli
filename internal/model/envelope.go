package model

const SchemaVersion = "2026-06-11"

const (
	ErrValidationFailed     = "VALIDATION_FAILED"
	ErrAuthRequired         = "AUTH_REQUIRED"
	ErrAuthFailed           = "AUTH_FAILED"
	ErrZenodoAPI            = "ZENODO_API_ERROR"
	ErrNetwork              = "NETWORK_ERROR"
	ErrPartialSuccess       = "PARTIAL_SUCCESS"
	ErrReadOnlyViolation    = "READ_ONLY_VIOLATION"
	ErrConfirmationRequired = "CONFIRMATION_REQUIRED"
	ErrFilesystem           = "FILESYSTEM_ERROR"
	ErrConfig               = "CONFIG_ERROR"
	ErrInterrupted          = "INTERRUPTED"
	ErrResourceNotFound     = "RESOURCE_NOT_FOUND"
)

type ErrorSpec struct {
	ExitCode  int
	Category  string
	Retryable bool
}

var errorSpecs = map[string]ErrorSpec{
	ErrValidationFailed:     {ExitCode: 1, Category: "validation"},
	ErrAuthRequired:         {ExitCode: 2, Category: "auth"},
	ErrAuthFailed:           {ExitCode: 2, Category: "auth"},
	ErrZenodoAPI:            {ExitCode: 3, Category: "api", Retryable: true},
	ErrNetwork:              {ExitCode: 4, Category: "network", Retryable: true},
	ErrPartialSuccess:       {ExitCode: 5, Category: "api"},
	ErrReadOnlyViolation:    {ExitCode: 6, Category: "safety"},
	ErrConfirmationRequired: {ExitCode: 6, Category: "safety"},
	ErrFilesystem:           {ExitCode: 7, Category: "filesystem"},
	ErrConfig:               {ExitCode: 8, Category: "config"},
	ErrInterrupted:          {ExitCode: 130, Category: "interrupted"},
	ErrResourceNotFound:     {ExitCode: 3, Category: "not_found"},
}

var unknownErrorSpec = ErrorSpec{ExitCode: 1}

func LookupErrorSpec(code string) ErrorSpec {
	if spec, ok := errorSpecs[code]; ok {
		return spec
	}
	return unknownErrorSpec
}

type Envelope struct {
	OK    bool       `json:"ok"`
	Data  any        `json:"data,omitempty"`
	Error *ErrorBody `json:"error,omitempty"`
	Meta  Meta       `json:"meta"`
}

type ErrorBody struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Category  string         `json:"category,omitempty"`
	Retryable bool           `json:"retryable,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

type Meta struct {
	Command       string   `json:"command,omitempty"`
	Profile       string   `json:"profile,omitempty"`
	DurationMS    int64    `json:"duration_ms"`
	SchemaVersion string   `json:"schema_version"`
	RequestID     string   `json:"request_id,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

type FullEnvelope struct {
	OK    bool       `json:"ok"`
	Data  any        `json:"data"`
	Error *ErrorBody `json:"error"`
	Meta  FullMeta   `json:"meta"`
}

type FullMeta struct {
	Command       string   `json:"command"`
	Profile       string   `json:"profile"`
	DurationMS    int64    `json:"duration_ms"`
	SchemaVersion string   `json:"schema_version"`
	RequestID     string   `json:"request_id"`
	Warnings      []string `json:"warnings"`
}

var emptyWarnings = []string{}

func (m *Meta) Full() FullMeta {
	warnings := m.Warnings
	if warnings == nil {
		warnings = emptyWarnings
	}
	return FullMeta{
		Command:       m.Command,
		Profile:       m.Profile,
		DurationMS:    m.DurationMS,
		SchemaVersion: m.SchemaVersion,
		RequestID:     m.RequestID,
		Warnings:      warnings,
	}
}

func ExitCode(code string) int {
	return LookupErrorSpec(code).ExitCode
}

type CommandError struct {
	Code    string
	Message string
}

func (e *CommandError) Error() string {
	return e.Message
}
