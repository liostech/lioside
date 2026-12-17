package ext

import "context"

// Manifest describes an extension registered with LeOS IDE.
type Manifest struct {
	ID          string
	Name        string
	Version     string
	Description string
	Author      string
}

// Extension is the entry point for any LeOS IDE plugin or built-in extension.
type Extension interface {
	Manifest() Manifest
	Activate(api *API) error
	Deactivate() error
}

// DiagnosticSeverity mirrors LSP diagnostic severity levels.
type DiagnosticSeverity int

const (
	SeverityError   DiagnosticSeverity = 1
	SeverityWarning DiagnosticSeverity = 2
	SeverityInfo    DiagnosticSeverity = 3
	SeverityHint    DiagnosticSeverity = 4
)

// Diagnostic represents a file diagnostic reported by an extension, LSP, or compiler.
type Diagnostic struct {
	File     string
	Line     int // 0-based line
	Col      int // 0-based byte column
	EndLine  int // 0-based end line
	EndCol   int // 0-based end byte column
	Severity DiagnosticSeverity
	Source   string
	Message  string
}

// Command is an action exposed in the Command Palette and extension UI.
type Command struct {
	ID       string
	Title    string
	Detail   string
	Keywords string
	Category string
	Run      func(ctx context.Context) error
}

// PanelAction is a clickable action rendered inside an extension panel.
type PanelAction struct {
	Label string
	Run   func(ctx context.Context) error
}

// Panel describes an extensible sidebar/inspector card contributed by an extension.
// Extensions may supply structured data (Summary, Lines, Actions) and/or a custom
// Render callback that paints native MyGo UI elements directly.
type Panel struct {
	ID      string
	Title   string
	Badge   func() string
	Summary func() string
	Lines   func() []string
	Actions []PanelAction
	Render  func() // Optional native MyGo UI renderer
}

// TaskHook specifies when a custom extension task runs.
type TaskHook string

const (
	HookCustom     TaskHook = "custom"
	HookPreBuild   TaskHook = "pre-build"
	HookPostBuild  TaskHook = "post-build"
	HookPreUpload  TaskHook = "pre-upload"
	HookPostUpload TaskHook = "post-upload"
)

// Task is an executable workflow hook contributed by an extension.
type Task struct {
	ID          string
	Name        string
	Description string
	Hook        TaskHook
	Run         func(ctx context.Context) error
}

// DiagnosticProvider analyzes file contents and returns diagnostics.
type DiagnosticProvider struct {
	ID      string
	Name    string
	Provide func(filePath, content string) []Diagnostic
}

// HostServices exposes core IDE capabilities to extensions without coupling to UI internals.
type HostServices interface {
	ProjectDir() string
	ActiveEnv() string
	ActivePort() string
	ActiveBaud() int
	RunPIO(ctx context.Context, args ...string) (string, error)
	LogOutput(line string)
	Notify(title, detail string, isError bool)
	PublishDiagnostics(source, filePath string, diags []Diagnostic)
}

// API is the scoped extension API passed into Extension.Activate.
type API struct {
	extensionID string
	registry    *Registry
	host        HostServices
}

// ExtensionID returns the owning extension's manifest ID.
func (a *API) ExtensionID() string { return a.extensionID }

// Events returns the IDE EventBus.
func (a *API) Events() *EventBus { return a.registry.Events() }

// Host returns the IDE HostServices interface.
func (a *API) Host() HostServices { return a.host }

// RegisterCommand registers a command into the IDE Command Palette and Extensions view.
func (a *API) RegisterCommand(cmd Command) {
	a.registry.registerCommand(a.extensionID, cmd)
}

// RegisterPanel registers an extension panel.
func (a *API) RegisterPanel(panel Panel) {
	a.registry.registerPanel(a.extensionID, panel)
}

// RegisterTask registers a custom workflow/build task.
func (a *API) RegisterTask(task Task) {
	a.registry.registerTask(a.extensionID, task)
}

// RegisterDiagnosticProvider registers a real-time analyzer for open buffers.
func (a *API) RegisterDiagnosticProvider(p DiagnosticProvider) {
	a.registry.registerDiagnosticProvider(a.extensionID, p)
}

// Notify triggers a toast notification in the IDE.
func (a *API) Notify(title, detail string, isError bool) {
	if a.host != nil {
		a.host.Notify(title, detail, isError)
	}
}
