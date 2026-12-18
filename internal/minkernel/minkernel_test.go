package minkernel

import "testing"

func TestIsProduct(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"MinKernel", true},
		{"minkernel", true},
		{"Minkernel", true},
		{"MINKERNEL", true},
		{" MIN KERNEL ", false},
		{"OKAYMinKernel", true},
		{"MimKermel23", true},
		{"OKAYMimKermel23", true},
		{"okaymimkermel23", true},
		{"MinKernel-ginkgo", false},
		{"daisy", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsProduct(tc.in); got != tc.want {
			t.Errorf("IsProduct(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestProductFamilies(t *testing.T) {
	if !IsQCOMProduct("MinKernel") || IsQCOMProduct("MimKermel23") {
		t.Fatal("QCOM product classification wrong")
	}
	if !IsMTKProduct("MimKermel23") || !IsMTKProduct("OKAYMimKermel23") || IsMTKProduct("MinKernel") {
		t.Fatal("MTK product classification wrong")
	}
}

func TestSerialHelpers(t *testing.T) {
	if !IsSerial("MinKernel-msm8953") || !IsSerial("MinKernel-ginkgo") || !IsSerial("minkernel") {
		t.Fatal("expected MinKernel serial prefixes to match")
	}
	if IsSerial("18002ff0") || IsSerial("") {
		t.Fatal("unrelated serial matched")
	}
	if got := SerialCodename("MinKernel-ginkgo"); got != "ginkgo" {
		t.Fatalf("SerialCodename = %q, want ginkgo", got)
	}
	if got := SerialCodename("MinKernel-msm8953"); got != "msm8953" {
		t.Fatalf("SerialCodename = %q, want msm8953", got)
	}
	if got := SerialCodename("18002ff0"); got != "" {
		t.Fatalf("SerialCodename unrelated = %q", got)
	}
}

func TestProductMatches(t *testing.T) {
	cases := []struct {
		require string
		actual  string
		want    bool
	}{
		{"", "anything", true},
		{"MinKernel", "Minkernel", true},
		{"MinKernel", "MimKermel23", true},
		{"MinKernel", "OKAYMinKernel", true},
		{"MinKernel", "OKAYMimKermel23", true},
		{"MimKermel23", "MinKernel", true},
		{"MinKernel", "stockrom", false},
		{"MinKernel", "", false},
		{"daisy", "daisy", true},
		{"daisy", "daisy_global", true},
		{"daisy", "ginkgo", false},
	}
	for _, tc := range cases {
		if got := ProductMatches(tc.require, tc.actual); got != tc.want {
			t.Errorf("ProductMatches(%q, %q) = %v, want %v", tc.require, tc.actual, got, tc.want)
		}
	}
	if got := NormalizeProduct("OKAYMimKermel23"); got != CanonicalProduct {
		t.Fatalf("NormalizeProduct = %q, want %q", got, CanonicalProduct)
	}
	if got := NormalizeProduct(" daisy "); got != "daisy" {
		t.Fatalf("NormalizeProduct passthrough = %q", got)
	}
}

func TestParseFastbootProduct(t *testing.T) {
	cases := []struct {
		out  string
		want string
	}{
		{"product: MinKernel\nfinished. total time: 0.001s\n", "MinKernel"},
		{"(bootloader) product: daisy_a\r\n", "daisy_a"},
		{"product: OKAYMimKermel23\n", "OKAYMimKermel23"},
		{"OKAYMimKermel23", "OKAYMimKermel23"},
		{"finished. total time: 0.001s\n", ""},
	}
	for _, tc := range cases {
		if got := ParseFastbootProduct(tc.out); got != tc.want {
			t.Errorf("ParseFastbootProduct(%q) = %q, want %q", tc.out, got, tc.want)
		}
	}
}
