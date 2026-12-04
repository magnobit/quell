// Copyright 2026 Magnobit, Inc. All rights reserved.

package compile

import (
	"os"
	"testing"

	"github.com/magnobit/quell/internal/ir"
	"gopkg.in/yaml.v3"
)

type capabilityFile struct {
	LanguageVersion  string `yaml:"language_version"`
	IRVersion        string `yaml:"ir_version"`
	CompilerVersion  string `yaml:"compiler_version"`
	OptimizerVersion string `yaml:"optimizer_version"`
	Features         map[string]struct {
		Status string `yaml:"status"`
	} `yaml:"features"`
	Flags struct {
		CompileLanguage string `yaml:"compile_language"`
		DeviceProfile   string `yaml:"device_profile"`
	} `yaml:"flags"`
}

func TestCapabilityManifestMatchesToolchain(t *testing.T) {
	data, err := os.ReadFile("../capabilities.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc capabilityFile
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.LanguageVersion != LanguageVersion {
		t.Fatalf("language_version %s, compile.LanguageVersion %s", doc.LanguageVersion, LanguageVersion)
	}
	if doc.IRVersion != ir.CanonicalVersion {
		t.Fatalf("ir_version %s, canonical %s", doc.IRVersion, ir.CanonicalVersion)
	}
	if doc.CompilerVersion != CompilerVersion || doc.OptimizerVersion != OptimizerVersion {
		t.Fatalf("compiler/optimizer versions drifted: %+v", doc)
	}
	if doc.Flags.CompileLanguage == "" || doc.Flags.CompileLanguage == doc.Flags.DeviceProfile {
		t.Fatalf("device profile flag must stay distinct from compile --target: %+v", doc.Flags)
	}
	if doc.Flags.DeviceProfile != "--device" || doc.Flags.CompileLanguage != "--target" {
		t.Fatalf("flags %+v", doc.Flags)
	}
	got := FeatureStatus()
	if len(got) != len(doc.Features) {
		t.Fatalf("Go feature map has %d entries, yaml has %d", len(got), len(doc.Features))
	}
	for id, feat := range doc.Features {
		if got[id] != feat.Status {
			t.Fatalf("feature %s Go %q yaml %q", id, got[id], feat.Status)
		}
	}
	want := map[string]string{
		"quantum_fn":      "stable",
		"observables":     "stable",
		"bit_flip_noise":  "stable",
		"qir":             "partial",
		"qir_runner":      "unsupported",
		"cudaq_gpu":       "experimental",
		"parameter_shift": "supported",
	}
	for id, status := range want {
		got := doc.Features[id].Status
		if got != status {
			t.Fatalf("feature %s status %q, want %q", id, got, status)
		}
	}
	shipped := []string{"host_fn", "arrays", "quantum_fn", "observables", "finite_difference_gradient"}
	for _, id := range shipped {
		if doc.Features[id].Status == "roadmap" || doc.Features[id].Status == "unavailable" {
			t.Fatalf("shipped feature %s is labeled %s", id, doc.Features[id].Status)
		}
	}
}
