package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino-examples/quickstart/chatwitheino/demo/video-agent/business"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
)

const (
	maxIterations   = 16
	maxToolCalls    = 20
	maxRunDuration  = 60 * time.Second
	toolCallTimeout = 8 * time.Second
)

type session struct {
	ID          string
	CatalogHash string
	Manifests   []Manifest
	createdAt   time.Time
	history     []*schema.Message
	activeRun   string
}
type pendingCall struct {
	ID, Name  string
	Arguments map[string]any
}
type pendingWrite struct {
	CallID    string
	ToolName  string
	Arguments map[string]any
}
type run struct {
	ID, SessionID, TraceID string
	createdAt              time.Time
	ctx                    context.Context
	cancel                 context.CancelFunc
	messages               []*schema.Message
	events                 []Event
	nextSequence           int
	iterations, toolCalls  int
	status                 string
	pending                *pendingCall
	write                  *pendingWrite
	writes                 []pendingWrite
	executingWrites        []pendingWrite
	awaitingApprovalText   bool
	queued                 []schema.ToolCall
	resultKeys             map[string]bool
	inspectedCommentIDs    map[string]bool
	successfulWrites       map[string]bool
	input                  string
	historyPersisted       bool
}

type Engine struct {
	mu        sync.Mutex
	planner   Planner
	business  *business.Service
	tools     []*schema.ToolInfo
	sessions  map[string]*session
	runs      map[string]*run
	audit     []AuditEntry
	timeout   TimeoutMiddleware
	interrupt InterruptMiddleware
	observe   ObservabilityMiddleware
}

func New(planner Planner, service *business.Service) (*Engine, error) {
	tools, err := ToolInfos()
	if err != nil {
		return nil, err
	}
	return &Engine{planner: planner, business: service, tools: tools, sessions: map[string]*session{}, runs: map[string]*run{}, timeout: TimeoutMiddleware{Run: maxRunDuration, Tool: toolCallTimeout, Confirmation: 60 * time.Second}}, nil
}

func (e *Engine) InitSession(hash string, manifests []Manifest) (string, error) {
	if hash != CatalogHash(manifests) {
		return "", fmt.Errorf("CATALOG_HASH_MISMATCH")
	}
	for _, m := range manifests {
		if !Allows(FrontendManifest, m.Name, m.Version) {
			return "", fmt.Errorf("UNAUTHORIZED_MANIFEST: %s", m.Name)
		}
	}
	id := "session-" + uuid.NewString()
	e.mu.Lock()
	e.sessions[id] = &session{ID: id, CatalogHash: hash, Manifests: append([]Manifest(nil), manifests...), createdAt: time.Now()}
	e.mu.Unlock()
	return id, nil
}

func (e *Engine) Sessions() []SessionInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	items := make([]SessionInfo, 0, len(e.sessions))
	for _, s := range e.sessions {
		items = append(items, SessionInfo{ID: s.ID, CreatedAt: s.createdAt, Turns: len(s.history) / 2})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.Before(items[j].CreatedAt) })
	return items
}

func cloneMessages(messages []*schema.Message) []*schema.Message {
	cloned := make([]*schema.Message, 0, len(messages))
	for _, message := range messages {
		if message == nil {
			continue
		}
		cloned = append(cloned, &schema.Message{Role: message.Role, Content: message.Content})
	}
	return cloned
}

func recordInspectedCommentIDs(r *run, output map[string]any) {
	comments, ok := output["comments"].([]any)
	if !ok {
		return
	}
	for _, value := range comments {
		comment, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if id, ok := comment["id"].(string); ok && id != "" {
			r.inspectedCommentIDs[id] = true
		}
	}
}

var commentWriteSuccessClaim = regexp.MustCompile(`(?i)(评论.{0,16}(已|成功).{0,10}(发布|回复)|(已|成功).{0,10}(发布|回复).{0,16}评论|comment.{0,24}(published|replied))`)

