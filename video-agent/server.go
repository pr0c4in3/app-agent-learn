package videoagent

import (
	"context"
	_ "embed"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudwego/eino-examples/quickstart/chatwitheino/demo/video-agent/agent"
	"github.com/cloudwego/hertz/pkg/app"
	hserver "github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/hertz-contrib/sse"
)

//go:embed web/index.html
var indexHTML []byte

type Server struct {
	engine     *agent.Engine
	host, port string
}

func NewServer(engine *agent.Engine, host, port string) *Server {
	return &Server{engine: engine, host: host, port: port}
}
func (s *Server) Spin() {
	h := hserver.Default(hserver.WithHostPorts(s.host + ":" + s.port))
	h.GET("/", func(_ context.Context, c *app.RequestContext) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexHTML)
	})
	h.GET("/api/videos", func(_ context.Context, c *app.RequestContext) {
		c.JSON(http.StatusOK, map[string]any{"videos": s.engine.ListVideos()})
	})
	h.GET("/api/videos/:id/comments", func(_ context.Context, c *app.RequestContext) {
		comments, err := s.engine.ListComments(c.Param("id"))
		if err != nil {
			fail(c, http.StatusNotFound, err)
			return
		}
		c.JSON(http.StatusOK, map[string]any{"comments": comments})
	})
	h.POST("/api/videos/:id/comments", func(_ context.Context, c *app.RequestContext) {
		var r struct {
			Content string `json:"content"`
		}
		if !bind(c, &r) {
			return
		}
		out, err := s.engine.CreateComment(c.Param("id"), r.Content)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusCreated, out)
	})
	h.GET("/api/analytics/weekly", func(_ context.Context, c *app.RequestContext) {
		likeMin, _ := strconv.Atoi(string(c.QueryArgs().Peek("likeMin")))
		if likeMin == 0 {
			likeMin = 100
		}
		c.JSON(http.StatusOK, map[string]any{"window": "2026-07-25 ~ 2026-07-31", "likeMin": likeMin, "videos": s.engine.WeeklyPopular(likeMin)})
	})
	h.GET("/api/collections", func(_ context.Context, c *app.RequestContext) {
		c.JSON(http.StatusOK, map[string]any{"collections": s.engine.ListCollections()})
	})
	h.POST("/api/collections", func(_ context.Context, c *app.RequestContext) {
		var r struct {
			Title    string   `json:"title"`
			VideoIDs []string `json:"videoIds"`
		}
		if !bind(c, &r) {
			return
		}
		out, err := s.engine.CreateCollection(r.Title, r.VideoIDs)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusCreated, out)
	})
	h.POST("/api/comments/:id/replies", func(_ context.Context, c *app.RequestContext) {
		var r struct {
			Content string `json:"content"`
		}
		if !bind(c, &r) {
			return
		}
		out, err := s.engine.ReplyComment(c.Param("id"), r.Content)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusCreated, out)
	})
	h.POST("/agent/sessions", s.initSession)
	h.GET("/agent/sessions", s.sessions)
	h.POST("/agent/runs", s.startRun)
	h.GET("/agent/runs/:id/events", s.events)
	h.GET("/agent/runs/:id/stream", s.stream)
	h.POST("/agent/runs/:id/tool-results", s.toolResult)
	h.POST("/agent/runs/:id/confirm", s.confirm)
	h.POST("/agent/runs/:id/cancel", s.cancel)
	h.GET("/agent/audit", func(_ context.Context, c *app.RequestContext) {
		c.JSON(http.StatusOK, map[string]any{"entries": s.engine.Audits()})
	})
	h.Spin()
}

func (s *Server) stream(_ context.Context, c *app.RequestContext) {
	stream := sse.NewStream(c)
	defer func() { _ = c.Flush() }()
	cursor, _ := strconv.Atoi(string(c.QueryArgs().Peek("cursor")))
	deadline := time.Now().Add(55 * time.Second)
	for time.Now().Before(deadline) {
		events, next, err := s.engine.Events(c.Param("id"), cursor)
		if err != nil {
			_ = stream.Publish(&sse.Event{Event: "error", Data: []byte(`{"error":"RUN_NOT_FOUND"}`)})
			return
		}
		cursor = next
		for _, event := range events {
			data, _ := json.Marshal(event)
			log.Printf("[agent-sse] send run=%s sequence=%d type=%s call=%s", event.RunID, event.Sequence, event.Type, event.CallID)
			_ = stream.Publish(&sse.Event{Event: event.Type, Data: data, ID: strconv.Itoa(event.Sequence)})
			_ = c.Flush()
			if event.Type == "run_complete" || event.Type == "run_failed" || event.Type == "run_cancelled" {
				return
			}
		}
		time.Sleep(120 * time.Millisecond)
	}
}

