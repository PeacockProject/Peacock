package catalog

// minisign.go — the subset of the minisign format the genmirror uses.
//
// The feather project's verifier (feather/src/verify.c) is the reference
// implementation: signatures are plain Ed25519 over the file bytes (NOT the
// stock minisign Blake2b prehash), plus a second "global" signature over
// sig || trusted_comment so the comment cannot be swapped.
//
// File layout:
//
//	pubkey: line 1 "untrusted comment: ..."
//	        line 2 base64(alg[2] key_id[8] pk[32])
//
//	.sig:   line 1 "untrusted comment: ..."
//	        line 2 base64(alg[2] key_id[8] sig[64])
//	        line 3 "trusted comment: <text>"
//	        line 4 base64(global_sig[64])
//
// alg is little-endian "Ed" (0x4564). The legacy hashed "ED" (0x4445) is
// rejected, matching feather.

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	miniSignAlgEd     uint16 = 0x4564 // little-endian "Ed"
	miniSignAlgHashed uint16 = 0x4445 // little-endian "ED" — legacy, rejected
	pubKeyRawBytes           = 42
	sigRawBytes              = 74
	keyIDBytes               = 8
)

// PublicKey is a parsed minisign public key.
type PublicKey struct {
	Alg   uint16
	KeyID [keyIDBytes]byte
	Key   [ed25519.PublicKeySize]byte
}

// Signature is a parsed minisign signature file.
type Signature struct {
	Alg            uint16
	KeyID          [keyIDBytes]byte
	Sig            [ed25519.SignatureSize]byte
	TrustedComment string
	GlobalSig      [ed25519.SignatureSize]byte
}

// LoadPublicKey reads and parses a minisign public key file.
func LoadPublicKey(path string) (*PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read public key: %w", err)
	}
	return ParsePublicKey(string(data))
}

// ParsePublicKey parses the textual minisign public key format.
func ParsePublicKey(text string) (*PublicKey, error) {
	lines := splitLines(text)
	if len(lines) < 2 {
		return nil, errors.New("minisign pubkey: missing key data line")
	}
	if !strings.HasPrefix(lines[0], "untrusted comment:") {
		return nil, errors.New("minisign pubkey: first line must start with 'untrusted comment:'")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[1]))
	if err != nil {
		return nil, fmt.Errorf("minisign pubkey: invalid base64: %w", err)
	}
	if len(raw) != pubKeyRawBytes {
		return nil, fmt.Errorf("minisign pubkey: expected %d decoded bytes, got %d", pubKeyRawBytes, len(raw))
	}
	alg := binary.LittleEndian.Uint16(raw[0:2])
	if alg == miniSignAlgHashed {
		return nil, errors.New("minisign pubkey: unsupported legacy hashed algorithm 'ED'")
	}
	if alg != miniSignAlgEd {
		return nil, fmt.Errorf("minisign pubkey: unsupported algorithm tag 0x%04x", alg)
	}
	pk := &PublicKey{Alg: alg}
	copy(pk.KeyID[:], raw[2:10])
	copy(pk.Key[:], raw[10:42])
	return pk, nil
}