func claimsCommentWriteSuccess(content string) bool {
	// Negated text such as “评论尚未发布” is an accurate statement and must
	// not trigger an unnecessary correction loop.
	if strings.Contains(content, "未发布") || strings.Contains(content, "未回复") || strings.Contains(strings.ToLower(content), "not published") {
		return false
	}
	return commentWriteSuccessClaim.MatchString(content)
}

func isFrontendWrite(name string) bool {
	return name == "frontend_collection_create" || name == "frontend_comment_reply" || name == "frontend_comment_publish"
}

func isCompactConfirmationRequest(content string) bool {
	request := strings.TrimSpace(content)
	return strings.HasPrefix(request, "请求执行：") &&
		!strings.ContainsAny(request, "\r\n") &&
		len(request) <= 180
}

func (e *Engine) persistConversationLocked(r *run, response string) {
	if r.historyPersisted || response == "" {
		return
	}
	s := e.sessions[r.SessionID]
	if s == nil {
		return
	}
	s.history = append(s.history, &schema.Message{Role: schema.User, Content: r.input}, schema.AssistantMessage(response, nil))
	// Keep a bounded context window and only persist completed user/assistant
	// turns. Tool protocol messages are intentionally run-scoped.
	const maxHistoryMessages = 24
	if len(s.history) > maxHistoryMessages {
		s.history = append([]*schema.Message(nil), s.history[len(s.history)-maxHistoryMessages:]...)
	}
	r.historyPersisted = true
}

func (e *Engine) StartRun(sessionID, input, traceID, hash string) (string, error) {
	e.mu.Lock()
	s := e.sessions[sessionID]
	if s == nil {
		e.mu.Unlock()
		return "", fmt.Errorf("SESSION_NOT_FOUND")
	}
	if s.CatalogHash != hash {
		e.mu.Unlock()
		return "", fmt.Errorf("CATALOG_HASH_MISMATCH")
	}
	if s.activeRun != "" {
		e.mu.Unlock()
		return "", fmt.Errorf("RUN_ALREADY_ACTIVE")
	}
	ctx, cancel := context.WithTimeout(context.Background(), maxRunDuration)
	messages := make([]*schema.Message, 0, 2+len(s.history))
	messages = append(messages, &schema.Message{Role: schema.System, Content: "You are a Video Agent. You cannot access business data or a database directly: use only frontend_* tools and wait for every tool result. Video results include a summary field: use it to summarize video content. For the weekly-liked-over-100 collection task, strictly call frontend_video_analyze_weekly, then frontend_collection_preview, then frontend_collection_create after confirmation. Do not call frontend_video_open or frontend_video_list_mine unless the user explicitly asks to view/open/list videos. frontend_comment_prefill only fills a visible draft: its result NEVER publishes a comment. After prefill, say only that the draft is ready. To publish that draft, call frontend_comment_publish and wait for explicit confirmation plus a final FRONTEND_WRITE_RESULT. To reply to a comment, first call frontend_comment_list to inspect its ID, author, and content, then use frontend_comment_reply after explicit confirmation. When a write tool returns FRONTEND_INTERCEPTED, do not issue another tool call: respond with exactly one short line in the format 请求执行：<任务简短描述>. Never claim any write succeeded until its final frontend execution result is successful."})
	messages = append(messages, cloneMessages(s.history)...)
	messages = append(messages, &schema.Message{Role: schema.User, Content: input})
	r := &run{ID: "run-" + uuid.NewString(), SessionID: sessionID, TraceID: traceID, createdAt: time.Now(), ctx: ctx, cancel: cancel, status: "running", resultKeys: map[string]bool{}, inspectedCommentIDs: map[string]bool{}, successfulWrites: map[string]bool{}, messages: messages, input: input}
	e.runs[r.ID] = r
	s.activeRun = r.ID
	e.auditLocked(r, "run_started", "", "")
	e.mu.Unlock()
	go e.advance(r.ID)
	e.timeout.ScheduleRun(func() { e.expireRun(r.ID) })
	return r.ID, nil
}

