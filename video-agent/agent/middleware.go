package agent

import (
	"log"
	"time"
)

// TimeoutMiddleware is the timeout policy wrapper for the remote Tool Host.
// It is deliberately separate from Engine state transitions.
type TimeoutMiddleware struct{ Run, Tool, Confirmation time.Duration }

func (m TimeoutMiddleware) ScheduleRun(fn func())  { go func() { time.Sleep(m.Run); fn() }() }
func (m TimeoutMiddleware) ScheduleTool(fn func()) { go func() { time.Sleep(m.Tool); fn() }() }
func (m TimeoutMiddleware) ScheduleConfirmation(fn func()) {
	go func() { time.Sleep(m.Confirmation); fn() }()
}

// InterruptMiddleware performs the cancellation transition as one operation.
type InterruptMiddleware struct{}

func (InterruptMiddleware) Apply(e *Engine, r *run, reason string) {
	r.cancel()
	e.emitLocked(r, "run_cancelled", "", "", nil, "", reason)
	e.finishLocked(r, "cancelled")
	e.auditLocked(r, "cancelled", "", reason)
}

// ObservabilityMiddleware records the transport-neutral lifecycle event. HTTP
// and SSE adapters add their own send/receive logs around this source event.
type ObservabilityMiddleware struct{}

func (ObservabilityMiddleware) Record(r *run, event Event) {
	log.Printf("[agent-event] run=%s trace=%s sequence=%d type=%s call=%s tool=%s", r.ID, r.TraceID, event.Sequence, event.Type, event.CallID, event.ToolName)
}
