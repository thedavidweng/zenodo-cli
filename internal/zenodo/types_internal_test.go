package zenodo

import (
	"encoding/json"
	"testing"
)

func TestRecordUnmarshalIDKinds(t *testing.T) {
	for _, tc := range []struct {
		name string
		json string
		want string
	}{
		{"string", `{"id":"abc123"}`, "abc123"},
		{"empty string", `{"id":""}`, ""},
		{"number", `{"id":12345678}`, "12345678"},
		{"negative number", `{"id":-12}`, "-12"},
		{"float", `{"id":1.9}`, "1"},
		{"exponent", `{"id":1e3}`, "1000"},
		{"boolean", `{"id":true}`, "true"},
		{"null", `{"id":null}`, "<nil>"},
		{"missing", `{}`, "<nil>"},
		{"duplicate mixed", `{"id":"abc","id":123}`, "123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rec Record
			if err := json.Unmarshal([]byte(tc.json), &rec); err != nil {
				t.Fatalf("UnmarshalJSON: %v", err)
			}
			if rec.ID != tc.want {
				t.Fatalf("ID = %q, want %q", rec.ID, tc.want)
			}
		})
	}
}

func TestHasLeadingStringID(t *testing.T) {
	for _, tc := range []struct {
		name string
		json string
		want bool
	}{
		{"first", `{"id":"123"}`, true},
		{"spaced", " { \"id\" : \"123\" }", true},
		{"numeric", `{"id":123}`, false},
		{"late", `{"metadata":{},"id":"123"}`, false},
		{"escaped key", `{"\u0069d":"123"}`, false},
		{"missing", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasLeadingStringID([]byte(tc.json)); got != tc.want {
				t.Fatalf("hasLeadingStringID = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsJSONInt(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"0", true},
		{"123", true},
		{"-123", true},
		{"-", false},
		{"", false},
		{"1.0", false},
		{"--1", false},
	} {
		if got := isJSONInt([]byte(tc.raw)); got != tc.want {
			t.Errorf("isJSONInt(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