func (e *Engine) Events(runID string, after int) ([]Event, int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.runs[runID]
	if r == nil {
		return nil, after, fmt.Errorf("RUN_NOT_FOUND")
	}
	if after < 0 {
		after = 0
	}
	if after > len(r.events) {
		after = len(r.events)
	}
	// A JSON null event collection breaks the Web Host's polling iterator.
	// Keep the wire contract stable by returning [] when a poll has no events.
	events := make([]Event, 0, len(r.events)-after)
	events = append(events, r.events[after:]...)
	return events, len(r.events), nil
}

func (e *Engine) SubmitToolResult(runID string, result ToolResult) error {
	e.mu.Lock()
	r := e.runs[runID]
	if r == nil {
		e.mu.Unlock()
		return fmt.Errorf("RUN_NOT_FOUND")
	}
	if r.status == "cancelled" {
		e.mu.Unlock()
		return fmt.Errorf("RUN_CANCELLED")
	}
	if result.IdempotencyKey == "" {
		e.mu.Unlock()
		return fmt.Errorf("IDEMPOTENCY_KEY_REQUIRED")
	}
	if r.resultKeys[result.IdempotencyKey] {
		e.mu.Unlock()
		return nil
	}
	if r.pending == nil || r.pending.ID != result.CallID {
		e.mu.Unlock()
		return fmt.Errorf("UNKNOWN_TOOL_CALL")
	}
	p := r.pending
	r.resultKeys[result.IdempotencyKey] = true
	r.pending = nil
	if p.Name == "frontend_comment_list" && result.OK {
		recordInspectedCommentIDs(r, result.Output)
	}
	intercepted := false
	if raw, ok := result.Output["intercepted"].(bool); ok && raw {
		intercepted = true
	}
	isWrite := isFrontendWrite(p.Name)
	if isWrite && r.write != nil {
		if !intercepted {
			e.failLocked(r, "FRONTEND_WRITE_INTERCEPT_REQUIRED")
			e.mu.Unlock()
			return nil
		}
		// A single model response may contain several writes. Every original
		// Tool Call must first receive its interception result before the model
		// sees a confirmation request.
		r.awaitingApprovalText = len(r.queued) == 0
	} else if isWrite && result.OK {
		r.successfulWrites[p.Name] = true
	}
	payload := map[string]any{"ok": result.OK, "output": result.Output, "error": result.Error}
	b, _ := json.Marshal(payload)
	if isWrite && r.write == nil {
		// The original Tool Call was already answered by FRONTEND_INTERCEPTED.
		// The confirmed execution result is a new host fact, so it must not be a
		// second ToolMessage for that already-closed call.
		r.messages = append(r.messages, &schema.Message{Role: schema.User, Content: "FRONTEND_WRITE_RESULT: " + string(b)})
	} else {
		r.messages = append(r.messages, schema.ToolMessage(string(b), p.ID, schema.WithToolName(p.Name)))
	}
	logAgent(r, "FRONTEND TOOL RESULT", "tool: "+p.Name, "call: "+p.ID, "result:\n"+prettyJSON(b))
	e.auditLocked(r, "frontend_result", p.Name, fmt.Sprintf("ok=%t", result.OK))
	if isWrite && r.write == nil && len(r.executingWrites) > 0 {
		e.dispatchNextApprovedWriteLocked(r)
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	go e.advance(runID)
	return nil
}

func (e *Engine) ConfirmWrite(runID string, approved bool) error {
	e.mu.Lock()
	r := e.runs[runID]
	if r == nil {
		e.mu.Unlock()
		return fmt.Errorf("RUN_NOT_FOUND")
	}
	if r.write == nil {
		e.mu.Unlock()
		return fmt.Errorf("NO_PENDING_APPROVAL")
	}
	if !approved {
		write := r.write
		r.write = nil
		r.writes = nil
		r.executingWrites = nil
		r.awaitingApprovalText = false
		logical, _ := frontendToolName(write.ToolName)
		if logical == "" {
			logical = "this write operation"
		}
		// The initial write Tool Call was already closed by the frontend's
		// intercepted Tool Result. A later confirmation rejection is a new user
		// decision, not a second Tool Result for that old call; emitting another
		// ToolMessage would violate the OpenAI tool-call message ordering.
		decision := "USER_REJECTED: the user declined " + logical + "; do not retry it unless the user explicitly asks again"
		r.messages = append(r.messages, &schema.Message{Role: schema.User, Content: decision})
		logAgent(r, "USER REJECTED WRITE", "tool: "+logical, "decision:\n"+decision)
		e.auditLocked(r, "write_rejected", logical, "no side effect")
		e.mu.Unlock()
		go e.advance(runID)
		return nil
	}
	write := r.write
	r.write = nil
	r.awaitingApprovalText = false
	if write.ToolName != "" {
		r.executingWrites = append(r.executingWrites, r.writes...)
		r.writes = nil
		e.dispatchNextApprovedWriteLocked(r)
		e.mu.Unlock()
		return nil
	}
	args := write.Arguments
	callID := write.CallID
	videoID, _ := args["videoId"].(string)
	content, _ := args["content"].(string)
	c, err := e.business.CreateComment(videoID, content)
	if err != nil {
		e.failLocked(r, err.Error())
		e.mu.Unlock()
		return nil
	}
	b, _ := json.Marshal(c)
	if callID == "" {
		callID = "approval-" + uuid.NewString()
	}
	r.messages = append(r.messages, schema.ToolMessage(string(b), callID, schema.WithToolName("comment_create")))
	logAgent(r, "BACKEND TOOL RESULT", "tool: comment_create", "call: "+callID, "result:\n"+prettyJSON(b))
	e.auditLocked(r, "write_approved", "comment.create", "comment created")
	e.mu.Unlock()
	go e.advance(runID)
	return nil
}

func (e *Engine) dispatchNextApprovedWriteLocked(r *run) {
	if len(r.executingWrites) == 0 {
		return
	}
	write := r.executingWrites[0]
	r.executingWrites = r.executingWrites[1:]
	r.pending = &pendingCall{ID: write.CallID, Name: write.ToolName, Arguments: write.Arguments}
	logical, _ := frontendToolName(write.ToolName)
	e.emitLocked(r, "tool_call", write.CallID, logical, write.Arguments, "", "")
	e.auditLocked(r, "write_approved", logical, "dispatched to web host")
}

func (e *Engine) Cancel(runID, reason string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.runs[runID]
	if r == nil {
		return fmt.Errorf("RUN_NOT_FOUND")
	}
	if r.status == "completed" || r.status == "cancelled" {
		return nil
	}
	e.interrupt.Apply(e, r, reason)
	return nil
}

func (e *Engine) Audits() []AuditEntry {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]AuditEntry(nil), e.audit...)
}
func (e *Engine) ListVideos() []business.Video { return e.business.ListVideos() }
func (e *Engine) ListComments(videoID string) ([]business.Comment, error) {
	return e.business.ListComments(videoID)
}
func (e *Engine) CreateComment(videoID, content string) (business.Comment, error) {
	return e.business.CreateComment(videoID, content)
}
func (e *Engine) WeeklyPopular(likeMin int) []business.Video {
	return e.business.WeeklyPopular(likeMin)
}
func (e *Engine) CreateCollection(title string, ids []string) (business.Collection, error) {
	return e.business.CreateCollection(title, ids)
}
func (e *Engine) ListCollections() []business.Collection { return e.business.ListCollections() }
func (e *Engine) ReplyComment(commentID, content string) (business.Comment, error) {
	return e.business.ReplyComment(commentID, content)
}

