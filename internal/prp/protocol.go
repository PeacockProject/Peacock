package prp

// protocol.go — JSON DTOs for prpd's protocol v1 (mirrors PRP/prpd/*.c).

import "encoding/json"

// DeviceInfo is snapshot_device_json: PRP's own identity.
type DeviceInfo struct {
	PortKey    string `json:"portKey,omitempty"`
	Codename   string `json:"codename"`
	Port       string `json:"port"`
	Name       string `json:"name"`
	PRPVersion string `json:"prpVersion"`
	Channel    string `json:"channel"`
}

// Capabilities is the hello capability mask.
type Capabilities struct {
	Install  bool `json:"install"`
	Flavors  bool `json:"flavors"`
	Terminal bool `json:"terminal"`
	Prompts  bool `json:"prompts"`
	Packages bool `json:"packages"`
	Clock    bool `json:"clock"`
}

// TaskError is the error object on tasks/results.
type TaskError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Task is an active task snapshot.
type Task struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	State      string     `json:"state"`
	Step       int        `json:"step"`
	StepTotal  int        `json:"stepTotal"`
	Title      string     `json:"title"`
	Percent    int        `json:"percent"`
	StartedAt  int64      `json:"startedAt"`
	FinishedAt int64      `json:"finishedAt,omitempty"`
	Summary    string     `json:"summary,omitempty"`
	Error      *TaskError `json:"error,omitempty"`
}

// LastResult is the last finished task summary.
type LastResult struct {
	TaskID  string     `json:"taskId"`
	Kind    string     `json:"kind"`
	State   string     `json:"state"`
	Summary string     `json:"summary,omitempty"`
	Error   *TaskError `json:"error,omitempty"`
}

// HelloResult is the result of the initial "hello" request.
type HelloResult struct {
	Proto        int          `json:"proto"`
	SessionID    string       `json:"sessionId"`
	Device       DeviceInfo   `json:"device"`
	Capabilities Capabilities `json:"capabilities"`
	ActiveTask   *Task        `json:"activeTask"`
	LastResult   *LastResult  `json:"lastResult"`
}

// Target is one installable partition from prp-targets.
type Target struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// FlavorInfo is one entry in flavors.list.
type FlavorInfo struct {
	Name       string `json:"name"`
	Default    bool   `json:"default"`
	Status     string `json:"status"`
	Configured bool   `json:"configured"`
	OOBE       string `json:"oobe"`
}

// FlavorState is the flavors.list result.
type FlavorState struct {
	Flavors []FlavorInfo `json:"flavors"`
	Current string       `json:"current"`
	Default string       `json:"default"`
}

// NetworkStatus is network.status.
type NetworkStatus struct {
	Connected bool   `json:"connected"`
	SSID      string `json:"ssid"`
	IP        string `json:"ip"`
}

// NetworkInfo is one scan result.
type NetworkInfo struct {
	SSID     string `json:"ssid"`
	Signal   int    `json:"signal"`
	Security string `json:"security"`
}

// NetworkScanResult is network.scan.
type NetworkScanResult struct {
	Networks []NetworkInfo `json:"networks"`
	Count    int           `json:"count"`
}

// ClockStatus is clock.status.
type ClockStatus struct {
	Epoch      int64 `json:"epoch"`
	Valid      bool  `json:"valid"`
	NTPEnabled bool  `json:"ntpEnabled"`
}

// State is the state.get result.
type State struct {
	Device     DeviceInfo    `json:"device"`
	Targets    []Target      `json:"targets"`
	Flavors    FlavorState   `json:"flavors"`
	Network    NetworkStatus `json:"network"`
	Clock      ClockStatus   `json:"clock"`
	ActiveTask *Task         `json:"activeTask"`
	LastResult *LastResult   `json:"lastResult"`
}

// Snapshot is returned by Connect: hello + full state.
type Snapshot struct {
	Proto        int           `json:"proto"`
	SessionID    string        `json:"sessionId"`
	Device       DeviceInfo    `json:"device"`
	Capabilities Capabilities  `json:"capabilities"`
	State        State         `json:"state"`
	ActiveTask   *Task         `json:"activeTask"`
	LastResult   *LastResult   `json:"lastResult"`
	Events       []StoredEvent `json:"events,omitempty"`
}

