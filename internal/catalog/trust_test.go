package catalog

import (
	"strings"
	"testing"
)

func TestEmbeddedPublicKey(t *testing.T) {
	pk, err := EmbeddedPublicKey()
	if err != nil {
		t.Fatalf("EmbeddedPublicKey: %v", err)
	}
	if got, want := pk.Fingerprint(), "AB68740F45487FFA"; got != want {
		t.Fatalf("embedded key fingerprint = %s, want %s", got, want)
	}
	if strings.TrimSpace(EmbeddedPublicKeyText()) == "" {
		t.Fatal("embedded public key text is empty")
	}
}

func TestClientFallsBackToEmbeddedKey(t *testing.T) {
	t.Setenv("PEACOCK_GENMIRROR_PUBKEY", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PEACOCK_PORTS_DIR", t.TempDir())

	c, err := New(Options{BaseURL: "http://127.0.0.1:1", Channel: "edge", CacheDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New without local key: %v", err)
	}
	pk, err := c.PublicKey()
	if err != nil {
		t.Fatalf("PublicKey: %v", err)
	}
	if got, want := pk.Fingerprint(), "AB68740F45487FFA"; got != want {
		t.Fatalf("client key fingerprint = %s, want %s", got, want)
	}
}