func (e *Engine) advance(runID string) {
	for {
		e.mu.Lock()
		r := e.runs[runID]
		if r == nil || r.status != "running" || r.pending != nil || (r.write != nil && !r.awaitingApprovalText && len(r.queued) == 0) {
			e.mu.Unlock()
			return
		}
		if r.toolCalls >= maxToolCalls {
			e.failLocked(r, "RUN_BUDGET_EXCEEDED")
			e.mu.Unlock()
			return
		}
		var call schema.ToolCall
		if len(r.queued) > 0 {
			call = r.queued[0]
			r.queued = r.queued[1:]
		} else {
			if r.iterations >= maxIterations {
				e.failLocked(r, "RUN_BUDGET_EXCEEDED")
				e.mu.Unlock()
				return
			}
			r.iterations++
			messages := append([]*schema.Message(nil), r.messages...)
			e.mu.Unlock()
			response, err := e.planner.Generate(r.ctx, messages, e.tools)
			if err != nil {
				e.mu.Lock()
				if r.status == "running" {
					e.failLocked(r, "MODEL_ERROR: "+err.Error())
				}
				e.mu.Unlock()
				return
			}
			e.mu.Lock()
			if r.status != "running" {
				e.mu.Unlock()
				return
			}
			r.messages = append(r.messages, response)
			logAgent(r, "MODEL RESPONSE", fmt.Sprintf("tool calls: %d", len(response.ToolCalls)), "content:\n"+response.Content)
			// Surface only the model's own user-visible progress text. Tool results
			// and inferred execution plans intentionally do not create thought events.
			thought := strings.TrimSpace(response.Content)
			if len(response.ToolCalls) > 0 && thought != "" {
				e.emitLocked(r, "agent_thought", "", "", nil, thought, "")
			}
			if len(response.ToolCalls) == 0 {
				if r.awaitingApprovalText && r.write != nil {
					if !isCompactConfirmationRequest(response.Content) {
						r.messages = append(r.messages, &schema.Message{Role: schema.System, Content: "Validation error: your intercepted-write confirmation must be exactly one short line in the form 请求执行：<任务简短描述>. Do not add explanation, a list, markdown, or another tool call."})
						e.auditLocked(r, "confirmation_summary_blocked", "", "invalid format")
						e.mu.Unlock()
						continue
					}
					r.awaitingApprovalText = false
					logical, _ := frontendToolName(r.write.ToolName)
					e.emitLocked(r, "approval_required", "", logical, r.write.Arguments, response.Content, "")
					e.auditLocked(r, "approval_required", logical, "agent summary delivered to frontend")
					e.mu.Unlock()
					return
				}
				if claimsCommentWriteSuccess(response.Content) && !r.successfulWrites["frontend_comment_reply"] && !r.successfulWrites["frontend_comment_publish"] {
					r.messages = append(r.messages, &schema.Message{Role: schema.System, Content: "Validation error: your draft final response claimed that a comment was published or replied to, but no frontend_comment_reply or frontend_comment_publish execution result with ok=true exists in this run. Do not send that claim. Give a corrected response that accurately says only what completed."})
					e.auditLocked(r, "model_claim_blocked", "comment", "missing successful tool result")
					e.mu.Unlock()
					continue
				}
				logAgent(r, "RUN COMPLETE", "final response:\n"+response.Content)
				e.persistConversationLocked(r, response.Content)
				e.emitLocked(r, "assistant_message", "", "", nil, response.Content, "")
				e.emitLocked(r, "run_complete", "", "", nil, "", "")
				e.finishLocked(r, "completed")
				e.mu.Unlock()
				return
			}
			if r.awaitingApprovalText && r.write != nil {
				e.failLocked(r, "CONFIRMATION_SUMMARY_MUST_NOT_CALL_TOOL")
				e.mu.Unlock()
				return
			}
			r.queued = append(r.queued, response.ToolCalls...)
			call = r.queued[0]
			r.queued = r.queued[1:]
		}
		r.toolCalls++
		name := call.Function.Name
		var args map[string]any
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
			e.failLocked(r, "INVALID_TOOL_ARGUMENTS")
			e.mu.Unlock()
			return
		}
		argsJSON, _ := json.Marshal(args)
		logAgent(r, "TOOL CALL", "tool: "+name, "call: "+call.ID, "arguments:\n"+prettyJSON(argsJSON))
		if logical, isFrontend := frontendToolName(name); isFrontend {
			s := e.sessions[r.SessionID]
			if s == nil || !Allows(s.Manifests, logical, "1.0.0") {
				e.failLocked(r, "FRONTEND_TOOL_NOT_AUTHORIZED")
				e.mu.Unlock()
				return
			}
			id := call.ID
			if id == "" {
				id = "call-" + uuid.NewString()
			}
			if name == "frontend_comment_reply" {
				commentID, _ := args["commentId"].(string)
				if !r.inspectedCommentIDs[commentID] {
					e.failLocked(r, "COMMENT_REPLY_REQUIRES_COMMENT_LIST")
					e.mu.Unlock()
					return
				}
			}
			if isFrontendWrite(name) {
				write := pendingWrite{CallID: id, ToolName: name, Arguments: args}
				r.write = &write
				r.writes = append(r.writes, write)
				// First phase: expose the exact command to the web host, but mark it
				// as intercepted. The host must return that interception to the Agent
				// before any confirmation UI or business operation is allowed.
				r.pending = &pendingCall{ID: id, Name: name, Arguments: args}
				e.emitLocked(r, "tool_call", id, logical, args, "", "")
				r.events[len(r.events)-1].RequiresConfirmation = true
				e.auditLocked(r, "frontend_interception_requested", logical, "awaiting intercepted tool result")
				e.timeout.ScheduleTool(func() { e.expireToolCall(r.ID, id) })
				e.mu.Unlock()
				return
			}
			r.pending = &pendingCall{ID: id, Name: name, Arguments: args}
			e.emitLocked(r, "tool_call", id, logical, args, "", "")
			e.auditLocked(r, "frontend_dispatched", logical, "waiting for tool result")
			e.timeout.ScheduleTool(func() { e.expireToolCall(r.ID, id) })
			e.mu.Unlock()
			return
		}
		if name == "video_list" || name == "comment_list" || name == "comment_create" {
			e.failLocked(r, "DIRECT_BUSINESS_TOOL_FORBIDDEN")
			e.mu.Unlock()
			return
		}
		if name == "comment_create" {
			r.write = &pendingWrite{CallID: call.ID, Arguments: args}
			e.emitLocked(r, "approval_required", "", "comment.create", args, "Confirm publishing this draft.", "")
			e.auditLocked(r, "approval_required", "comment.create", "awaiting user")
			e.mu.Unlock()
			return
		}
		var out any
		var err error
		switch name {
		case "video_list":
			out = e.business.ListVideos()
		case "comment_list":
			id, _ := args["videoId"].(string)
			out, err = e.business.ListComments(id)
		default:
			err = fmt.Errorf("TOOL_NOT_REGISTERED: %s", name)
		}
		if err != nil {
			e.failLocked(r, err.Error())
			e.mu.Unlock()
			return
		}
		b, _ := json.Marshal(out)
		r.messages = append(r.messages, schema.ToolMessage(string(b), call.ID, schema.WithToolName(name)))
		logAgent(r, "BACKEND TOOL RESULT", "tool: "+name, "call: "+call.ID, "result:\n"+prettyJSON(b))
		e.auditLocked(r, "backend_tool_succeeded", name, "output omitted")
		e.mu.Unlock()
	}
}