type initRequest struct {
	CatalogHash string           `json:"catalogHash"`
	Manifests   []agent.Manifest `json:"manifests"`
}

func (s *Server) initSession(_ context.Context, c *app.RequestContext) {
	var r initRequest
	if !bind(c, &r) {
		return
	}
	id, err := s.engine.InitSession(r.CatalogHash, r.Manifests)
	if err != nil {
		fail(c, http.StatusForbidden, err)
		return
	}
	log.Printf("[agent-http] session_init session=%s catalog=%s", id, r.CatalogHash)
	c.JSON(http.StatusOK, map[string]any{"sessionId": id, "protocolVersion": agent.ProtocolVersion, "catalogHash": r.CatalogHash})
}

func (s *Server) sessions(_ context.Context, c *app.RequestContext) {
	c.JSON(http.StatusOK, map[string]any{"sessions": s.engine.Sessions()})
}

type startRequest struct {
	SessionID   string `json:"sessionId"`
	Input       string `json:"input"`
	TraceID     string `json:"traceId"`
	CatalogHash string `json:"catalogHash"`
}

func (s *Server) startRun(_ context.Context, c *app.RequestContext) {
	var r startRequest
	if !bind(c, &r) {
		return
	}
	if r.Input == "" {
		fail(c, http.StatusBadRequest, fmtError("input is required"))
		return
	}
	id, err := s.engine.StartRun(r.SessionID, r.Input, r.TraceID, r.CatalogHash)
	if err != nil {
		fail(c, http.StatusConflict, err)
		return
	}
	log.Printf("[agent-http] run_start run=%s session=%s trace=%s", id, r.SessionID, r.TraceID)
	c.JSON(http.StatusAccepted, map[string]any{"runId": id, "traceId": r.TraceID})
}
func (s *Server) events(_ context.Context, c *app.RequestContext) {
	after, _ := strconv.Atoi(string(c.QueryArgs().Peek("cursor")))
	events, cursor, err := s.engine.Events(c.Param("id"), after)
	if err != nil {
		fail(c, http.StatusNotFound, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"cursor": cursor, "events": events})
}
func (s *Server) toolResult(_ context.Context, c *app.RequestContext) {
	var r agent.ToolResult
	if !bind(c, &r) {
		return
	}
	if err := s.engine.SubmitToolResult(c.Param("id"), r); err != nil {
		fail(c, http.StatusConflict, err)
		return
	}
	log.Printf("[agent-http] tool_result_received run=%s call=%s ok=%t", c.Param("id"), r.CallID, r.OK)
	c.Status(consts.StatusNoContent)
}
func (s *Server) confirm(_ context.Context, c *app.RequestContext) {
	var r struct {
		Approved bool `json:"approved"`
	}
	if !bind(c, &r) {
		return
	}
	if err := s.engine.ConfirmWrite(c.Param("id"), r.Approved); err != nil {
		fail(c, http.StatusConflict, err)
		return
	}
	log.Printf("[agent-http] confirmation_received run=%s approved=%t", c.Param("id"), r.Approved)
	c.Status(consts.StatusNoContent)
}
func (s *Server) cancel(_ context.Context, c *app.RequestContext) {
	var r struct {
		Reason string `json:"reason"`
	}
	if !bind(c, &r) {
		return
	}
	if err := s.engine.Cancel(c.Param("id"), r.Reason); err != nil {
		fail(c, http.StatusNotFound, err)
		return
	}
	log.Printf("[agent-http] cancel_received run=%s reason=%s", c.Param("id"), r.Reason)
	c.Status(consts.StatusNoContent)
}
func bind(c *app.RequestContext, v any) bool {
	body, err := c.Body()
	if err != nil {
		fail(c, http.StatusBadRequest, err)
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		fail(c, http.StatusBadRequest, err)
		return false
	}
	return true
}
func fail(c *app.RequestContext, status int, err error) {
	c.JSON(status, map[string]string{"error": err.Error()})
}

type fmtError string

func (e fmtError) Error() string { return string(e) }
