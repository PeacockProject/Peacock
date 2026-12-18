package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMinkernelHintStorePersistsSerialMapping(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "minkernel-hints.json")
	s := newMinkernelHintStore(path)
	s.remember("MinKernel-msm8953", "xiaomi-daisy")
	s.remember("R58M123", "oppo-a16")

	if got := s.hint("MinKernel-msm8953"); got != "xiaomi-daisy" {
		t.Fatalf("hint = %q, want xiaomi-daisy", got)
	}
	if got := s.hint("r58m123"); got != "oppo-a16" {
		t.Fatalf("case-insensitive hint = %q, want oppo-a16", got)
	}
	if got := s.hint("unknown"); got != "" {
		t.Fatalf("unknown hint = %q, want empty", got)
	}

	reloaded := newMinkernelHintStore(path)
	if got := reloaded.hint("MinKernel-msm8953"); got != "xiaomi-daisy" {
		t.Fatalf("reloaded hint = %q, want xiaomi-daisy", got)
	}
	if got := reloaded.hint("R58M123"); got != "oppo-a16" {
		t.Fatalf("reloaded second hint = %q, want oppo-a16", got)
	}
}

func TestMinkernelHintStorePendingAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hints.json")
	s := newMinkernelHintStore(path)
	s.setPending("xiaomi-ginkgo")
	if got := s.hint("MinKernel-ginkgo"); got != "xiaomi-ginkgo" {
		t.Fatalf("pending hint = %q, want xiaomi-ginkgo", got)
	}
	s.remember(" MinKernel-ginkgo ", " xiaomi-ginkgo ")
	s.setPending("")
	if got := s.hint("MinKernel-ginkgo"); got != "xiaomi-ginkgo" {
		t.Fatalf("remembered hint after pending clear = %q", got)
	}
	s.remember("", "xiaomi-daisy")
	s.remember("serial", "  ")
	if got := s.hint(""); got != "" {
		t.Fatalf("blank serial hint = %q", got)
	}

	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s2 := newMinkernelHintStore(bad); s2.hint("anything") != "" {
		t.Fatal("malformed hint file should load as empty")
	}
}
