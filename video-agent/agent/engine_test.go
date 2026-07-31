package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino-examples/quickstart/chatwitheino/demo/video-agent/business"
	"github.com/cloudwego/eino/schema"
)

type fakePlanner struct {
	mu       sync.Mutex
	replies  []*schema.Message
	calls    int
	messages [][]*schema.Message
}

func (f *fakePlanner) Generate(_ context.Context, messages []*schema.Message, _ []*schema.ToolInfo) (*schema.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, append([]*schema.Message(nil), messages...))
	r := f.replies[f.calls]
	f.calls++
	return r, nil
}
func call(id, name, args string) *schema.Message {
	return schema.AssistantMessage("", []schema.ToolCall{{ID: id, Type: "function", Function: schema.FunctionCall{Name: name, Arguments: args}}})
}
func waitEvents(t *testing.T, e *Engine, run string, want string) []Event {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		events, _, err := e.Events(run, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range events {
			if v.Type == want {
				return events
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("event %q not received", want)
	return nil
}

func eventCallID(t *testing.T, events []Event, tool string, requiresConfirmation bool) string {
	t.Helper()
	for _, event := range events {
		if event.Type == "tool_call" && event.ToolName == tool && event.RequiresConfirmation == requiresConfirmation {
			return event.CallID
		}
	}
	t.Fatalf("tool call %s (requiresConfirmation=%t) not found in %#v", tool, requiresConfirmation, events)
	return ""
}

func waitForToolCall(t *testing.T, e *Engine, run, tool string, requiresConfirmation bool) string {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		events, _, err := e.Events(run, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Type == "tool_call" && event.ToolName == tool && event.RequiresConfirmation == requiresConfirmation {
				return event.CallID
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for tool call %s (requiresConfirmation=%t)", tool, requiresConfirmation)
	return ""
}

func waitForCallID(t *testing.T, e *Engine, run, callID string, requiresConfirmation bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		events, _, err := e.Events(run, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Type == "tool_call" && event.CallID == callID && event.RequiresConfirmation == requiresConfirmation {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for call %s", callID)
}

func submitInterceptedWrite(t *testing.T, e *Engine, run, callID, key string) {
	t.Helper()
	err := e.SubmitToolResult(run, ToolResult{CallID: callID, IdempotencyKey: key, OK: true, Output: map[string]any{"intercepted": true, "requiresConfirmation": true}})
	if err != nil {
		t.Fatal(err)
	}
}
func testSession(t *testing.T, e *Engine) (string, string) {
	t.Helper()
	h := CatalogHash(FrontendManifest)
	id, err := e.InitSession(h, FrontendManifest)
	if err != nil {
		t.Fatal(err)
	}
	return id, h
}

func TestAgentLoopsThroughBackendAndFrontendTool(t *testing.T) {
	p := &fakePlanner{replies: []*schema.Message{schema.AssistantMessage("我正在打开第一个视频。", []schema.ToolCall{{ID: "browser-1", Type: "function", Function: schema.FunctionCall{Name: "frontend_video_open", Arguments: `{"videoId":"video-1"}`}}}), schema.AssistantMessage("已经为你打开第一个视频。", nil)}}
	e, err := New(p, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	sid, h := testSession(t, e)
	run, err := e.StartRun(sid, "打开第一个视频", "trace-1", h)
	if err != nil {
		t.Fatal(err)
	}
	events := waitEvents(t, e, run, "tool_call")
	var remote Event
	for _, v := range events {
		if v.Type == "tool_call" {
			remote = v
		}
	}
	if remote.ToolName != "video.open" {
		t.Fatalf("logical tool name = %q", remote.ToolName)
	}
	foundThought := false
	for _, event := range events {
		if event.Type == "agent_thought" && event.Content == "我正在打开第一个视频。" {
			foundThought = true
		}
	}
	if !foundThought {
		t.Fatal("tool planning thought was not emitted")
	}
	r := ToolResult{CallID: remote.CallID, IdempotencyKey: "same-result", OK: true, Output: map[string]any{"status": "done"}}
	if err := e.SubmitToolResult(run, r); err != nil {
		t.Fatal(err)
	}
	if err := e.SubmitToolResult(run, r); err != nil {
		t.Fatalf("idempotent retry: %v", err)
	}
	events = waitEvents(t, e, run, "run_complete")
	found := false
	for _, v := range events {
		if v.Type == "assistant_message" && v.Content != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("final assistant message missing")
	}
}

func TestWriteRequiresConfirmationAndBadCatalogIsRejected(t *testing.T) {
	planner := &fakePlanner{replies: []*schema.Message{
		call("write-1", "frontend_collection_create", `{"title":"本周热门","videoIds":["video-1"]}`),
		schema.AssistantMessage("请求执行：创建合集「本周热门」", nil),
		schema.AssistantMessage("你拒绝了创建合集，因此我没有执行写入操作。", nil),
	}}
	e, err := New(planner, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.InitSession("wrong", FrontendManifest); err == nil {
		t.Fatal("bad hash accepted")
	}
	sid, h := testSession(t, e)
	run, err := e.StartRun(sid, "写评论", "trace-2", h)
	if err != nil {
		t.Fatal(err)
	}
	events := waitEvents(t, e, run, "tool_call")
	interceptCall := eventCallID(t, events, "collection.create", true)
	submitInterceptedWrite(t, e, run, interceptCall, "intercept-write-1")
	events = waitEvents(t, e, run, "approval_required")
	foundApprovalContent := false
	for _, event := range events {
		if event.Type == "approval_required" && event.Content == "请求执行：创建合集「本周热门」" {
			foundApprovalContent = true
		}
		if event.Type == "assistant_message" && event.Content == "请求执行：创建合集「本周热门」" {
			t.Fatal("confirmation summary must be rendered in the approval card, not as a normal assistant message")
		}
	}
	if !foundApprovalContent {
		t.Fatal("agent confirmation summary missing from approval event")
	}
	before, _ := e.ListComments("video-1")
	if err := e.ConfirmWrite(run, false); err != nil {
		t.Fatal(err)
	}
	after, _ := e.ListComments("video-1")
	if len(before) != len(after) {
		t.Fatal("rejected write changed comments")
	}
	events = waitEvents(t, e, run, "run_complete")
	planner.mu.Lock()
	lastMessages := planner.messages[len(planner.messages)-1]
	planner.mu.Unlock()
	foundRejection := false
	for _, message := range lastMessages {
		if message.Role == schema.User && strings.Contains(message.Content, "USER_REJECTED") {
			foundRejection = true
		}
	}
	if !foundRejection {
		t.Fatal("model did not receive the user rejection decision")
	}
	for _, event := range events {
		if event.Type == "assistant_message" && event.Content == "你拒绝了创建合集，因此我没有执行写入操作。" {
			return
		}
	}
	t.Fatal("rejected write must be handled by the model")
}

func TestApprovedWriteCreatesExactlyOneComment(t *testing.T) {
	svc := business.NewService()
	planner := &fakePlanner{replies: []*schema.Message{call("write-1", "frontend_collection_create", `{"title":"本周热门","videoIds":["video-1"]}`), schema.AssistantMessage("请求执行：创建合集「本周热门」", nil), schema.AssistantMessage("合集已经创建。", nil)}}
	e, err := New(planner, svc)
	if err != nil {
		t.Fatal(err)
	}
	sid, h := testSession(t, e)
	run, err := e.StartRun(sid, "写评论", "trace-3", h)
	if err != nil {
		t.Fatal(err)
	}
	events := waitEvents(t, e, run, "tool_call")
	interceptCall := eventCallID(t, events, "collection.create", true)
	submitInterceptedWrite(t, e, run, interceptCall, "intercept-collection-write")
	waitEvents(t, e, run, "approval_required")
	if err := e.ConfirmWrite(run, true); err != nil {
		t.Fatal(err)
	}
	callID := waitForToolCall(t, e, run, "collection.create", false)
	if err := e.SubmitToolResult(run, ToolResult{CallID: callID, IdempotencyKey: "collection-write", OK: true}); err != nil {
		t.Fatal(err)
	}
	waitEvents(t, e, run, "run_complete")
	planner.mu.Lock()
	finalInput := planner.messages[len(planner.messages)-1]
	planner.mu.Unlock()
	foundWriteResult := false
	for _, message := range finalInput {
		if message.Role == schema.User && strings.Contains(message.Content, "FRONTEND_WRITE_RESULT") {
			foundWriteResult = true
		}
	}
	if !foundWriteResult {
		t.Fatal("confirmed frontend execution result was not supplied as a new user-context message")
	}
}

func TestMultipleToolCallsFromOneAssistantMessageAllReceiveResults(t *testing.T) {
	svc := business.NewService()
	first := schema.AssistantMessage("", []schema.ToolCall{
		{ID: "prefill-1", Type: "function", Function: schema.FunctionCall{Name: "frontend_comment_prefill", Arguments: `{"videoId":"video-1","content":"真不错"}`}},
		{ID: "write-1", Type: "function", Function: schema.FunctionCall{Name: "frontend_collection_create", Arguments: `{"title":"真不错","videoIds":["video-1"]}`}},
	})
	e, err := New(&fakePlanner{replies: []*schema.Message{first, schema.AssistantMessage("请求执行：创建合集「真不错」", nil), schema.AssistantMessage("合集已创建。", nil)}}, svc)
	if err != nil {
		t.Fatal(err)
	}
	sid, h := testSession(t, e)
	run, err := e.StartRun(sid, "评论一下内容", "trace-5", h)
	if err != nil {
		t.Fatal(err)
	}
	events := waitEvents(t, e, run, "tool_call")
	var callID string
	for _, event := range events {
		if event.Type == "tool_call" {
			callID = event.CallID
		}
	}
	if err := e.SubmitToolResult(run, ToolResult{CallID: callID, IdempotencyKey: "prefill-result", OK: true}); err != nil {
		t.Fatal(err)
	}
	interceptCall := waitForToolCall(t, e, run, "collection.create", true)
	submitInterceptedWrite(t, e, run, interceptCall, "intercept-collection-multi")
	waitEvents(t, e, run, "approval_required")
	if err := e.ConfirmWrite(run, true); err != nil {
		t.Fatal(err)
	}
	callID = waitForToolCall(t, e, run, "collection.create", false)
	if err := e.SubmitToolResult(run, ToolResult{CallID: callID, IdempotencyKey: "collection-multi", OK: true}); err != nil {
		t.Fatal(err)
	}
	waitEvents(t, e, run, "run_complete")
}

func TestEmptyPollReturnsAnArray(t *testing.T) {
	e, err := New(&fakePlanner{replies: []*schema.Message{schema.AssistantMessage("ok", nil)}}, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	sid, h := testSession(t, e)
	run, err := e.StartRun(sid, "hello", "trace-4", h)
	if err != nil {
		t.Fatal(err)
	}
	waitEvents(t, e, run, "run_complete")
	_, cursor, err := e.Events(run, 0)
	if err != nil {
		t.Fatal(err)
	}
	events, _, err := e.Events(run, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if events == nil || len(events) != 0 {
		t.Fatalf("empty poll must return non-nil empty slice: %#v", events)
	}
}

func TestSessionCarriesCompletedConversationToNextRun(t *testing.T) {
	planner := &fakePlanner{replies: []*schema.Message{
		schema.AssistantMessage("第一轮回答", nil),
		schema.AssistantMessage("第二轮回答", nil),
	}}
	e, err := New(planner, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	sid, hash := testSession(t, e)
	first, err := e.StartRun(sid, "第一轮问题", "trace-session-1", hash)
	if err != nil {
		t.Fatal(err)
	}
	waitEvents(t, e, first, "run_complete")
	second, err := e.StartRun(sid, "第二轮问题", "trace-session-2", hash)
	if err != nil {
		t.Fatal(err)
	}
	waitEvents(t, e, second, "run_complete")
	planner.mu.Lock()
	secondInput := planner.messages[1]
	planner.mu.Unlock()
	if len(secondInput) != 4 || secondInput[1].Content != "第一轮问题" || secondInput[2].Content != "第一轮回答" || secondInput[3].Content != "第二轮问题" {
		t.Fatalf("second run did not receive completed session context: %#v", secondInput)
	}
	sessions := e.Sessions()
	if len(sessions) != 1 || sessions[0].Turns != 2 {
		t.Fatalf("session metadata = %#v", sessions)
	}
}

func TestReplyRequiresInspectingCommentThenConfirmation(t *testing.T) {
	planner := &fakePlanner{replies: []*schema.Message{
		call("comments-1", "frontend_comment_list", `{"videoId":"video-1"}`),
		call("reply-1", "frontend_comment_reply", `{"commentId":"comment-1","content":"谢谢你的喜欢！"}`),
		schema.AssistantMessage("请求执行：回复小鹿的评论", nil),
		schema.AssistantMessage("已回复小鹿的评论。", nil),
	}}
	e, err := New(planner, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	sid, hash := testSession(t, e)
	run, err := e.StartRun(sid, "查看评论并回复第一条", "trace-reply", hash)
	if err != nil {
		t.Fatal(err)
	}
	events := waitEvents(t, e, run, "tool_call")
	var listCall string
	for _, event := range events {
		if event.ToolName == "comment.list" {
			listCall = event.CallID
		}
	}
	if listCall == "" {
		t.Fatal("comment.list was not dispatched")
	}
	if err := e.SubmitToolResult(run, ToolResult{CallID: listCall, IdempotencyKey: "comments-1", OK: true, Output: map[string]any{"comments": []any{map[string]any{"id": "comment-1", "author": "小鹿", "content": "这个光线好温柔。"}}}}); err != nil {
		t.Fatal(err)
	}
	interceptCall := waitForToolCall(t, e, run, "comment.reply", true)
	submitInterceptedWrite(t, e, run, interceptCall, "intercept-reply-1")
	waitEvents(t, e, run, "approval_required")
	if err := e.ConfirmWrite(run, true); err != nil {
		t.Fatal(err)
	}
	replyCall := waitForToolCall(t, e, run, "comment.reply", false)
	if err := e.SubmitToolResult(run, ToolResult{CallID: replyCall, IdempotencyKey: "reply-1", OK: true, Output: map[string]any{"operation": "comment.reply", "published": true}}); err != nil {
		t.Fatal(err)
	}
	waitEvents(t, e, run, "run_complete")
}

func TestReplyWithoutCommentListIsRejected(t *testing.T) {
	e, err := New(&fakePlanner{replies: []*schema.Message{call("reply-1", "frontend_comment_reply", `{"commentId":"comment-1","content":"谢谢"}`)}}, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	sid, hash := testSession(t, e)
	run, err := e.StartRun(sid, "回复评论", "trace-reply-guard", hash)
	if err != nil {
		t.Fatal(err)
	}
	events := waitEvents(t, e, run, "run_failed")
	for _, event := range events {
		if event.Type == "run_failed" && event.Reason == "COMMENT_REPLY_REQUIRES_COMMENT_LIST" {
			return
		}
	}
	t.Fatalf("expected reply inspection guard, events=%#v", events)
}

func TestPrefillCannotBeReportedAsPublishedComment(t *testing.T) {
	planner := &fakePlanner{replies: []*schema.Message{
		call("prefill-1", "frontend_comment_prefill", `{"videoId":"video-1","content":"谢谢大家"}`),
		schema.AssistantMessage("✅ 评论已成功发布！", nil),
		schema.AssistantMessage("草稿已填入评论框，尚未发布；请由你自行点击发布。", nil),
	}}
	e, err := New(planner, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	sid, hash := testSession(t, e)
	run, err := e.StartRun(sid, "帮我写评论", "trace-prefill", hash)
	if err != nil {
		t.Fatal(err)
	}
	events := waitEvents(t, e, run, "tool_call")
	var prefillCall string
	for _, event := range events {
		if event.Type == "tool_call" {
			prefillCall = event.CallID
		}
	}
	if prefillCall == "" {
		t.Fatal("prefill tool call missing")
	}
	if err := e.SubmitToolResult(run, ToolResult{CallID: prefillCall, IdempotencyKey: "prefill-1", OK: true, Output: map[string]any{"operation": "comment.prefill", "draftPrepared": true, "published": false}}); err != nil {
		t.Fatal(err)
	}
	events = waitEvents(t, e, run, "run_complete")
	for _, event := range events {
		if event.Type == "assistant_message" && strings.Contains(event.Content, "成功发布") {
			t.Fatalf("prefill-only run emitted a false publish claim: %q", event.Content)
		}
	}
	foundCorrection := false
	for _, event := range events {
		if event.Type == "assistant_message" && strings.Contains(event.Content, "尚未发布") {
			foundCorrection = true
		}
	}
	if !foundCorrection {
		t.Fatalf("expected model correction after invalid success claim: %#v", events)
	}
}

func TestMultipleInterceptedWritesAreConfirmedAndExecutedAsOneBatch(t *testing.T) {
	first := schema.AssistantMessage("", []schema.ToolCall{
		{ID: "batch-1", Type: "function", Function: schema.FunctionCall{Name: "frontend_collection_create", Arguments: `{"title":"合集一","videoIds":["video-1"]}`}},
		{ID: "batch-2", Type: "function", Function: schema.FunctionCall{Name: "frontend_collection_create", Arguments: `{"title":"合集二","videoIds":["video-2"]}`}},
	})
	e, err := New(&fakePlanner{replies: []*schema.Message{first, schema.AssistantMessage("请求执行：创建两个合集", nil), schema.AssistantMessage("两个合集均已创建。", nil)}}, business.NewService())
	if err != nil {
		t.Fatal(err)
	}
	sid, hash := testSession(t, e)
	run, err := e.StartRun(sid, "创建两个合集", "trace-batch", hash)
	if err != nil {
		t.Fatal(err)
	}
	waitForCallID(t, e, run, "batch-1", true)
	submitInterceptedWrite(t, e, run, "batch-1", "intercept-batch-1")
	waitForCallID(t, e, run, "batch-2", true)
	submitInterceptedWrite(t, e, run, "batch-2", "intercept-batch-2")
	waitEvents(t, e, run, "approval_required")
	if err := e.ConfirmWrite(run, true); err != nil {
		t.Fatal(err)
	}
	waitForCallID(t, e, run, "batch-1", false)
	if err := e.SubmitToolResult(run, ToolResult{CallID: "batch-1", IdempotencyKey: "execute-batch-1", OK: true}); err != nil {
		t.Fatal(err)
	}
	waitForCallID(t, e, run, "batch-2", false)
	if err := e.SubmitToolResult(run, ToolResult{CallID: "batch-2", IdempotencyKey: "execute-batch-2", OK: true}); err != nil {
		t.Fatal(err)
	}
	waitEvents(t, e, run, "run_complete")
}
