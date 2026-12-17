package ext

import (
	"context"
	"fmt"
	"slices"
	"sync"
)

// ExtensionRecord holds a loaded extension and its activation status.
type ExtensionRecord struct {
	Manifest Manifest
	Active   bool
	Err      string
	ext      Extension
}

type ownedCommand struct {
	extID string
	cmd   Command
}

type ownedPanel struct {
	extID string
	panel Panel
}

type ownedTask struct {
	extID string
	task  Task
}

type ownedDiagProvider struct {
	extID    string
	provider DiagnosticProvider
}

// Registry manages extensions, commands, panels, tasks, diagnostic providers, and events.
type Registry struct {
	mu        sync.RWMutex
	bus       *EventBus
	host      HostServices
	exts      []*ExtensionRecord
	commands  []ownedCommand
	panels    []ownedPanel
	tasks     []ownedTask
	providers []ownedDiagProvider
	onChange  []func()
}

// NewRegistry creates a new extension registry bound to host services.
func NewRegistry(host HostServices) *Registry {
	return &Registry{
		bus:  NewEventBus(),
		host: host,
	}
}

// SetHost updates the HostServices implementation (useful during bootstrap).
func (r *Registry) SetHost(host HostServices) {
	r.mu.Lock()
	r.host = host
	r.mu.Unlock()
}

// Events returns the shared EventBus.
func (r *Registry) Events() *EventBus {
	return r.bus
}

// OnChange registers a listener invoked whenever extensions or contributions change.
func (r *Registry) OnChange(fn func()) {
	r.mu.Lock()
	r.onChange = append(r.onChange, fn)
	r.mu.Unlock()
}

func (r *Registry) notifyChange() {
	r.mu.RLock()
	listeners := slices.Clone(r.onChange)
	r.mu.RUnlock()
	for _, fn := range listeners {
		fn()
	}
}

// Register activates and installs an Extension.
func (r *Registry) Register(e Extension) error {
	m := e.Manifest()
	if m.ID == "" {
		return fmt.Errorf("extension manifest missing ID")
	}

	r.mu.Lock()
	for _, existing := range r.exts {
		if existing.Manifest.ID == m.ID {
			r.mu.Unlock()
			return fmt.Errorf("extension %q already registered", m.ID)
		}
	}
	host := r.host
	r.mu.Unlock()

	rec := &ExtensionRecord{
		Manifest: m,
		ext:      e,
	}
	api := &API{
		extensionID: m.ID,
		registry:    r,
		host:        host,
	}
	if err := e.Activate(api); err != nil {
		rec.Err = err.Error()
		r.mu.Lock()
		r.exts = append(r.exts, rec)
		r.mu.Unlock()
		r.notifyChange()
		return err
	}
	rec.Active = true

	r.mu.Lock()
	r.exts = append(r.exts, rec)
	r.mu.Unlock()
	r.notifyChange()
	return nil
}

// Shutdown deactivates all active extensions cleanly.
func (r *Registry) Shutdown() {
	r.mu.Lock()
	list := slices.Clone(r.exts)
	r.mu.Unlock()
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Active && list[i].ext != nil {
			_ = list[i].ext.Deactivate()
			list[i].Active = false
		}
	}
}

func (r *Registry) registerCommand(extID string, cmd Command) {
	r.mu.Lock()
	r.commands = append(r.commands, ownedCommand{extID: extID, cmd: cmd})
	r.mu.Unlock()
	r.notifyChange()
}

func (r *Registry) registerPanel(extID string, panel Panel) {
	r.mu.Lock()
	r.panels = append(r.panels, ownedPanel{extID: extID, panel: panel})
	r.mu.Unlock()
	r.notifyChange()
}

func (r *Registry) registerTask(extID string, task Task) {
	r.mu.Lock()
	r.tasks = append(r.tasks, ownedTask{extID: extID, task: task})
	r.mu.Unlock()
	r.notifyChange()
}

func (r *Registry) registerDiagnosticProvider(extID string, p DiagnosticProvider) {
	r.mu.Lock()
	r.providers = append(r.providers, ownedDiagProvider{extID: extID, provider: p})
	r.mu.Unlock()
	r.notifyChange()
}

// Extensions returns a snapshot of all registered extensions.
func (r *Registry) Extensions() []ExtensionRecord {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ExtensionRecord, len(r.exts))
	for i, e := range r.exts {
		out[i] = *e
	}
	return out
}

// Commands returns all registered extension commands.
func (r *Registry) Commands() []Command {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Command, len(r.commands))
	for i, c := range r.commands {
		out[i] = c.cmd
	}
	return out
}

// RunCommand executes a registered extension command by ID.
func (r *Registry) RunCommand(ctx context.Context, id string) (bool, error) {
	r.mu.RLock()
	var target *Command
	for i := range r.commands {
		if r.commands[i].cmd.ID == id {
			c := r.commands[i].cmd
			target = &c
			break
		}
	}
	r.mu.RUnlock()
	if target == nil {
		return false, nil
	}
	if target.Run == nil {
		return true, nil
	}
	return true, target.Run(ctx)
}

// Panels returns all registered extension panels.
func (r *Registry) Panels() []Panel {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Panel, len(r.panels))
	for i, p := range r.panels {
		out[i] = p.panel
	}
	return out
}

// Tasks returns all tasks matching hook (or all tasks if hook == "").
func (r *Registry) Tasks(hook TaskHook) []Task {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Task
	for _, t := range r.tasks {
		if hook == "" || t.task.Hook == hook {
			out = append(out, t.task)
		}
	}
	return out
}

// RunHook executes all tasks registered for a lifecycle hook.
func (r *Registry) RunHook(ctx context.Context, hook TaskHook) error {
	for _, t := range r.Tasks(hook) {
		if t.Run != nil {
			if err := t.Run(ctx); err != nil {
				return fmt.Errorf("task %s (%s): %w", t.Name, hook, err)
			}
		}
	}
	return nil
}

// CollectDiagnostics runs all registered DiagnosticProviders for the given file.
func (r *Registry) CollectDiagnostics(filePath, content string) []Diagnostic {
	r.mu.RLock()
	provs := slices.Clone(r.providers)
	r.mu.RUnlock()
	var out []Diagnostic
	for _, p := range provs {
		if p.provider.Provide != nil {
			out = append(out, p.provider.Provide(filePath, content)...)
		}
	}
	return out
}
