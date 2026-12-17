package acp

import (
	"context"
	"encoding/json"
	"time"
)

// ProtocolVersion is the Agent Client Protocol (ACP) schema version supported.
const ProtocolVersion = 1

// ProviderKind differentiates external ACP stdio agents from native LiteLLM/OpenAI gateways.
type ProviderKind string

const (
	ProviderACPStdio ProviderKind = "acp_stdio"
	ProviderLiteLLM  ProviderKind = "litellm"
)

// ProviderProfile describes a selectable AI assistant backend.
type ProviderProfile struct {
	ID          string
	Name        string
	Description string
	Kind        ProviderKind
	Command     string
	Args        []string
	Env         map[string]string
	Available   bool
	StatusNote  string
	// LiteLLM / OpenAI-compatible gateway settings
	BaseURL  string
	APIKey   string
	Model    string
	TopUpURL string
}

// --- JSON-RPC 2.0 Wire Envelope ---

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return e.Message }

// --- Official ACP v1 Protocol Structs ---

type ClientCapabilities struct {
	FS       *FSCapabilities `json:"fs,omitempty"`
	Terminal bool            `json:"terminal,omitempty"`
}

type FSCapabilities struct {
	ReadTextFile  bool `json:"readTextFile,omitempty"`
	WriteTextFile bool `json:"writeTextFile,omitempty"`
}

type ImplementationInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type InitializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         ImplementationInfo `json:"clientInfo"`
}

type InitializeResult struct {
	ProtocolVersion   int                 `json:"protocolVersion"`
	AgentInfo         *ImplementationInfo `json:"agentInfo,omitempty"`
	AgentCapabilities json.RawMessage     `json:"agentCapabilities,omitempty"`
	AuthMethods       []AuthMethod        `json:"authMethods,omitempty"`
}

type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type SessionNewParams struct {
	Cwd        string            `json:"cwd"`
	MCPServers []json.RawMessage `json:"mcpServers"`
}

type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type SessionModeState struct {
	CurrentModeID  string        `json:"currentModeId"`
	AvailableModes []SessionMode `json:"availableModes,omitempty"`
}

type SessionNewResult struct {
	SessionID string            `json:"sessionId"`
	Modes     *SessionModeState `json:"modes,omitempty"`
}

type ContentBlock struct {
	Type     string `json:"type"` // "text", "resource_link", etc.
	Text     string `json:"text,omitempty"`
	URI      string `json:"uri,omitempty"`
	Name     string `json:"name,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type SessionPromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

type SessionPromptResult struct {
	StopReason string `json:"stopReason"` // "end_turn", "max_tokens", "cancelled", ...
}

type SessionCancelParams struct {
	SessionID string `json:"sessionId"`
}

type SessionSetModeParams struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

// --- Agent -> Client: session/update ---

type SessionUpdateParams struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type sessionUpdateEnvelope struct {
	SessionUpdate string            `json:"sessionUpdate"`
	Content       *ContentBlock     `json:"content,omitempty"`
	ToolCallID    string            `json:"toolCallId,omitempty"`
	Title         string            `json:"title,omitempty"`
	Kind          string            `json:"kind,omitempty"`   // "read", "edit", "delete", "execute", "search", "think", ...
	Status        string            `json:"status,omitempty"` // "pending", "in_progress", "completed", "failed"
	RawInput      json.RawMessage   `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage   `json:"rawOutput,omitempty"`
	Entries       []PlanEntry       `json:"entries,omitempty"`
	CurrentModeID string            `json:"currentModeId,omitempty"`
	Locations     []ToolCallLoc     `json:"locations,omitempty"`
	ToolContent   []ToolCallContent `json:"-"`
}

type ToolCallLoc struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

type ToolCallContent struct {
	Type    string        `json:"type"`
	Content *ContentBlock `json:"content,omitempty"`
	Path    string        `json:"path,omitempty"`
	OldText string        `json:"oldText,omitempty"`
	NewText string        `json:"newText,omitempty"`
}

type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"` // "pending", "in_progress", "completed"
}

// --- Agent -> Client: session/request_permission ---

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // "allow_once", "allow_always", "reject_once", "reject_always"
}

type RequestPermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallSummary    `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

type ToolCallSummary struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
}

type RequestPermissionResult struct {
	Outcome PermissionOutcome `json:"outcome"`
}

type PermissionOutcome struct {
	Outcome  string `json:"outcome"` // "selected" or "cancelled"
	OptionID string `json:"optionId,omitempty"`
}

// --- Agent -> Client: fs/* ---

type FSReadTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Line      *int   `json:"line,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

type FSReadTextFileResult struct {
	Content string `json:"content"`
}

type FSWriteTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}

// --- Agent -> Client: terminal/* ---

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type TerminalCreateParams struct {
	SessionID       string   `json:"sessionId"`
	Command         string   `json:"command"`
	Args            []string `json:"args,omitempty"`
	Cwd             string   `json:"cwd,omitempty"`
	Env             []EnvVar `json:"env,omitempty"`
	OutputByteLimit *int     `json:"outputByteLimit,omitempty"`
}

type TerminalCreateResult struct {
	TerminalID string `json:"terminalId"`
}

type TerminalIDParams struct {
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
}

type TerminalExitStatus struct {
	ExitCode *int    `json:"exitCode,omitempty"`
	Signal   *string `json:"signal,omitempty"`
}

type TerminalOutputResult struct {
	Output     string              `json:"output"`
	Truncated  bool                `json:"truncated"`
	ExitStatus *TerminalExitStatus `json:"exitStatus,omitempty"`
}

// --- Unified High-Level UI Events & Backend Interface ---

type UpdateKind string

const (
	UpdateTextChunk    UpdateKind = "text_chunk"
	UpdateThoughtChunk UpdateKind = "thought_chunk"
	UpdateToolCall     UpdateKind = "tool_call"
	UpdatePlan         UpdateKind = "plan"
	UpdateMode         UpdateKind = "mode"
	UpdateStatus       UpdateKind = "status"
)

// ToolCallState tracks a single tool execution card in the Agent panel.
type ToolCallState struct {
	ID       string
	Title    string
	Kind     string
	Status   string // "pending", "in_progress", "completed", "failed"
	Input    string
	Output   string
	Path     string
	Expanded bool
}

// UpdateEvent is emitted by both ACP stdio and LiteLLM backends to update the UI.
type UpdateEvent struct {
	Kind     UpdateKind
	Text     string
	ToolCall *ToolCallState
	Plan     []PlanEntry
	ModeID   string
}

// PermissionRequest is delivered to the UI when an agent asks approval for a tool.
type PermissionRequest struct {
	ID        string
	Title     string
	Kind      string
	Detail    string
	Options   []PermissionOption
	CreatedAt time.Time
	Respond   func(optionID string, cancelled bool)
}

// HostCallbacks bridges agent requests to lioside's workspace, editor buffers, and UI.
type HostCallbacks struct {
	WorkspaceDir      func() string
	OnUpdate          func(ev UpdateEvent)
	OnStderr          func(line string)
	RequestPermission func(ctx context.Context, req PermissionRequest) (optionID string, cancelled bool)
	ReadFile          func(path string, line, limit int) (string, error)
	WriteFile         func(path, content string) error
	ListFiles         func() ([]string, error)
	TerminalCreate    func(params TerminalCreateParams) (string, error)
	TerminalOutput    func(terminalID string) (TerminalOutputResult, error)
	TerminalWait      func(ctx context.Context, terminalID string) (TerminalExitStatus, error)
	TerminalKill      func(terminalID string) error
	TerminalRelease   func(terminalID string) error
}

// Session represents a live AI assistant session (either ACP stdio or LiteLLM Gateway).
type Session interface {
	ProviderID() string
	AgentName() string
	SessionID() string
	Modes() []SessionMode
	CurrentMode() string
	SetMode(ctx context.Context, modeID string) error
	Prompt(ctx context.Context, blocks []ContentBlock) (string, error)
	Cancel() error
	Close() error
}

// BillingInfo is a forward-compatible hook for LiteLLM / OpenRouter-style credit balances & top-up.
type BillingInfo struct {
	BalanceUSD float64
	SpendUSD   float64
	TopUpURL   string
	Available  bool
}
