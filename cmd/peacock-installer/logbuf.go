package main

import "sync"

// logStore is an app-scoped, in-memory accumulation of installer output, keyed
// by event channel ("install:log"). Mirrors cmd/peacock-builder/logbuf.go.
//
// It exists because live log delivery is fire-and-forget EventsEmit: the log
// view only receives lines emitted AFTER it subscribes, so it silently misses
// whatever scrolled past before mount — which, during an install, is exactly
// the parted/mkfs/grub output you need when something failed. The store keeps
// the current run's history so Run.jsx can backfill via GetLog on mount and
// then tail the live event. Capped at maxLogChannelBytes, keeping the tail.
//
// Run.jsx has always called GetLog(); until now the installer binary simply
// had no such binding, so the call resolved to nothing and every install began
// with an empty log view.
const maxLogChannelBytes = 2 << 20 // 2 MiB per channel

type logStore struct {
	mu  sync.Mutex
	buf map[string][]byte
}

var appLog = &logStore{buf: make(map[string][]byte)}

func (s *logStore) append(event string, p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := append(s.buf[event], p...)
	if len(b) > maxLogChannelBytes {
		// Keep the tail; copy into a right-sized buffer so the old (large)
		// backing array can be GC'd instead of pinned by the slice header.
		tail := make([]byte, maxLogChannelBytes)
		copy(tail, b[len(b)-maxLogChannelBytes:])
		b = tail
	}
	s.buf[event] = b
}

func (s *logStore) get(event string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.buf[event])
}

func (s *logStore) clear(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.buf, event)
}

// GetLog returns the full accumulated output for a log channel ("install:log").
// The frontend calls this when the log view mounts, to backfill the history it
// missed before subscribing to the live event. Wails-bound.
func (a *App) GetLog(event string) string {
	return appLog.get(event)
}

// ClearLog resets a log channel. StartInstall calls it so a new run's view
// doesn't show output from a previous attempt. Wails-bound.
func (a *App) ClearLog(event string) {
	appLog.clear(event)
}