func (e *Engine) expireRun(runID string) {
	time.Sleep(maxRunDuration)
	e.mu.Lock()
	r := e.runs[runID]
	if r == nil || r.status != "running" {
		e.mu.Unlock()
		return
	}
	if r.write != nil {
		// Human confirmation is not model/tool execution. Give it a separate
		// bounded window instead of expiring while the user is reading a plan.
		e.mu.Unlock()
		time.Sleep(45 * time.Second)
		e.mu.Lock()
		r = e.runs[runID]
		if r == nil || r.status != "running" || r.write == nil {
			e.mu.Unlock()
			return
		}
		e.failLocked(r, "CONFIRMATION_TIMEOUT: user did not confirm within 60 seconds")
		e.mu.Unlock()
		return
	}
	e.failLocked(r, "RUN_TIMEOUT: backend execution budget exceeded")
	e.mu.Unlock()
}

func (e *Engine) expireToolCall(runID, callID string) {
	time.Sleep(toolCallTimeout)
	e.mu.Lock()
	r := e.runs[runID]
	if r == nil || r.status != "running" || r.pending == nil || r.pending.ID != callID {
		e.mu.Unlock()
		return
	}
	p := r.pending
	r.pending = nil
	payload := map[string]any{"ok": false, "error": "TOOL_TIMEOUT: frontend host did not respond; do not retry this call"}
	b, _ := json.Marshal(payload)
	r.messages = append(r.messages, schema.ToolMessage(string(b), p.ID, schema.WithToolName(p.Name)))
	e.emitLocked(r, "tool_result", p.ID, p.Name, p.Arguments, "", "TOOL_TIMEOUT: frontend host did not respond; do not retry")
	e.auditLocked(r, "tool_timeout", p.Name, "not retried")
	e.mu.Unlock()
	go e.advance(runID)
}

