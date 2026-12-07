package output

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/thedavidweng/zenodo-cli/internal/model"
)

type RuntimeMetaInput struct {
	Command   string
	Profile   string
	RequestID string
	StartedAt time.Time
}

type Renderer struct {
	Out     io.Writer
	Err     io.Writer
	JSON    bool
	Pretty  bool
	Compact bool
	Full    bool
	Quiet   bool
}

func (r *Renderer) Success(metaInput RuntimeMetaInput, data any, warnings []string) error {
	env := model.Envelope{
		OK:   true,
		Data: data,
		Meta: r.buildMeta(metaInput, warnings),
	}
	return r.writeJSON(&env)
}

func (r *Renderer) Failure(metaInput RuntimeMetaInput, errBody model.ErrorBody) error {
	cmdErr := &model.CommandError{
		Code:    errBody.Code,
		Message: errBody.Message,
	}
	if !r.JSON {
		_, _ = fmt.Fprintf(r.Err, "Error [%s]: %s\n", errBody.Code, errBody.Message)
		return cmdErr
	}
	env := model.Envelope{
		OK:    false,
		Error: &errBody,
		Meta:  r.buildMeta(metaInput, nil),
	}
	_ = r.writeJSON(&env)
	return cmdErr
}

func (r *Renderer) Human(format string, args ...any) {
	if r.Quiet {
		return
	}
	_, _ = fmt.Fprintf(r.Out, format, args...)
	_, _ = io.WriteString(r.Out, "\n")
}

// Render emits a JSON success envelope or calls human, depending on mode.
func (r *Renderer) Render(meta RuntimeMetaInput, data any, human func()) error {
	if r.JSON {
		return r.Success(meta, data, nil)
	}
	human()
	return nil
}

func (r *Renderer) buildMeta(input RuntimeMetaInput, warnings []string) model.Meta {
	return model.Meta{
		Command:       input.Command,
		Profile:       input.Profile,
		DurationMS:    time.Since(input.StartedAt).Milliseconds(),
		SchemaVersion: model.SchemaVersion,
		RequestID:     input.RequestID,
		Warnings:      warnings,
	}
}

type fullMeta struct {
	Command       string   `json:"command"`
	Profile       string   `json:"profile"`
	DurationMS    int64    `json:"duration_ms"`
	SchemaVersion string   `json:"schema_version"`
	RequestID     string   `json:"request_id"`
	Warnings      []string `json:"warnings"`
}

type fullEnvelope struct {
	OK    bool             `json:"ok"`
	Data  any              `json:"data"`
	Error *model.ErrorBody `json:"error"`
	Meta  fullMeta         `json:"meta"`
}

func (r *Renderer) writeJSON(env *model.Envelope) error {
	var raw any = env
	if r.Full {
		warnings := env.Meta.Warnings
		if warnings == nil {
			warnings = []string{}
		}
		raw = &fullEnvelope{
			OK:    env.OK,
			Data:  env.Data,
			Error: env.Error,
			Meta: fullMeta{
				Command:       env.Meta.Command,
				Profile:       env.Meta.Profile,
				DurationMS:    env.Meta.DurationMS,
				SchemaVersion: env.Meta.SchemaVersion,
				RequestID:     env.Meta.RequestID,
				Warnings:      warnings,
			},
		}
	}

	enc := json.NewEncoder(r.Out)
	if r.Pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(raw)
}
