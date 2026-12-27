package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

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
	if len(args) == 0 {
		_, _ = io.WriteString(r.Out, format+"\n")
		return
	}
	_, _ = fmt.Fprintf(r.Out, format, args...)
	_, _ = io.WriteString(r.Out, "\n")
}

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

const maxRetainedEnvelopeBufferSize = 1 << 20

var envelopeBufferPool = sync.Pool{
	New: func() any {
		return new(bytes.Buffer)
	},
}

func getEnvelopeBuffer() *bytes.Buffer {
	if buf, ok := envelopeBufferPool.Get().(*bytes.Buffer); ok {
		buf.Reset()
		return buf
	}
	return new(bytes.Buffer)
}

func putEnvelopeBuffer(buf *bytes.Buffer) {
	if buf.Cap() > maxRetainedEnvelopeBufferSize {
		return
	}
	buf.Reset()
	envelopeBufferPool.Put(buf)
}

func (r *Renderer) writeJSON(env *model.Envelope) error {
	buf := getEnvelopeBuffer()
	if err := appendEnvelope(buf, env, r.Full); err != nil {
		putEnvelopeBuffer(buf)
		return err
	}

	out := buf
	if r.Pretty {
		indented := getEnvelopeBuffer()
		if err := json.Indent(indented, buf.Bytes(), "", "  "); err != nil {
			putEnvelopeBuffer(buf)
			putEnvelopeBuffer(indented)
			return err
		}
		putEnvelopeBuffer(buf)
		indented.WriteByte('\n')
		out = indented
	} else {
		buf.WriteByte('\n')
	}

	_, err := r.Out.Write(out.Bytes())
	putEnvelopeBuffer(out)
	return err
}

func appendEnvelope(buf *bytes.Buffer, env *model.Envelope, full bool) error {
	buf.WriteString(`{"ok":`)
	appendBool(buf, env.OK)

	if full || env.Data != nil {
		buf.WriteString(`,"data":`)
		if err := appendData(buf, env.Data); err != nil {
			return err
		}
	}

	if env.Error != nil {
		buf.WriteString(`,"error":`)
		if err := appendErrorBody(buf, env.Error); err != nil {
			return err
		}
	} else if full {
		buf.WriteString(`,"error":null`)
	}

	buf.WriteString(`,"meta":`)
	appendMeta(buf, &env.Meta, full)
	buf.WriteByte('}')
	return nil
}

