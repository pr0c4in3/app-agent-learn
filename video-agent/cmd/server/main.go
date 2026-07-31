package main

import (
	"context"
	"log"
	"os"

	videoagent "github.com/cloudwego/eino-examples/quickstart/chatwitheino/demo/video-agent"
	"github.com/cloudwego/eino-examples/quickstart/chatwitheino/demo/video-agent/agent"
	"github.com/cloudwego/eino-examples/quickstart/chatwitheino/demo/video-agent/business"
)

func main() {
	planner, err := agent.NewEinoPlanner(context.Background())
	if err != nil {
		log.Fatalf("video-agent model configuration: %v", err)
	}
	engine, err := agent.New(planner, business.NewService())
	if err != nil {
		log.Fatalf("video-agent initialization: %v", err)
	}
	host := os.Getenv("VIDEO_AGENT_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := os.Getenv("VIDEO_AGENT_PORT")
	if port == "" {
		port = "8090"
	}
	log.Printf("Video Agent demo: http://%s:%s", host, port)
	videoagent.NewServer(engine, host, port).Spin()
}
