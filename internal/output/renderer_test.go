package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/zenodo-cli/internal/model"
)

type countingWriter struct {
	bytes.Buffer
	writes int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

func (w *countingWriter) WriteString(s string) (int, error) {
	w.writes++
	return w.Buffer.WriteString(s)
}

func rendererTestEnvelope() model.Envelope {
	return model.Envelope{
		OK:   true,
		Data: map[string]any{"id": "12345678", "title": "Renderer <test>"},
		Meta: model.Meta{
			Command:       "records.get",
			Profile:       "default",
			DurationMS:    42,
			SchemaVersion: model.SchemaVersion,
			RequestID:     "req-test",
			Warnings:      []string{"deprecated", "line\nbreak"},
		},
	}
}

func oracleEnvelopeJSON(t *testing.T, env *model.Envelope, full, pretty bool) string {
	t.Helper()
	var raw any = env
	if full {
		raw = &model.FullEnvelope{
			OK:    env.OK,
			Data:  env.Data,
			Error: env.Error,
			Meta:  env.Meta.Full(),
		}
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	if pretty {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(raw); err != nil {
		t.Fatalf("oracle encode: %v", err)
	}
	return out.String()
}

func renderEnvelopeForTest(t *testing.T, env *model.Envelope, compact, full, pretty bool) string {
	t.Helper()
	var out bytes.Buffer
	r := Renderer{Out: &out, Err: &out, JSON: true, Compact: compact, Full: full, Pretty: pretty}
	if err := r.writeJSON(env); err != nil {
		t.Fatalf("writeJSON: %v", err)
	}
	return out.String()
}

func TestWriteJSONEncodingParity(t *testing.T) {
	retryableErr := model.ErrorBody{
		Code:      model.ErrNetwork,
		Message:   "network <offline>",
		Category:  "network",
		Retryable: true,
		Details: map[string]any{
			"attempt": 2,
			"path":    "/api/records",
		},
	}
	tests := []struct {
		name string
		env  model.Envelope
	}{
		{name: "success", env: rendererTestEnvelope()},
		{name: "success nil data", env: func() model.Envelope {
			env := rendererTestEnvelope()
			env.Data = nil
			env.Meta.Warnings = nil
			return env
		}()},
		{name: "failure", env: func() model.Envelope {
			env := rendererTestEnvelope()
			env.OK = false
			env.Data = nil
			env.Error = &retryableErr
			return env
		}()},
		{name: "empty meta optionals", env: model.Envelope{
			OK: true,
			Meta: model.Meta{
				DurationMS:    -7,
				SchemaVersion: model.SchemaVersion,
			},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, pretty := range []bool{false, true} {
				for _, full := range []bool{false, true} {
					got := renderEnvelopeForTest(t, &tt.env, false, full, pretty)
					want := oracleEnvelopeJSON(t, &tt.env, full, pretty)
					if got != want {
						t.Errorf("full=%v pretty=%v JSON mismatch\ngot:  %q\nwant: %q", full, pretty, got, want)
					}
				}
			}
		})
	}
}

func TestWriteJSONCompactModeMatchesDefault(t *testing.T) {
	env := rendererTestEnvelope()
	defaultJSON := renderEnvelopeForTest(t, &env, false, false, false)
	compactJSON := renderEnvelopeForTest(t, &env, true, false, false)
	if compactJSON != defaultJSON {
		t.Fatalf("compact JSON mismatch\ngot:  %q\nwant: %q", compactJSON, defaultJSON)
	}
}

func TestWriteJSONOmitEmptyDataParity(t *testing.T) {
	values := []struct {
		name string
		data any
	}{
		{"zero int", 0},
		{"false", false},
		{"empty string", ""},
		{"empty slice", []string{}},
		{"empty map", map[string]any{}},
		{"nil pointer", (*int)(nil)},
		{"nonzero int", 1},
		{"nonempty slice", []string{"x"}},
	}
	for _, tt := range values {
		t.Run(tt.name, func(t *testing.T) {
			env := rendererTestEnvelope()
			env.Data = tt.data
			got := renderEnvelopeForTest(t, &env, false, false, false)
			want := oracleEnvelopeJSON(t, &env, false, false)
			if got != want {
				t.Fatalf("JSON mismatch\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

func TestWriteJSONSimpleValueParity(t *testing.T) {
	large := make(map[string]any, 10)
	for i := 9; i >= 0; i-- {
		large[string(rune('a'+i))] = i
	}
	tests := []struct {
		name string
		data any
	}{
		{"flat any map", map[string]any{"z": 1, "a": "x", "m": true, "n": nil, "u": uint64(1<<63 + 5), "i": int64(-42)}},
		{"large any map", large},
		{"empty any map", map[string]any{}},
		{"nil any map", map[string]any(nil)},
		{"flat any slice", []any{"x", 1, true, nil, uint8(2), int64(-3)}},
		{"empty any slice", []any{}},
		{"nil any slice", []any(nil)},
		{"string map", map[string]string{"z": "last", "a": "first"}},
		{"nil string map", map[string]string(nil)},
		{"string slice", []string{"a", "<b>"}},
		{"nil string slice", []string(nil)},
		{"nested any map fallback", map[string]any{"nested": map[string]any{"x": 1}}},
		{"float any map fallback", map[string]any{"x": 1.5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := rendererTestEnvelope()
			env.Data = tt.data
			got := renderEnvelopeForTest(t, &env, false, false, false)
			want := oracleEnvelopeJSON(t, &env, false, false)
			if got != want {
				t.Fatalf("JSON mismatch\ngot:  %q\nwant: %q", got, want)
			}
		})
	}
}

func TestWriteJSONRawMessagePassthrough(t *testing.T) {
	raw := json.RawMessage(`{"id":  "12345678", "nested": [ true,  2 ] }`)
	env := rendererTestEnvelope()
	env.Data = raw
	got := renderEnvelopeForTest(t, &env, false, false, false)
	wantData := `"data":` + string(raw)
	if !strings.Contains(got, wantData) {
		t.Fatalf("raw JSON was not passed through unchanged\noutput: %q\nwant fragment: %q", got, wantData)
	}

	var decoded struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(got), &decoded); err != nil {
		t.Fatalf("passthrough output is invalid JSON: %v", err)
	}
	if decoded.Data["id"] != "12345678" {
		t.Fatalf("decoded id = %v, want 12345678", decoded.Data["id"])
	}
}

func TestWriteJSONStringEscapingParity(t *testing.T) {
	env := rendererTestEnvelope()
	env.Data = map[string]any{"text": "<>&\"\\\b\f\n\r\t\x00\x1f\u2028\u2029", "invalid": "bad\xc3\x28utf8"}
	env.Meta.Command = "cmd\xc3\x28"
	got := renderEnvelopeForTest(t, &env, false, false, false)
	want := oracleEnvelopeJSON(t, &env, false, false)
	if got != want {
		t.Fatalf("escaped JSON mismatch\ngot:  %q\nwant: %q", got, want)
	}
}

func TestAppendJSONStringByteEscapingParity(t *testing.T) {
	for i := range 256 {
		value := string([]byte{byte(i)})
		want, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal byte %d: %v", i, err)
		}
		var got bytes.Buffer
		appendJSONString(&got, value)
		if got.String() != string(want) {
			t.Fatalf("byte %d escaping = %q, want %q", i, got.String(), want)
		}
	}
}

func TestWriteJSONMarshalErrorWritesNothing(t *testing.T) {
	env := rendererTestEnvelope()
	env.Data = func() {}
	var out bytes.Buffer
	r := Renderer{Out: &out, Err: &out, JSON: true}
	if err := r.writeJSON(&env); err == nil {
		t.Fatal("expected marshal error")
	}
	if out.Len() != 0 {
		t.Fatalf("writeJSON wrote partial output on error: %q", out.String())
	}
}

func TestWriteJSONConcurrent(t *testing.T) {
	env := rendererTestEnvelope()
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out bytes.Buffer
			r := Renderer{Out: &out, Err: &out, JSON: true}
			for range 50 {
				out.Reset()
				if err := r.writeJSON(&env); err != nil {
					errs <- err
					return
				}
				if !json.Valid(out.Bytes()) {
					errs <- errors.New("invalid JSON")
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent writeJSON: %v", err)
	}
}

func TestFailureHumanAndJSON(t *testing.T) {
	errBody := Errorf(model.ErrAuthRequired, "token required")
	meta := RuntimeMetaInput{Command: "records.list", StartedAt: time.Now()}

	var humanOut, humanErr bytes.Buffer
	human := Renderer{Out: &humanOut, Err: &humanErr}
	err := human.Failure(meta, errBody)
	var cmdErr *model.CommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("Failure error = %T, want CommandError", err)
	}
	if cmdErr.Code != model.ErrAuthRequired {
		t.Fatalf("CommandError code = %q, want %q", cmdErr.Code, model.ErrAuthRequired)
	}
	if got, want := humanErr.String(), "Error [AUTH_REQUIRED]: token required\n"; got != want {
		t.Fatalf("human failure output = %q, want %q", got, want)
	}

	var jsonOut, jsonErr bytes.Buffer
	jsonRenderer := Renderer{Out: &jsonOut, Err: &jsonErr, JSON: true}
	err = jsonRenderer.Failure(meta, errBody)
	if !errors.As(err, &cmdErr) {
		t.Fatalf("JSON Failure error = %T, want CommandError", err)
	}
	var envelope struct {
		OK    bool `json:"ok"`
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			Category  string `json:"category"`
			Retryable bool   `json:"retryable"`
		} `json:"error"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &envelope); err != nil {
		t.Fatalf("failure output is invalid JSON: %v", err)
	}
	if envelope.OK || envelope.Error.Code != model.ErrAuthRequired || envelope.Error.Category != "auth" || envelope.Error.Retryable {
		t.Fatalf("unexpected failure envelope: %+v", envelope)
	}
}

func TestHumanQuietAndFastPath(t *testing.T) {
	var quiet countingWriter
	quietRenderer := Renderer{Out: &quiet, Quiet: true}
	quietRenderer.Human("hidden")
	if quiet.Len() != 0 || quiet.writes != 0 {
		t.Fatalf("quiet Human wrote %q in %d writes", quiet.String(), quiet.writes)
	}

	var fast countingWriter
	fastRenderer := Renderer{Out: &fast}
	fastRenderer.Human("plain")
	if got, want := fast.String(), "plain\n"; got != want {
		t.Fatalf("Human output = %q, want %q", got, want)
	}
	if fast.writes != 1 {
		t.Fatalf("no-arg Human writes = %d, want 1", fast.writes)
	}

	var formatted countingWriter
	formattedRenderer := Renderer{Out: &formatted}
	formattedRenderer.Human("record %s", "123")
	if got, want := formatted.String(), "record 123\n"; got != want {
		t.Fatalf("formatted Human output = %q, want %q", got, want)
	}
}
