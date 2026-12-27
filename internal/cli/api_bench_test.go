package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// largeAPIPayload builds a >=1 MiB JSON document shaped like a Zenodo
// search response: many records with nested metadata, creators and files.
var largeAPIPayload = func() []byte {
	var sb strings.Builder
	sb.WriteString(`{"hits":{"hits":[`)
	rec := `{"id":"12345678","created":"2026-01-15T10:30:00.000000+00:00","updated":"2026-01-16T14:20:00.000000+00:00","status":"published",` +
		`"metadata":{"title":"Benchmark Test Record: A Study of Performance Characteristics","description":"A realistic description long enough to simulate real-world payload sizes with several sentences of prose.","publication_date":"2026-01-15","resource_type":{"type":"dataset"},` +
		`"creators":[{"person_or_org":{"type":"personal","family_name":"Smith","given_name":"Alice"}},{"person_or_org":{"type":"personal","family_name":"Jones","given_name":"Bob"}}]},` +
		`"files":[{"key":"data.csv","size":1048576,"checksum":"md5:abcdef1234567890abcdef1234567890"}],"links":{"latest":"https://zenodo.org/api/records/12345679"}}`
	total := 0
	for i := 0; total < 1<<20; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		n := strings.Replace(rec, `"id":"12345678"`, fmt.Sprintf(`"id":"%d"`, 12345678+i), 1)
		sb.WriteString(n)
		total += len(n) + 1
	}
	sb.WriteString(`],"total":9999}}`)
	return []byte(sb.String())
}()

// The benchmarks below compare the two response-processing pipelines of
// `zenodo api get` on the same in-memory payload — decode followed by the
// output write — so transport and stdlib buffering noise does not drown out
// the cost of decoding and re-encoding the payload itself.

// BenchmarkAPIGetLargePayloadLegacy measures the pre-refactor pipeline:
// decode the response into `any` (a full interface{} DOM) and re-marshal it
// through MarshalIndent.
func BenchmarkAPIGetLargePayloadLegacy(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var result any
		if err := json.Unmarshal(largeAPIPayload, &result); err != nil {
			b.Fatal(err)
		}
		out, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			b.Fatal(err)
		}
		if _, err := io.Discard.Write(out); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkAPIGetLargePayloadRaw measures the new pipeline: decode into
// json.RawMessage and write the raw bytes directly, preserving the original
// key order and numeric precision without building a DOM.
func BenchmarkAPIGetLargePayloadRaw(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var result json.RawMessage
		if err := json.Unmarshal(largeAPIPayload, &result); err != nil {
			b.Fatal(err)
		}
		if _, err := io.Discard.Write(result); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLooksLegacyJSON(b *testing.B) {
	raw := []byte(`{"metadata":{"title":"Legacy shaped deposit","upload_type":"dataset","creators":[{"name":"Doe, Jane"},{"name":"Smith, John","person_or_org":{"type":"personal","family_name":"Smith","given_name":"John"}}]}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !looksLegacyJSON(raw) {
			b.Fatal("expected legacy shape")
		}
	}
}

func BenchmarkPrintJSONPrettyRaw(b *testing.B) {
	cmd := &cobra.Command{}
	cmd.SetOut(io.Discard)
	ctx := &CmdContext{App: &AppContext{Pretty: true}, Cmd: cmd}
	raw := json.RawMessage(largeAPIPayload)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := printJSON(ctx, raw); err != nil {
			b.Fatal(err)
		}
	}
}
