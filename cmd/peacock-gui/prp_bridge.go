package main

// prp_bridge.go — Wails bindings for the PRP SSH control session.
//
// The Go client (internal/prp) owns the NDJSON protocol, heartbeat and
// package/clock forwarding. This file adapts it to the frontend: typed
// helpers, prompt answer routing, and Wails events for task state, resources
// and terminal streams.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"peacock/internal/catalog"
	"peacock/internal/prp"
)

// TerminalOpenResult is terminal.open's reply.
type TerminalOpenResult struct {
	TerminalID string `json:"terminalId"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
}

// PRPConnect dials SSH, starts `prpd session`, performs the hello handshake
// and returns the initial snapshot. Wails-bound.
func (a *App) PRPConnect() (*prp.Snapshot, error) {
	client, err := a.ensurePRPClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	snap, err := client.Connect(ctx)
	if err != nil {
		return nil, err
	}
	a.prpMu.Lock()
	a.prpSnapshot = snap
	a.prpMu.Unlock()
	a.emitPRPState(snap.State)
	a.appendPRPLog(fmt.Sprintf("prp: connected to %s (%s) session=%s\n", firstNonEmptyStr(snap.Device.Name, snap.Device.Port, snap.Device.Codename), snap.Device.PRPVersion, snap.SessionID))
	return snap, nil
}

// PRPDisconnect closes the live PRP control session.
func (a *App) PRPDisconnect() error {
	a.prpMu.Lock()
	client := a.prpClient
	a.prpMu.Unlock()
	if client == nil {
		return nil
	}
	return client.Close()
}

// PRPCall is the generic escape hatch for prpd methods. Wails-bound.
func (a *App) PRPCall(method, paramsJSON string) (string, error) {
	method = strings.TrimSpace(method)
	if method == "" {
		return "", errors.New("method is required")
	}
	client, err := a.getPRPClient()
	if err != nil {
		return "", err
	}
	return client.CallString(context.Background(), method, paramsJSON)
}

func (a *App) emitPRPState(st prp.State) {
	if b, err := json.Marshal(st); err == nil {
		a.emit("prp:state", string(b))
	}
}

func (a *App) refreshPRPState() {
	client, err := a.getPRPClient()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := client.State(ctx)
	if err != nil {
		return
	}
	a.prpMu.Lock()
	snap := a.prpSnapshot
	if snap != nil {
		cp := *snap
		cp.State = *st
		cp.ActiveTask = st.ActiveTask
		cp.LastResult = st.LastResult
		a.prpSnapshot = &cp
	}
	a.prpMu.Unlock()
	a.emitPRPState(*st)
}

func (a *App) appendPRPLog(text string) {
	if text == "" {
		return
	}
	appLog.append("prp:log", []byte(text))
	a.emit("prp:log", text)
	a.prpLogMu.Lock()
	if a.prpLogFile == nil {
		if _, f, err := openSessionLog(defaultWorkDir(), "prp-session"); err == nil {
			a.prpLogFile = f
		}
	}
	if a.prpLogFile != nil {
		_, _ = io.WriteString(a.prpLogFile, text)
	}
	a.prpLogMu.Unlock()
}

// ensurePRPClient returns the app's PRP client, constructing it on first use.
func (a *App) ensurePRPClient() (*prp.Client, error) {
	a.prpMu.Lock()
	defer a.prpMu.Unlock()
	if a.prpClient != nil {
		return a.prpClient, nil
	}
	addr := strings.TrimSpace(os.Getenv("PEACOCK_PRP_ADDR"))
	if addr == "" {
		a.deviceMu.RLock()
		st := a.deviceState
		a.deviceMu.RUnlock()
		if st.PRP != nil && st.PRP.Address != "" {
			addr = st.PRP.Address
		}
	}
	if addr == "" {
		addr = prp.DefaultPRPAddr
	}
	fetcher := &prp.PackageFetcher{
		BaseURL:  a.prpPackageBaseURL(),
		KeyPath:  catalog.DefaultPubKeyPath(),
		CacheDir: prp.DefaultPackageCacheDir(),
		Logf: func(msg string) {
			a.appendPRPLog("prp: " + msg + "\n")
		},
	}
	var client *prp.Client
	opts := prp.ClientOptions{
		SSH: prp.SSHOptions{
			Addr:          addr,
			KnownHostsDir: prp.DefaultKnownHostsDir(),
			HostID:        addr,
			// PRP recovery is a monolithic initramfs: dropbear generates a
			// fresh host key on every recovery boot, including the reboot
			// after flashing a new recovery image. Remember the latest pin
			// instead of blocking the continuous MinKernel -> PRP -> install
			// flow on a key that can never stay stable across boots.
			AcceptHostKeyChange: true,
			Logf:                func(msg string) { a.appendPRPLog(msg + "\n") },
		},
		Packages:   fetcher,
		OnEvent:    a.onPRPEvent,
		OnPrompt:   a.onPRPPrompt,
		OnResource: a.onPRPResource,
		OnClosed:   func(err error) { a.onPRPClosed(client, err) },
		Logf:       func(msg string) { a.appendPRPLog(msg + "\n") },
	}
	client = prp.NewClient(opts)
	a.prpClient = client
	return client, nil
}

func (a *App) prpPackageBaseURL() string {
	client, errMsg := a.catalogClientOrErr()
	if client == nil {
		_ = errMsg
		return ""
	}
	arch := "aarch64"
	if cat := a.currentCatalog(); cat != nil {
		a.deviceMu.RLock()
		st := a.deviceState
		a.deviceMu.RUnlock()
		if d := cat.Match(catalog.MatchInput{Port: st.MatchedPort, Codename: st.Codename}); d != nil && d.Arch != "" {
			arch = d.Arch
		}
	}
	return client.BaseURL() + "/" + client.Channel() + "/" + arch
}

func (a *App) getPRPClient() (*prp.Client, error) {
	a.prpMu.Lock()
	client := a.prpClient
	a.prpMu.Unlock()
	if client == nil || !client.Connected() {
		return nil, prp.ErrNotConnected
	}
	return client, nil
}

func (a *App) onPRPEvent(event string, data json.RawMessage) {
	if strings.HasPrefix(event, "task.") {
		env := struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}{Event: event, Data: data}
		if b, err := json.Marshal(env); err == nil {
			a.emit("prp:task", string(b))
		}
		if event == "task.log" {
			var line prp.TaskLogLine
			if err := json.Unmarshal(data, &line); err == nil && line.Text != "" {
				text := line.Text
				if !strings.HasSuffix(text, "\n") {
					text += "\n"
				}
				a.appendPRPLog(text)
			}
		}
	}
	switch event {
	case "terminal.data":
		a.emit("prp:terminal:data", string(data))
	case "terminal.exit":
		a.emit("prp:terminal:exit", string(data))
	case "state.changed":
		go a.refreshPRPState()
	}
}

func (a *App) onPRPPrompt(ctx context.Context, req prp.PromptRequest) (prp.PromptAnswer, error) {
	if req.PromptID == "" {
		req.PromptID = fmt.Sprintf("prompt-%d", time.Now().UnixNano())
	}
	ch := make(chan prp.PromptAnswer, 1)
	a.promptMu.Lock()
	a.prompts[req.PromptID] = ch
	a.promptMu.Unlock()
	defer func() {
		a.promptMu.Lock()
		delete(a.prompts, req.PromptID)
		a.promptMu.Unlock()
	}()
	if b, err := json.Marshal(req); err == nil {
		a.emit("prp:prompt", string(b))
	}
	timer := time.NewTimer(5 * time.Minute)
	defer timer.Stop()
	select {
	case ans := <-ch:
		return ans, nil
	case <-timer.C:
		return prp.PromptAnswer{}, errors.New("prompt timed out waiting for desktop answer")
	case <-ctx.Done():
		return prp.PromptAnswer{}, ctx.Err()
	}
}

// PRPAnswerPrompt answers a pending prpd prompt. resultJSON accepts either a
// PromptAnswer object ({"values":{...}}) or a bare field map. Wails-bound.
func (a *App) PRPAnswerPrompt(id, resultJSON string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("prompt id is required")
	}
	a.promptMu.Lock()
	ch := a.prompts[id]
	a.promptMu.Unlock()
	if ch == nil {
		return fmt.Errorf("unknown or already answered prompt %q", id)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(resultJSON), &raw); err != nil {
		return fmt.Errorf("invalid prompt result: %w", err)
	}
	var ans prp.PromptAnswer
	_, hasValues := raw["values"]
	_, hasCancelled := raw["cancelled"]
	_, hasError := raw["error"]
	if hasValues || hasCancelled || hasError {
		if err := json.Unmarshal([]byte(resultJSON), &ans); err != nil {
			return fmt.Errorf("invalid prompt result: %w", err)
		}
	} else {
		var vals map[string]any
		if err := json.Unmarshal([]byte(resultJSON), &vals); err != nil {
			return fmt.Errorf("invalid prompt result: %w", err)
		}
		ans.Values = vals
	}
	select {
	case ch <- ans:
		return nil
	default:
		return errors.New("prompt already answered")
	}
}

func (a *App) onPRPResource(ev prp.ResourceEvent) {
	if b, err := json.Marshal(ev); err == nil {
		a.emit("prp:resource", string(b))
	}
	if ev.Status == "error" || ev.Error != "" {
		msg := ev.Error
		if msg == "" {
			msg = ev.Message
		}
		if msg != "" {
			a.appendPRPLog(fmt.Sprintf("prp: %s resource error: %s\n", ev.Kind, msg))
		}
	}
}

func (a *App) onPRPClosed(client *prp.Client, err error) {
	a.prpMu.Lock()
	if a.prpClient != client {
		a.prpMu.Unlock()
		return
	}
	a.prpMu.Unlock()
	// Release any waiting prompt handlers from the dead session.
	a.promptMu.Lock()
	for id, ch := range a.prompts {
		select {
		case ch <- prp.PromptAnswer{Cancelled: true}:
		default:
		}
		delete(a.prompts, id)
	}
	a.promptMu.Unlock()
	msg := "disconnected"
	if err != nil {
		msg = err.Error()
	}
	a.appendPRPLog("prp: " + msg + "\n")
	a.emit("prp:closed", msg)
}

// --- typed helpers ----------------------------------------------------------

// PRPState fetches a fresh full state snapshot.
func (a *App) PRPState() (*prp.State, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, err := client.State(ctx)
	if err != nil {
		return nil, err
	}
	a.emitPRPState(*st)
	return st, nil
}

// PRPListTargets returns installable target disks/partitions.
func (a *App) PRPListTargets() ([]prp.Target, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := client.Call(ctx, "targets.list", nil)
	if err != nil {
		return nil, err
	}
	var targets []prp.Target
	if err := json.Unmarshal(raw, &targets); err != nil {
		return nil, fmt.Errorf("decode targets: %w", err)
	}
	if targets == nil {
		targets = []prp.Target{}
	}
	return targets, nil
}

// PRPListFlavors returns installed flavors plus the current/default markers.
func (a *App) PRPListFlavors() (*prp.FlavorState, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := client.Call(ctx, "flavors.list", nil)
	if err != nil {
		return nil, err
	}
	var fs prp.FlavorState
	if err := json.Unmarshal(raw, &fs); err != nil {
		return nil, fmt.Errorf("decode flavors: %w", err)
	}
	if fs.Flavors == nil {
		fs.Flavors = []prp.FlavorInfo{}
	}
	return &fs, nil
}

// PRPStartInstall starts a prpd install task and returns its taskId. cfgJSON
// is a prp.InstallConfig JSON object (flavor, disk, ntp, dryRun, flavors,
// proxy, options...). When desktop internet forwarding is active, its device
// loopback proxy endpoint is attached as "proxy" unless the caller supplied
// one.
func (a *App) PRPStartInstall(cfgJSON string) (string, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(cfgJSON)
	if trimmed == "" {
		trimmed = "{}"
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil || cfg == nil {
		return "", errors.New("install config is not valid JSON")
	}
	snap := client.Snapshot()
	if snap.Device.PortKey != "" {
		var approved string
		if json.Unmarshal(cfg["localPort"], &approved) != nil || approved != snap.Device.Codename {
			return "", errors.New("confirm signed development packages for this recovery")
		}
		work := os.Getenv("PEACOCK_PORT_WORKDIR")
		if work == "" {
			work = defaultWorkDir()
		}
		if err := client.EnablePort(work, snap.Device); err != nil {
			return "", err
		}
	} else if _, ok := cfg["localPort"]; ok {
		return "", errors.New("reconnect to the development recovery")
	}
	delete(cfg, "localPort")
	if proxy := client.ProxyURL(); proxy != "" && !hasInstallProxy(cfg) {
		if raw, err := json.Marshal(proxy); err == nil {
			cfg["proxy"] = raw
		}
	}
	merged, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("encode install.start: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := client.Call(ctx, "install.start", json.RawMessage(merged))
	if err != nil {
		return "", err
	}
	var res struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("decode install.start: %w", err)
	}
	return res.TaskID, nil
}

func hasInstallProxy(cfg map[string]json.RawMessage) bool {
	if raw, ok := cfg["proxy"]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
			return true
		}
	}
	if raw, ok := cfg["options"]; ok {
		var opts map[string]json.RawMessage
		if json.Unmarshal(raw, &opts) == nil {
			if pr, ok := opts["proxy"]; ok {
				var s string
				if json.Unmarshal(pr, &s) == nil && strings.TrimSpace(s) != "" {
					return true
				}
			}
		}
	}
	return false
}

// PRPProxyStatus reports whether the desktop is forwarding its internet
// connection to the connected phone.
func (a *App) PRPProxyStatus() prp.ForwardingStatus {
	a.prpMu.Lock()
	client := a.prpClient
	a.prpMu.Unlock()
	if client == nil {
		return prp.ForwardingStatus{}
	}
	return client.ForwardingStatus()
}

// PRPInstallConfirm acknowledges a waiting install task.
func (a *App) PRPInstallConfirm(taskID string) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = client.Call(ctx, "install.confirm", map[string]any{"taskId": taskID})
	return err
}

// PRPCancelInstall asks prpd to cancel the active install/flavor task.
func (a *App) PRPCancelInstall(taskID string) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	params := map[string]any{}
	if taskID != "" {
		params["taskId"] = taskID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = client.Call(ctx, "install.cancel", params)
	return err
}

// PRPTaskLogs returns buffered task log lines for reconnect/backfill.
func (a *App) PRPTaskLogs(taskID string, sinceSeq int64) (*prp.TaskLogs, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return client.TaskLogs(ctx, taskID, sinceSeq)
}

// PRPSetDefaultFlavor marks an installed flavor as default.
func (a *App) PRPSetDefaultFlavor(name string) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = client.Call(ctx, "flavors.setDefault", map[string]any{"name": name})
	return err
}

// PRPAddFlavor adds a flavor from the catalog; returns the taskId.
func (a *App) PRPAddFlavor(name string) (string, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := client.Call(ctx, "flavors.add", map[string]any{"name": name})
	if err != nil {
		return "", err
	}
	var res prp.TaskIDResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("decode flavors.add: %w", err)
	}
	return res.TaskID, nil
}

// PRPRemoveFlavor removes a flavor, optionally promoting newDefault.
func (a *App) PRPRemoveFlavor(name, newDefault string) (string, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return "", err
	}
	params := map[string]any{"name": name}
	if strings.TrimSpace(newDefault) != "" {
		params["newDefault"] = newDefault
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := client.Call(ctx, "flavors.remove", params)
	if err != nil {
		return "", err
	}
	var res prp.TaskIDResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("decode flavors.remove: %w", err)
	}
	return res.TaskID, nil
}

// PRPNetworkScan scans Wi-Fi networks on the device.
func (a *App) PRPNetworkScan(country string) (*prp.NetworkScanResult, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return nil, err
	}
	params := map[string]any{}
	if strings.TrimSpace(country) != "" {
		params["country"] = strings.TrimSpace(country)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	raw, err := client.Call(ctx, "network.scan", params)
	if err != nil {
		return nil, err
	}
	var res prp.NetworkScanResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("decode network.scan: %w", err)
	}
	if res.Networks == nil {
		res.Networks = []prp.NetworkInfo{}
	}
	return &res, nil
}

// PRPNetworkConnect joins a Wi-Fi network on the device.
func (a *App) PRPNetworkConnect(ssid, psk, country string) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	params := map[string]any{"ssid": ssid, "psk": psk}
	if strings.TrimSpace(country) != "" {
		params["country"] = strings.TrimSpace(country)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err = client.Call(ctx, "network.connect", params)
	return err
}

// PRPClockSync runs clock sync. mode: ""/"auto" (daemon default), "ntp"
// (force internet NTP), or "desktop" (no NTP; fall back to host time).
func (a *App) PRPClockSync(mode string) (string, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return "", err
	}
	params := map[string]any{}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "ntp", "internet":
		params["ntp"] = true
	case "desktop", "computer", "host":
		params["ntp"] = false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	raw, err := client.Call(ctx, "clock.sync", params)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// PRPReboot reboots the device into target (system|recovery|bootloader) or
// powers it off when target is "poweroff".
func (a *App) PRPReboot(target string) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	target = strings.ToLower(strings.TrimSpace(target))
	method := "system.reboot"
	params := map[string]any{}
	if target == "poweroff" {
		method = "system.poweroff"
	} else {
		if target == "" {
			target = "system"
		}
		params["target"] = target
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = client.Call(ctx, method, params)
	return err
}

// --- terminal ---------------------------------------------------------------

// PRPTerminalOpen spawns a PTY shell on the device and returns its handle.
func (a *App) PRPTerminalOpen(cols, rows int) (*TerminalOpenResult, error) {
	client, err := a.getPRPClient()
	if err != nil {
		return nil, err
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := client.Call(ctx, "terminal.open", map[string]any{"cols": cols, "rows": rows})
	if err != nil {
		return nil, err
	}
	var res TerminalOpenResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("decode terminal.open: %w", err)
	}
	return &res, nil
}

// PRPTerminalWrite sends base64-encoded keystrokes to a terminal.
func (a *App) PRPTerminalWrite(id, dataBase64 string) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = client.Call(ctx, "terminal.write", map[string]any{"terminalId": id, "dataBase64": dataBase64})
	return err
}

// PRPTerminalResize updates a terminal's PTY dimensions.
func (a *App) PRPTerminalResize(id string, cols, rows int) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = client.Call(ctx, "terminal.resize", map[string]any{"terminalId": id, "cols": cols, "rows": rows})
	return err
}

// PRPTerminalClose closes a device PTY.
func (a *App) PRPTerminalClose(id string) error {
	client, err := a.getPRPClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = client.Call(ctx, "terminal.close", map[string]any{"terminalId": id})
	return err
}
