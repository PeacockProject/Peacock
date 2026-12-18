package main

// minkernel_hints.go — remembers which catalog port was pushed into MinKernel.
//
// MinKernel stage0 reports a product string ("MinKernel" on QCOM, the shipped
// "MimKermel23" typo on MTK) that is identical across models, so the watcher
// cannot derive the catalog port from fastboot alone. Stage 1 knows the port
// it is flashing; this store remembers that port for the fastboot serial that
// comes back, persisted under the peacock var dir so an app restart while the
// phone sits in MinKernel fastboot still resolves to the right recipe.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type minkernelHintStore struct {
	mu      sync.Mutex
	path    string
	hints   map[string]string
	pending string
}

type minkernelHintsFile struct {
	Hints map[string]string `json:"hints"`
}

func newMinkernelHintStore(path string) *minkernelHintStore {
	s := &minkernelHintStore{
		path:  path,
		hints: make(map[string]string),
	}
	s.load()
	return s
}

func (s *minkernelHintStore) load() {
	if s == nil || s.path == "" {
		return
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var f minkernelHintsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return
	}
	s.mu.Lock()
	for serial, port := range f.Hints {
		serial = strings.TrimSpace(serial)
		port = strings.TrimSpace(port)
		if serial != "" && port != "" {
			s.hints[serial] = port
		}
	}
	s.mu.Unlock()
}

func (s *minkernelHintStore) persistLocked() {
	if s == nil || s.path == "" {
		return
	}
	b, err := json.MarshalIndent(minkernelHintsFile{Hints: s.hints}, "", "  ")
	if err != nil {
		return
	}
	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, s.path)
}

// setPending records the port being flashed while stage 1 runs, before the
// phone has re-enumerated with its MinKernel fastboot serial.
func (s *minkernelHintStore) setPending(port string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.pending = strings.TrimSpace(port)
	s.mu.Unlock()
}

// remember associates a fastboot serial with the catalog port pushed to it
// and persists the mapping.
func (s *minkernelHintStore) remember(serial, port string) {
	if s == nil {
		return
	}
	serial = strings.TrimSpace(serial)
	port = strings.TrimSpace(port)
	if serial == "" || port == "" {
		return
	}
	s.mu.Lock()
	s.hints[serial] = port
	s.persistLocked()
	s.mu.Unlock()
}

// hint returns the catalog port for a MinKernel fastboot serial, or the
// in-flight pending port while stage 1 waits for MinKernel to appear.
func (s *minkernelHintStore) hint(serial string) string {
	if s == nil {
		return ""
	}
	serial = strings.TrimSpace(serial)
	s.mu.Lock()
	defer s.mu.Unlock()
	if serial != "" {
		if port := s.hints[serial]; port != "" {
			return port
		}
		for known, port := range s.hints {
			if strings.EqualFold(known, serial) {
				return port
			}
		}
	}
	return s.pending
}
