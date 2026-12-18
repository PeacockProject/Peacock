package main

// catalog_bridge.go — signed genmirror catalog bindings.
//
// The catalog is the only source of supported-device facts in the device
// hub. RefreshCatalog fetches devices.toml (+ .sig), falls back to the
// verified cache when offline, and emits catalog:state so the UI can show
// "using cached catalog" notices.

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"peacock/internal/catalog"
)

func (a *App) catalogClientOrErr() (*catalog.Client, string) {
	a.catalogMu.RLock()
	client := a.catalogClient
	errMsg := a.catalogErr
	a.catalogMu.RUnlock()
	if client == nil {
		if errMsg == "" {
			errMsg = "catalog client unavailable"
		}
		return nil, errMsg
	}
	return client, ""
}

// RefreshCatalog fetches and verifies devices.toml, updates the in-memory
// catalog and emits catalog:state. Wails-bound.
func (a *App) RefreshCatalog() catalog.Status {
	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		st := catalog.Status{Error: errMsg}
		a.emitCatalogStatus(st)
		return st
	}
	a.catalogRefreshMu.Lock()
	defer a.catalogRefreshMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cat, err := client.Refresh(ctx)
	if err != nil {
		st := client.Status()
		if st.Error == "" {
			st.Error = err.Error()
		}
		a.emitCatalogStatus(st)
		return st
	}
	a.catalogMu.Lock()
	a.catalogData = cat
	a.catalogMu.Unlock()
	st := client.Status()
	a.emitCatalogStatus(st)
	return st
}

// CatalogStatus returns the last known catalog status without refreshing.
func (a *App) CatalogStatus() catalog.Status {
	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		return catalog.Status{Error: errMsg}
	}
	return client.Status()
}

func (a *App) emitCatalogStatus(st catalog.Status) {
	if b, err := json.Marshal(st); err == nil {
		a.emit("catalog:state", string(b))
	}
}

// ensureCatalog returns the in-memory catalog, refreshing through the verified
// cache/network on first use.
func (a *App) ensureCatalog(ctx context.Context) (*catalog.Catalog, error) {
	if cat := a.currentCatalog(); cat != nil {
		return cat, nil
	}
	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		return nil, errors.New(errMsg)
	}
	cat, err := client.Refresh(ctx)
	if err != nil {
		return nil, err
	}
	a.catalogMu.Lock()
	a.catalogData = cat
	a.catalogMu.Unlock()
	// Emit without holding catalogRefreshMu; Refresh happens inline above but
	// the UI still wants catalog:state for the first fetch.
	a.emitCatalogStatus(client.Status())
	return cat, nil
}

// CatalogDevices returns the verifiable device list from the signed catalog.
func (a *App) CatalogDevices() ([]catalog.Device, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cat, err := a.ensureCatalog(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]catalog.Device, len(cat.Devices))
	copy(out, cat.Devices)
	return out, nil
}

// CatalogFlavors returns the signed blueprint/flavor index for the picker.
func (a *App) CatalogFlavors() ([]catalog.Flavor, error) {
	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		return nil, errors.New(errMsg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	idx, err := client.FlavorIndex(ctx)
	if err != nil {
		return nil, err
	}
	return idx.Flavors, nil
}
