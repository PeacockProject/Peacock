package main

import (
	"errors"

	"peacock/internal/devicewatch"
	"peacock/internal/oobe"
)

func (a *App) OOBEFingerprint() (string, error) {
	if a.GetDeviceState().State != devicewatch.StateOOBE {
		return "", errors.New("connect a phone running PeacockOS setup")
	}
	return oobe.Fingerprint(oobe.Address)
}

func (a *App) OOBEConnect(code string) error {
	a.deviceMu.RLock()
	ready := a.deviceState.State == devicewatch.StateOOBE
	a.deviceMu.RUnlock()
	if !ready {
		return errors.New("connect a phone running PeacockOS setup")
	}
	a.oobeMu.Lock()
	defer a.oobeMu.Unlock()
	if a.oobeClient != nil {
		a.oobeClient.Close()
	}
	c, err := oobe.Connect(oobe.Address, code)
	a.oobeClient = c
	return err
}

func (a *App) OOBEDisconnect() {
	a.oobeMu.Lock()
	defer a.oobeMu.Unlock()
	if a.oobeClient != nil {
		a.oobeClient.Close()
		a.oobeClient = nil
	}
}

func (a *App) OOBEPage() (*oobe.Page, error) {
	a.oobeMu.Lock()
	defer a.oobeMu.Unlock()
	if a.oobeClient == nil {
		return nil, nil
	}
	return a.oobeClient.Page()
}

func (a *App) OOBEAnswer(revision uint64, action string, values []string) error {
	a.oobeMu.Lock()
	defer a.oobeMu.Unlock()
	if a.oobeClient == nil {
		return errors.New("pair the phone first")
	}
	return a.oobeClient.Answer(revision, action, values)
}