// TaskLogLine is one task.logs line.
type TaskLogLine struct {
	Seq   int64  `json:"seq"`
	TS    int64  `json:"ts"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// TaskLogs is the task.logs result.
type TaskLogs struct {
	Lines   []TaskLogLine `json:"lines"`
	NextSeq int64         `json:"nextSeq"`
}

// InstallConfig are the params for install.start.
type InstallConfig struct {
	Flavor  string         `json:"flavor,omitempty"`
	Disk    string         `json:"disk,omitempty"`
	NTP     *bool          `json:"ntp,omitempty"`
	DryRun  bool           `json:"dryRun,omitempty"`
	Flavors []string       `json:"flavors,omitempty"`
	Proxy   string         `json:"proxy,omitempty"`
	Options map[string]any `json:"options,omitempty"`
}

// InstallStartResult is install.start's result.
type InstallStartResult struct {
	TaskID string `json:"taskId"`
}

// TaskIDResult is the result of flavors.add/flavors.remove.
type TaskIDResult struct {
	TaskID string `json:"taskId"`
}

// --- daemon -> desktop requests ---------------------------------------------

// PromptFieldOption is one option for select/radio fields.
type PromptFieldOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// PromptField describes one input in a prompt request.
type PromptField struct {
	ID          string              `json:"id"`
	Type        string              `json:"type"`
	Label       string              `json:"label"`
	Required    bool                `json:"required"`
	Help        string              `json:"help,omitempty"`
	Placeholder string              `json:"placeholder,omitempty"`
	Default     any                 `json:"default,omitempty"`
	Options     []PromptFieldOption `json:"options,omitempty"`
}

// PromptRequest is the params of a "prompt" daemon request.
type PromptRequest struct {
	PromptID    string        `json:"promptId"`
	Kind        string        `json:"kind"`
	Title       string        `json:"title"`
	Message     string        `json:"message"`
	Fields      []PromptField `json:"fields"`
	Destructive bool          `json:"destructive,omitempty"`
}

// PromptAnswer is the UI's reply to a prompt.
type PromptAnswer struct {
	// Values maps field id -> value. Booleans are preserved for confirm fields.
	Values    map[string]any `json:"values,omitempty"`
	Cancelled bool           `json:"cancelled,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// ClockRequest is the params of "clock.request".
type ClockRequest struct {
	RequestID    string `json:"requestId"`
	TaskID       string `json:"taskId,omitempty"`
	CurrentEpoch int64  `json:"currentEpoch"`
	Reason       string `json:"reason"`
}

// PackageRequestItem is one requested package.
type PackageRequestItem struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// PackagesRequest is the params of "packages.request".
type PackagesRequest struct {
	RequestID string               `json:"requestId"`
	TaskID    string               `json:"taskId,omitempty"`
	Packages  []PackageRequestItem `json:"packages"`
	Arch      string               `json:"arch"`
	RepoURL   string               `json:"repoUrl"`
	DestDir   string               `json:"destDir"`
}

// PackagesResult is the reply result for "packages.request".
type PackagesResult struct {
	OK     bool   `json:"ok"`
	Source string `json:"source,omitempty"` // "upload" | "mirror"
	Path   string `json:"path,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ResourceEvent is the payload of prp:resource UI events (clock/package forwarding).
type ResourceEvent struct {
	Kind      string `json:"kind"` // "clock" | "packages"
	RequestID string `json:"requestId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	Status    string `json:"status"` // requested|resolving|downloading|uploading|done|error
	Message   string `json:"message,omitempty"`
	Name      string `json:"name,omitempty"`
	Index     int    `json:"index,omitempty"`
	Total     int    `json:"total,omitempty"`
	Bytes     int64  `json:"bytes,omitempty"`
	Percent   int    `json:"percent,omitempty"`
	Error     string `json:"error,omitempty"`
}

// TaskEvent is the common envelope of task.* events.
type TaskEvent struct {
	TaskID string `json:"taskId"`
	Seq    int64  `json:"seq"`
	TS     int64  `json:"ts"`
}

// TerminalDataEvent is terminal.data.
type TerminalDataEvent struct {
	TerminalID string `json:"terminalId"`
	DataBase64 string `json:"dataBase64"`
}

// TerminalExitEvent is terminal.exit.
type TerminalExitEvent struct {
	TerminalID string `json:"terminalId"`
	Code       int    `json:"code"`
}

// UnmarshalEventData decodes an event's data payload.
func UnmarshalEventData[T any](data json.RawMessage) (T, error) {
	var v T
	err := json.Unmarshal(data, &v)
	return v, err
}
