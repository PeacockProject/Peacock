package main

import "testing"

func TestDaisyUpdateEligibility(t *testing.T) {
	for _, tt := range []struct {
		installed, latest string
		want              bool
	}{
		{"", "0.0.21-1", false}, {"", "0.0.22-1", false}, {"0.0.21", "0.0.22-1", false}, {"0.0.22", "0.0.22-1", false},
		{"0.0.23", "0.0.22-1", false}, {"0.0.22", "0.0.23-1", true}, {"", "bad", false},
	} {
		if newerDaisyUpdate(tt.installed, tt.latest) != tt.want {
			t.Fatalf("%+v", tt)
		}
	}
}
