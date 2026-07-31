package agent

import "time"

const ProtocolVersion = "video-agent-demo/1"

type Manifest struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

var FrontendManifest = []Manifest{
	{Name: "video.open", Version: "1.0.0"}, {Name: "video.listMine", Version: "1.0.0"}, {Name: "video.analyzeWeekly", Version: "1.0.0"},
	{Name: "comment.list", Version: "1.0.0"}, {Name: "comment.prefill", Version: "1.0.0"}, {Name: "comment.publish", Version: "1.0.0"}, {Name: "comment.reply", Version: "1.0.0"},
	{Name: "collection.preview", Version: "1.0.0"}, {Name: "collection.create", Version: "1.0.0"},
}

type Event struct {
	EventID              string         `json:"eventId"`
	Sequence             int            `json:"sequence"`
	Type                 string         `json:"type"`
	RunID                string         `json:"runId"`
	TraceID              string         `json:"traceId"`
	CallID               string         `json:"callId,omitempty"`
	ToolName             string         `json:"toolName,omitempty"`
	ToolVersion          string         `json:"toolVersion,omitempty"`
	RequiresConfirmation bool           `json:"requiresConfirmation,omitempty"`
	Arguments            map[string]any `json:"arguments,omitempty"`
	Content              string         `json:"content,omitempty"`
	Reason               string         `json:"reason,omitempty"`
}

type ToolResult struct {
	CallID         string         `json:"callId"`
	IdempotencyKey string         `json:"idempotencyKey"`
	OK             bool           `json:"ok"`
	Output         map[string]any `json:"output,omitempty"`
	Error          string         `json:"error,omitempty"`
}

type AuditEntry struct {
	At       time.Time `json:"at"`
	RunID    string    `json:"runId"`
	TraceID  string    `json:"traceId"`
	Decision string    `json:"decision"`
	ToolName string    `json:"toolName,omitempty"`
	Detail   string    `json:"detail,omitempty"`
}

// SessionInfo is transport-safe session metadata. Conversation text remains
// server-side and is never returned to, or persisted by, the browser.
type SessionInfo struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Turns     int       `json:"turns"`
}
