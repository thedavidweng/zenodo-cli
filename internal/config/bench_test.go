package config

import (
	"path/filepath"
	"testing"
)

func BenchmarkLoad(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg := &Config{
		CurrentProfile: "sandbox",
		Profiles: map[string]*Profile{
			"sandbox": {
				Token:   "bench-token-abc123",
				Sandbox: true,
				BaseURL: "https://sandbox.zenodo.org/api",
			},
			"production": {
				Token:   "prod-token-xyz789",
				Sandbox: false,
				BaseURL: "https://zenodo.org/api",
			},
		},
	}
	if err := Save(path, cfg); err != nil {
		b.Fatalf("setup Save: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		loaded, err := Load(path)
		if err != nil {
			b.Fatal(err)
		}
		_ = loaded
	}
}

func BenchmarkSave(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg := &Config{
		CurrentProfile: "sandbox",
		Profiles: map[string]*Profile{
			"sandbox": {
				Token:   "bench-token-abc123",
				Sandbox: true,
				BaseURL: "https://sandbox.zenodo.org/api",
			},
			"production": {
				Token:   "prod-token-xyz789",
				Sandbox: false,
				BaseURL: "https://zenodo.org/api",
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := Save(path, cfg); err != nil {
			b.Fatal(err)
		}
	}
}

var (
	benchBoolSink  bool
	benchCredsSink Credentials
)

func BenchmarkParseBool(b *testing.B) {
	inputs := []string{"1", "true", "TRUE", "yes", " false ", "0", "\tyes\n"}

	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		benchBoolSink = ParseBool(inputs[i%len(inputs)])
		i++
	}
}

func BenchmarkResolveClientConfigFromConfig(b *testing.B) {
	b.Setenv("ZENODO_TOKEN", "")
	b.Setenv("ZENODO_SANDBOX", "")
	b.Setenv("ZENODO_API_URL", "")

	cfg := &Config{
		CurrentProfile: DefaultProfile,
		Profiles: map[string]*Profile{
			DefaultProfile: {Token: "bench-token-abc123"},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		creds, err := ResolveClientConfigFromConfig(cfg, "", false, true)
		if err != nil {
			b.Fatal(err)
		}
		benchCredsSink = creds
	}
}