// ParseSignature parses the textual minisign signature format.
func ParseSignature(text string) (*Signature, error) {
	lines := splitLines(text)
	if len(lines) < 4 {
		return nil, errors.New("minisign sig: expected four lines")
	}
	if !strings.HasPrefix(lines[0], "untrusted comment:") {
		return nil, errors.New("minisign sig: missing 'untrusted comment:' header")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[1]))
	if err != nil {
		return nil, fmt.Errorf("minisign sig: invalid signature base64: %w", err)
	}
	if len(raw) != sigRawBytes {
		return nil, fmt.Errorf("minisign sig: expected %d decoded bytes, got %d", sigRawBytes, len(raw))
	}
	alg := binary.LittleEndian.Uint16(raw[0:2])
	if alg == miniSignAlgHashed {
		return nil, errors.New("minisign sig: unsupported legacy hashed algorithm 'ED'")
	}
	if alg != miniSignAlgEd {
		return nil, fmt.Errorf("minisign sig: unsupported algorithm tag 0x%04x", alg)
	}
	sig := &Signature{Alg: alg}
	copy(sig.KeyID[:], raw[2:10])
	copy(sig.Sig[:], raw[10:74])

	if !strings.HasPrefix(lines[2], "trusted comment:") {
		return nil, errors.New("minisign sig: missing 'trusted comment:' line")
	}
	sig.TrustedComment = strings.TrimPrefix(lines[2], "trusted comment:")
	sig.TrustedComment = strings.TrimPrefix(sig.TrustedComment, " ")

	gsig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[3]))
	if err != nil {
		return nil, fmt.Errorf("minisign sig: invalid global signature base64: %w", err)
	}
	if len(gsig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("minisign sig: global signature wrong size (%d)", len(gsig))
	}
	copy(sig.GlobalSig[:], gsig)
	return sig, nil
}

// LoadSignature reads and parses a minisign .sig file.
func LoadSignature(path string) (*Signature, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read signature: %w", err)
	}
	return ParseSignature(string(data))
}

// VerifyBytes checks both the file signature and the trusted-comment
// signature. It fails closed on any mismatch.
func (pk *PublicKey) VerifyBytes(data []byte, sig *Signature) error {
	if pk == nil || sig == nil {
		return errors.New("minisign: nil key or signature")
	}
	if !bytes.Equal(pk.KeyID[:], sig.KeyID[:]) {
		return fmt.Errorf("minisign: signature key id mismatch (key %s, sig %s)", pk.Fingerprint(), fingerprint(sig.KeyID))
	}
	pub := ed25519.PublicKey(pk.Key[:])
	if !ed25519.Verify(pub, data, sig.Sig[:]) {
		return errors.New("minisign: file signature verification failed (Ed25519)")
	}
	globalMsg := make([]byte, 0, len(sig.Sig)+len(sig.TrustedComment))
	globalMsg = append(globalMsg, sig.Sig[:]...)
	globalMsg = append(globalMsg, sig.TrustedComment...)
	if !ed25519.Verify(pub, globalMsg, sig.GlobalSig[:]) {
		return errors.New("minisign: trusted-comment signature verification failed")
	}
	return nil
}

// VerifyFile verifies dataPath against a detached sigPath.
func (pk *PublicKey) VerifyFile(dataPath, sigPath string) error {
	data, err := os.ReadFile(dataPath)
	if err != nil {
		return fmt.Errorf("read signed file: %w", err)
	}
	sig, err := LoadSignature(sigPath)
	if err != nil {
		return err
	}
	if err := pk.VerifyBytes(data, sig); err != nil {
		return fmt.Errorf("%s: %w", dataPath, err)
	}
	return nil
}

// Fingerprint returns the minisign-style key fingerprint: the key id bytes
// reversed and hex-encoded uppercase.
func (pk *PublicKey) Fingerprint() string {
	if pk == nil {
		return ""
	}
	return fingerprint(pk.KeyID)
}

func fingerprint(id [keyIDBytes]byte) string {
	const hex = "0123456789ABCDEF"
	out := make([]byte, keyIDBytes*2)
	for i := 0; i < keyIDBytes; i++ {
		b := id[keyIDBytes-1-i]
		out[i*2] = hex[b>>4]
		out[i*2+1] = hex[b&0x0f]
	}
	return string(out)
}

// splitLines splits on '\n' and drops a trailing '\r' so CRLF files parse.
func splitLines(text string) []string {
	raw := strings.Split(text, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSuffix(line, "\r")
		if line == "" && len(out) > 0 {
			// Keep interior empty lines out of the way; minisign files
			// never need them.
			continue
		}
		out = append(out, line)
	}
	return out
}