func frontendToolName(name string) (string, bool) {
	logical := map[string]string{
		"frontend_video_open": "video.open", "frontend_video_list_mine": "video.listMine", "frontend_video_analyze_weekly": "video.analyzeWeekly",
		"frontend_comment_prefill": "comment.prefill", "frontend_comment_publish": "comment.publish", "frontend_comment_list": "comment.list", "frontend_comment_reply": "comment.reply", "frontend_collection_preview": "collection.preview", "frontend_collection_create": "collection.create",
	}
	v, ok := logical[name]
	return v, ok
}

func (e *Engine) emitLocked(r *run, typ, callID, tool string, args map[string]any, content, reason string) {
	r.nextSequence++
	event := Event{EventID: fmt.Sprintf("evt-%s-%d", r.ID, r.nextSequence), Sequence: r.nextSequence, Type: typ, RunID: r.ID, TraceID: r.TraceID, CallID: callID, ToolName: tool, ToolVersion: func() string {
		if tool != "" {
			return "1.0.0"
		}
		return ""
	}(), Arguments: args, Content: content, Reason: reason}
	r.events = append(r.events, event)
	e.observe.Record(r, event)
}
func (e *Engine) finishLocked(r *run, status string) {
	r.status = status
	if s := e.sessions[r.SessionID]; s != nil && s.activeRun == r.ID {
		s.activeRun = ""
	}
	r.cancel()
}
func (e *Engine) failLocked(r *run, reason string) {
	e.emitLocked(r, "run_failed", "", "", nil, "", reason)
	e.finishLocked(r, "failed")
	e.auditLocked(r, "failed", "", reason)
}
func (e *Engine) auditLocked(r *run, decision, tool, detail string) {
	e.audit = append(e.audit, AuditEntry{At: time.Now(), RunID: r.ID, TraceID: r.TraceID, Decision: decision, ToolName: tool, Detail: detail})
}

const logDivider = "════════════════════════════════════════════════════════════"

func logAgent(r *run, title string, lines ...string) {
	log.Printf("\n%s\n[VIDEO AGENT · %s]\nrunId:   %s\ntraceId: %s\n%s\n%s", logDivider, title, r.ID, r.TraceID, strings.Join(lines, "\n"), logDivider)
}

func prettyJSON(raw []byte) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return string(raw)
	}
	pretty, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return string(raw)
	}
	return string(pretty)
}
