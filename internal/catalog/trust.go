package catalog

// trust.go — the compiled-in genmirror trust anchor.
//
// Release binaries are downloaded without a PRP checkout or maintainer key
// directory, so the public minisign key must travel inside the binary. Keep
// genmirror.pub byte-identical to
// PRP/initramfs/rootfs/etc/feather/genmirror.pub.

import (
	_ "embed"
	"fmt"
)

//go:embed genmirror.pub
var embeddedPubKey string

// EmbeddedPublicKeyText returns the compiled-in genmirror public key.
func EmbeddedPublicKeyText() string {
	return embeddedPubKey
}

// EmbeddedPublicKey parses the compiled-in genmirror public key.
func EmbeddedPublicKey() (*PublicKey, error) {
	pk, err := ParsePublicKey(embeddedPubKey)
	if err != nil {
		return nil, fmt.Errorf("embedded genmirror public key: %w", err)
	}
	return pk, nil
}

// DefaultPublicKey loads the genmirror public key from an override path when
// one exists (environment, maintainer key dir, or PRP checkout), otherwise
// from the copy embedded in the binary.
func DefaultPublicKey() (*PublicKey, error) {
	if p := DefaultPubKeyPath(); p != "" {
		return LoadPublicKey(p)
	}
	return EmbeddedPublicKey()
}
