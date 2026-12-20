package main

import (
	"archive/zip"
	"encoding/json"
	"testing"
)

func TestInstallationAnimationTimebase(t *testing.T) {
	archive, err := zip.OpenReader("frontend/src/motion/peacock-install.lottie")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	animation, err := archive.Open("a/main.json")
	if err != nil {
		t.Fatal(err)
	}
	defer animation.Close()
	var timeline struct {
		InPoint float64 `json:"ip"`
	}
	if err := json.NewDecoder(animation).Decode(&timeline); err != nil {
		t.Fatal(err)
	}
	// Lumetrope exports absolute markers. dotLottie seeks relative to the
	// in-point, so an in-point of 118 plays the ADB artwork for "none".
	if timeline.InPoint != 0 {
		t.Fatalf("set the composition in-point to zero, got %v", timeline.InPoint)
	}
}
