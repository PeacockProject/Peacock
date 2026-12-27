// Package portdev keeps development artifacts and signing keys out of the
// release package cache. Only packages explicitly built by the porter are shared.
package portdev

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var valid = regexp.MustCompile(`^[a-z0-9][a-z0-9_.+-]*$`)

func Valid(s string) bool { return valid.MatchString(s) }

func Root(work, device string) string { return filepath.Join(work, "ports", device) }

type Store struct {
	Root string
	key  ed25519.PrivateKey
}

func write(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".port-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func Open(work, device string) (*Store, error) {
	if !Valid(device) {
		return nil, fmt.Errorf("invalid device name %q", device)
	}
	dir := Root(work, device)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "signing.seed")
	seed, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		seed = make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		if _, err = f.Write(seed); err != nil {
			f.Close()
			return nil, err
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("invalid port key %s", path)
	}
	s := &Store{dir, ed25519.NewKeyFromSeed(seed)}
	return s, write(s.PublicKey(), []byte("untrusted comment: Peacock port "+device+"\n"+s.packet(s.key.Public().(ed25519.PublicKey))+"\n"))
}
func (s *Store) PublicKey() string { return filepath.Join(s.Root, "port.pub") }

// Feather's minisign packet uses the little-endian Ed algorithm tag.
func (s *Store) packet(data []byte) string {
	id := sha256.Sum256(s.key.Public().(ed25519.PublicKey))
	header := append([]byte{0x64, 0x45}, id[:8]...)
	return base64.StdEncoding.EncodeToString(append(header, data...))
}

func (s *Store) Publish(artifact, arch, name string) error {
	if !Valid(arch) || !Valid(name) || !strings.HasSuffix(artifact, "-"+arch+".feather") {
		return fmt.Errorf("invalid port artifact %q for %s", artifact, arch)
	}
	data, err := os.ReadFile(artifact)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(s.key, data)
	comment := "Peacock development package " + name
	global := ed25519.Sign(s.key, append(sig, comment...))
	body := "untrusted comment: Peacock port\n" + s.packet(sig) + "\ntrusted comment: " + comment + "\n" + base64.StdEncoding.EncodeToString(global) + "\n"
	dir := filepath.Join(s.Root, "shared", arch)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dest := filepath.Join(dir, name+".feather")
	if err = write(dest, data); err != nil {
		return err
	}
	return write(dest+".sig", []byte(body))
}
