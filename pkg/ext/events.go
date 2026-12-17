package ext

import (
	"sync"
	"time"
)

// EventKind identifies lifecycle and workspace events emitted by LeOS IDE.
type EventKind string

const (
	EventProjectOpened      EventKind = "project.opened"
	EventProjectCreated     EventKind = "project.created"
	EventFileOpened         EventKind = "file.opened"
	EventFileSaved          EventKind = "file.saved"
	EventBuildStarted       EventKind = "build.started"
	EventBuildFinished      EventKind = "build.finished"
	EventUploadStarted      EventKind = "upload.started"
	EventUploadFinished     EventKind = "upload.finished"
	EventTestStarted        EventKind = "test.started"
	EventTestFinished       EventKind = "test.finished"
	EventPortChanged        EventKind = "serial.port_changed"
	EventBaudChanged        EventKind = "serial.baud_changed"
	EventSerialLine         EventKind = "serial.line"
	EventDiagnosticsUpdated EventKind = "diagnostics.updated"
)

// Event is delivered to EventBus subscribers.
type Event struct {
	Kind      EventKind
	Timestamp time.Time
	Data      map[string]any
}

// String returns a string field from Data or "".
func (e Event) String(key string) string {
	if e.Data == nil {
		return ""
	}
	v, _ := e.Data[key].(string)
	return v
}

// Bool returns a bool field from Data or false.
func (e Event) Bool(key string) bool {
	if e.Data == nil {
		return false
	}
	v, _ := e.Data[key].(bool)
	return v
}

// Int returns an int field from Data or 0.
func (e Event) Int(key string) int {
	if e.Data == nil {
		return 0
	}
	v, _ := e.Data[key].(int)
	return v
}

// EventHandler handles an emitted IDE event.
type EventHandler func(Event)

type subscription struct {
	id      uint64
	kind    EventKind
	handler EventHandler
}

// EventBus is a thread-safe pub/sub bus shared between the IDE core and extensions.
type EventBus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[EventKind][]subscription
}

// NewEventBus creates a new EventBus.
func NewEventBus() *EventBus {
	return &EventBus{
		subs: make(map[EventKind][]subscription),
	}
}

// Subscribe registers a handler for a specific EventKind and returns an unsubscribe func.
// Pass EventKind("*") to listen to all events.
func (b *EventBus) Subscribe(kind EventKind, fn EventHandler) func() {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subs[kind] = append(b.subs[kind], subscription{
		id:      id,
		kind:    kind,
		handler: fn,
	})
	b.mu.Unlock()

	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		list := b.subs[kind]
		for i, sub := range list {
			if sub.id == id {
				b.subs[kind] = append(list[:i], list[i+1:]...)
				break
			}
		}
	}
}

// Emit publishes an event to all matching subscribers synchronously on a snapshot of handlers.
func (b *EventBus) Emit(kind EventKind, data map[string]any) {
	ev := Event{
		Kind:      kind,
		Timestamp: time.Now(),
		Data:      data,
	}
	b.mu.RLock()
	var handlers []EventHandler
	for _, s := range b.subs[kind] {
		handlers = append(handlers, s.handler)
	}
	if kind != "*" {
		for _, s := range b.subs["*"] {
			handlers = append(handlers, s.handler)
		}
	}
	b.mu.RUnlock()

	for _, h := range handlers {
		h(ev)
	}
}