func appendErrorBody(buf *bytes.Buffer, errBody *model.ErrorBody) error {
	buf.WriteString(`{"code":`)
	appendJSONString(buf, errBody.Code)
	buf.WriteString(`,"message":`)
	appendJSONString(buf, errBody.Message)
	if errBody.Category != "" {
		buf.WriteString(`,"category":`)
		appendJSONString(buf, errBody.Category)
	}
	if errBody.Retryable {
		buf.WriteString(`,"retryable":`)
		appendBool(buf, errBody.Retryable)
	}
	if len(errBody.Details) > 0 {
		buf.WriteString(`,"details":`)
		if err := appendMarshaled(buf, errBody.Details); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

func appendMeta(buf *bytes.Buffer, meta *model.Meta, full bool) {
	buf.WriteByte('{')
	first := true
	if full || meta.Command != "" {
		appendMetaField(buf, &first, "command")
		appendJSONString(buf, meta.Command)
	}
	if full || meta.Profile != "" {
		appendMetaField(buf, &first, "profile")
		appendJSONString(buf, meta.Profile)
	}
	appendMetaField(buf, &first, "duration_ms")
	appendInt(buf, meta.DurationMS)
	appendMetaField(buf, &first, "schema_version")
	appendJSONString(buf, meta.SchemaVersion)
	if full || meta.RequestID != "" {
		appendMetaField(buf, &first, "request_id")
		appendJSONString(buf, meta.RequestID)
	}
	if full || len(meta.Warnings) > 0 {
		appendMetaField(buf, &first, "warnings")
		buf.WriteByte('[')
		for i, warning := range meta.Warnings {
			if i > 0 {
				buf.WriteByte(',')
			}
			appendJSONString(buf, warning)
		}
		buf.WriteByte(']')
	}
	buf.WriteByte('}')
}

func appendMetaField(buf *bytes.Buffer, first *bool, name string) {
	if *first {
		*first = false
	} else {
		buf.WriteByte(',')
	}
	buf.WriteByte('"')
	buf.WriteString(name)
	buf.WriteString(`":`)
}

func appendData(buf *bytes.Buffer, data any) error {
	switch raw := data.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case json.RawMessage:
		return appendRawMessage(buf, raw)
	case *json.RawMessage:
		if raw == nil {
			buf.WriteString("null")
			return nil
		}
		return appendRawMessage(buf, *raw)
	default:
		return appendMarshaled(buf, data)
	}
}

func appendRawMessage(buf *bytes.Buffer, raw json.RawMessage) error {
	if raw == nil {
		buf.WriteString("null")
		return nil
	}
	if len(raw) == 0 {
		_, err := json.Marshal(raw)
		return err
	}
	buf.Write(raw)
	return nil
}

type dataEnvelope struct {
	Data any `json:"data"`
}

const (
	dataEnvelopePrefix = `{"data":`
	dataEnvelopeSuffix = "}\n"
)

func appendMarshaled(buf *bytes.Buffer, value any) error {
	if appendSimpleJSONValue(buf, value) {
		return nil
	}
	start := buf.Len()
	if err := json.NewEncoder(buf).Encode(dataEnvelope{Data: value}); err != nil {
		return err
	}
	encoded := buf.Bytes()
	payloadStart := start + len(dataEnvelopePrefix)
	payloadEnd := len(encoded) - len(dataEnvelopeSuffix)
	payloadLen := payloadEnd - payloadStart
	copy(encoded[start:], encoded[payloadStart:payloadEnd])
	buf.Truncate(start + payloadLen)
	return nil
}

func appendSimpleJSONValue(buf *bytes.Buffer, value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		return appendSimpleStringAnyMap(buf, typed)
	case []any:
		return appendSimpleAnySlice(buf, typed)
	case map[string]string:
		return appendSimpleStringMap(buf, typed)
	case []string:
		return appendSimpleStringSlice(buf, typed)
	default:
		return appendSimpleScalar(buf, value)
	}
}

func appendSimpleScalar(buf *bytes.Buffer, value any) bool {
	switch typed := value.(type) {
	case nil:
		buf.WriteString("null")
	case string:
		appendJSONString(buf, typed)
	case bool:
		appendBool(buf, typed)
	case int:
		appendInt(buf, int64(typed))
	case int8:
		appendInt(buf, int64(typed))
	case int16:
		appendInt(buf, int64(typed))
	case int32:
		appendInt(buf, int64(typed))
	case int64:
		appendInt(buf, typed)
	case uint:
		appendUint(buf, uint64(typed))
	case uint8:
		appendUint(buf, uint64(typed))
	case uint16:
		appendUint(buf, uint64(typed))
	case uint32:
		appendUint(buf, uint64(typed))
	case uint64:
		appendUint(buf, typed)
	case uintptr:
		appendUint(buf, uint64(typed))
	default:
		return false
	}
	return true
}

func appendSimpleStringAnyMap(buf *bytes.Buffer, values map[string]any) bool {
	if values == nil {
		buf.WriteString("null")
		return true
	}
	for _, value := range values {
		if !isSimpleScalar(value) {
			return false
		}
	}

	buf.WriteByte('{')
	forEachSortedKey(values, func(key string, first bool) {
		if !first {
			buf.WriteByte(',')
		}
		appendJSONString(buf, key)
		buf.WriteByte(':')
		_ = appendSimpleScalar(buf, values[key])
	})
	buf.WriteByte('}')
	return true
}

