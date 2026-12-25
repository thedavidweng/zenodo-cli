package zenodo

import (
	"encoding/json"
	"testing"
)

func BenchmarkFlexIDString(b *testing.B) {
	raw := []byte(`"12345678"`)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var id flexID
		if err := id.UnmarshalJSON(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFlexIDNumeric(b *testing.B) {
	raw := []byte(`12345678`)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var id flexID
		if err := id.UnmarshalJSON(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFlexIDEscapedString(b *testing.B) {
	raw := []byte(`"1234\"5678"`)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var id flexID
		if err := id.UnmarshalJSON(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRecordUnmarshalMissingID(b *testing.B) {
	payload := []byte(`{"created":"2026-01-15T10:30:00Z","status":"draft","metadata":{"title":"No ID","description":"d","publication_date":"2026-01-15","resource_type":{"type":"dataset"}}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var rec Record
		if err := json.Unmarshal(payload, &rec); err != nil {
			b.Fatal(err)
		}
	}
}
