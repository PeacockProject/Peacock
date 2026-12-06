package native

import (
	"fmt"
	"strings"
	"testing"

	"peacock/internal/manifest"
)

func TestParseConstraint(t *testing.T) {
	t.Parallel()

	cases := []struct {
		spec    string
		want    []versionCheck
		wantErr string
	}{
		{spec: ">=48,<49", want: []versionCheck{{">=", "48"}, {"<", "49"}}},
		{spec: " = 1.2.3 ", want: []versionCheck{{"=", "1.2.3"}}},
		{spec: "1.2.3", want: []versionCheck{{"=", "1.2.3"}}},
		{spec: "!=49,>=48", want: []versionCheck{{"!=", "49"}, {">=", "48"}}},
		{spec: "<=2:1.0", want: []versionCheck{{"<=", "2:1.0"}}},
		{spec: "", wantErr: "empty version constraint"},
		{spec: ">=48,", wantErr: "empty comparison"},
		{spec: ">= ", wantErr: "missing version"},
		{spec: "^48", wantErr: "invalid version"},
		{spec: ">=48 <49", wantErr: "invalid version"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.spec, func(t *testing.T) {
			t.Parallel()
			got, err := parseConstraint(tc.spec)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("parseConstraint(%q) error = %v, want %q", tc.spec, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConstraint(%q): %v", tc.spec, err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("parseConstraint(%q) = %+v, want %+v", tc.spec, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("parseConstraint(%q)[%d] = %+v, want %+v", tc.spec, i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestCompareVersions(t *testing.T) {
	t.Parallel()

	cases := []struct {
		a, b string
		want int
	}{
		{"48.7_1", "48.7_1", 0},
		{"48.7_1", "48", 1},
		{"48", "48.7_1", -1},
		{"48.7_1", "48.7", 1},
		{"49.0_1", "48.7_1", 1},
		{"1.2.10", "1.2.3", 1},
		{"1.01", "1.1", 0},
		{"1.0", "1.0.0", -1},
		{"1.0~rc1", "1.0", -1},
		{"1.0", "1.0~rc1", 1},
		{"1.0~rc1", "1.0~rc2", -1},
		{"1:2.0", "2.0", 1},
		{"2.0", "1:2.0", -1},
		{"1.0a", "1.0", 1},
		{"1.0", "1.0a", -1},
		{"1.0-1", "1.0_1", 0},
		{"", "", 0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.a+"_vs_"+tc.b, func(t *testing.T) {
			t.Parallel()
			if got := compareVersions(tc.a, tc.b); got != tc.want {
				t.Fatalf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestVersionCheckSatisfies(t *testing.T) {
	t.Parallel()

	checks := map[string]versionCheck{
		"eq":  {"=", "48.7_1"},
		"ne":  {"!=", "49"},
		"gt":  {">", "48"},
		"ge":  {">=", "48"},
		"lt":  {"<", "49"},
		"le":  {"<=", "48.7_1"},
		"bad": {"~=", "48"},
	}
	cases := []struct {
		check string
		pass  bool
	}{
		{"eq", true},
		{"ne", true},
		{"gt", true},
		{"ge", true},
		{"lt", true},
		{"le", true},
		{"bad", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.check, func(t *testing.T) {
			t.Parallel()
			if got := checks[tc.check].satisfies("48.7_1"); got != tc.pass {
				t.Fatalf("%+v.satisfies(48.7_1) = %v, want %v", checks[tc.check], got, tc.pass)
			}
		})
	}
	if checks["lt"].satisfies("49.0_1") {
		t.Fatal("<49 accepted 49.0_1")
	}
	if checks["ne"].satisfies("49") {
		t.Fatal("!=49 accepted the exact version 49")
	}
	if !checks["ne"].satisfies("49.0_1") {
		t.Fatal("!=49 rejected 49.0_1; only the exact version should be excluded")
	}
}

func TestCheckConstraints(t *testing.T) {
	t.Parallel()

	versions := map[string]string{
		"gnome-shell": "48.7_1",
		"glibc":       "2.41_1",
	}
	resolve := func(name string) (string, string, error) {
		version, ok := versions[name]
		if !ok {
			return "", "", fmt.Errorf("package %q is not available", name)
		}
		return version, "repository", nil
	}

	cases := []struct {
		name    string
		cons    map[string]string
		wantErr string
	}{
		{name: "range satisfied", cons: map[string]string{"gnome-shell": ">=48,<49"}},
		{name: "multiple satisfied", cons: map[string]string{"gnome-shell": ">=48,<49", "glibc": ">=2.34"}},
		{name: "exact satisfied", cons: map[string]string{"gnome-shell": "48.7_1"}},
		{name: "range not satisfied", cons: map[string]string{"gnome-shell": ">=49"}, wantErr: "not satisfied"},
		{name: "not equal", cons: map[string]string{"gnome-shell": "!=48.7_1"}, wantErr: "not satisfied"},
		{name: "missing package", cons: map[string]string{"missing": ">=1"}, wantErr: "cannot check"},
		{name: "invalid spec", cons: map[string]string{"gnome-shell": ">=48,"}, wantErr: "invalid [native.constraints]"},
		{name: "invalid name", cons: map[string]string{"bad name": ">=1"}, wantErr: "invalid package name"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkConstraints(tc.cons, resolve)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("checkConstraints(%v): %v", tc.cons, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkConstraints(%v) error = %v, want %q", tc.cons, err, tc.wantErr)
			}
		})
	}
}

func TestPackageVersionParsers(t *testing.T) {
	t.Parallel()

	if got := xbpsVersion("gnome-shell", "gnome-shell-48.7_1\n"); got != "48.7_1" {
		t.Fatalf("xbpsVersion(installed shape) = %q, want 48.7_1", got)
	}
	if got := xbpsVersion("gnome-shell", "gnome-shell-48.7_1\ngnome-shell-49.0_1\n"); got != "49.0_1" {
		t.Fatalf("xbpsVersion(multiple repos) = %q, want the highest version", got)
	}
	if got := xbpsVersion("gnome-shell", "48.7_1\n"); got != "48.7_1" {
		t.Fatalf("xbpsVersion(version-only shape) = %q, want 48.7_1", got)
	}
	if got := apkInstalledVersion("gnome-shell", "gnome-shell-48.7-r0\n"); got != "48.7-r0" {
		t.Fatalf("apkInstalledVersion() = %q, want 48.7-r0", got)
	}
	if got := apkPolicyVersion("gnome-shell policy:\n  48.7-r0:\n    lib/apk/db/installed\n"); got != "48.7-r0" {
		t.Fatalf("apkPolicyVersion() = %q, want 48.7-r0", got)
	}
	if got := colonField("Name : gnome-shell\nVersion : 48.7-1\n", "Version"); got != "48.7-1" {
		t.Fatalf("colonField() = %q, want 48.7-1", got)
	}
	if got := bestVersionText("48.7-1\n49.0-1\n"); got != "49.0-1" {
		t.Fatalf("bestVersionText() = %q, want 49.0-1", got)
	}
}

func TestValidateConstraints(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		cons    map[string]map[string]string
		flavor  string
		wantErr string
	}{
		{
			name: "valid wildcard and flavor",
			cons: map[string]map[string]string{
				"*":    {"glibc": ">=2.34"},
				"void": {"gnome-shell": ">=48,<49"},
			},
			flavor: "void",
		},
		{
			name:    "unknown flavor",
			cons:    map[string]map[string]string{"voidx": {"gnome-shell": ">=48"}},
			flavor:  "void",
			wantErr: "unknown flavor",
		},
		{
			name:    "bad spec",
			cons:    map[string]map[string]string{"void": {"gnome-shell": ">=48,"}},
			flavor:  "void",
			wantErr: "invalid [native.constraints]",
		},
		{
			name:    "bad name",
			cons:    map[string]map[string]string{"void": {"bad name": ">=48"}},
			flavor:  "void",
			wantErr: "invalid package name",
		},
		{
			name:   "no constraints",
			flavor: "void",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pkg := &manifest.Package{}
			pkg.Native.Constraints = tc.cons
			err := ValidateConstraints(pkg, tc.flavor)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateConstraints(%v): %v", tc.cons, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateConstraints(%v) error = %v, want %q", tc.cons, err, tc.wantErr)
			}
		})
	}
	if err := ValidateConstraints(nil, "void"); err != nil {
		t.Fatalf("ValidateConstraints(nil) = %v, want nil", err)
	}
}

func TestFormatConstraints(t *testing.T) {
	t.Parallel()
	got := FormatConstraints(map[string]string{
		"gnome-shell": ">=48,<49",
		"glibc":       ">=2.34",
	})
	want := "glibc >=2.34, gnome-shell >=48,<49"
	if got != want {
		t.Fatalf("FormatConstraints() = %q, want %q", got, want)
	}
}