func appendSimpleStringMap(buf *bytes.Buffer, values map[string]string) bool {
	if values == nil {
		buf.WriteString("null")
		return true
	}

	buf.WriteByte('{')
	forEachSortedKey(values, func(key string, first bool) {
		if !first {
			buf.WriteByte(',')
		}
		appendJSONString(buf, key)
		buf.WriteByte(':')
		appendJSONString(buf, values[key])
	})
	buf.WriteByte('}')
	return true
}

func forEachSortedKey[V any](values map[string]V, write func(key string, first bool)) {
	var fixed [8]string
	keys := fixed[:0]
	large := len(values) > len(fixed)
	if large {
		keys = make([]string, 0, len(values))
	}
	for key := range values {
		keys = append(keys, key)
	}
	if large {
		slices.Sort(keys)
	} else {
		insertionSortStrings(keys)
	}
	for i, key := range keys {
		write(key, i == 0)
	}
}

func insertionSortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func appendSimpleAnySlice(buf *bytes.Buffer, values []any) bool {
	if values == nil {
		buf.WriteString("null")
		return true
	}
	for _, value := range values {
		if !isSimpleScalar(value) {
			return false
		}
	}

	buf.WriteByte('[')
	for i, value := range values {
		if i > 0 {
			buf.WriteByte(',')
		}
		_ = appendSimpleScalar(buf, value)
	}
	buf.WriteByte(']')
	return true
}

func appendSimpleStringSlice(buf *bytes.Buffer, values []string) bool {
	if values == nil {
		buf.WriteString("null")
		return true
	}
	buf.WriteByte('[')
	for i, value := range values {
		if i > 0 {
			buf.WriteByte(',')
		}
		appendJSONString(buf, value)
	}
	buf.WriteByte(']')
	return true
}

func isSimpleScalar(value any) bool {
	switch value.(type) {
	case nil, string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr:
		return true
	default:
		return false
	}
}

func appendBool(buf *bytes.Buffer, value bool) {
	var digits [5]byte
	buf.Write(strconv.AppendBool(digits[:0], value))
}

func appendInt(buf *bytes.Buffer, value int64) {
	var digits [20]byte
	buf.Write(strconv.AppendInt(digits[:0], value, 10))
}

func appendUint(buf *bytes.Buffer, value uint64) {
	var digits [20]byte
	buf.Write(strconv.AppendUint(digits[:0], value, 10))
}

func appendJSONString(buf *bytes.Buffer, value string) {
	const hex = "0123456789abcdef"
	buf.WriteByte('"')
	start := 0
	for i := 0; i < len(value); {
		if b := value[i]; b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			buf.WriteString(value[start:i])
			switch b {
			case '\\', '"':
				buf.WriteByte('\\')
				buf.WriteByte(b)
			case '\b':
				buf.WriteString(`\b`)
			case '\f':
				buf.WriteString(`\f`)
			case '\n':
				buf.WriteString(`\n`)
			case '\r':
				buf.WriteString(`\r`)
			case '\t':
				buf.WriteString(`\t`)
			default:
				buf.WriteString(`\u00`)
				buf.WriteByte(hex[b>>4])
				buf.WriteByte(hex[b&0xF])
			}
			i++
			start = i
			continue
		}

		r, size := utf8.DecodeRuneInString(value[i:])
		if r == utf8.RuneError && size == 1 {
			buf.WriteString(value[start:i])
			buf.WriteRune(utf8.RuneError)
			i += size
			start = i
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			buf.WriteString(value[start:i])
			if r == '\u2028' {
				buf.WriteString(`\u2028`)
			} else {
				buf.WriteString(`\u2029`)
			}
			i += size
			start = i
			continue
		}
		i += size
	}
	buf.WriteString(value[start:])
	buf.WriteByte('"')
}
