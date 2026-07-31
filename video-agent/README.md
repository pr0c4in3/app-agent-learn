# Video Agent Demo

这是一个独立的最小演示：模型 Tool Calling 在服务端运行，业务 Tool 在服务端执行；`video.open` 和 `comment.prefill` 只通过 Catalog 协商后下发给 Web Host，并等待 `tool_result` 回传。

```zsh
source .env
go run ./demo/video-agent/cmd/server
```

打开 `http://127.0.0.1:8090`。模型端点必须支持 OpenAI 兼容的 function/tool calling。Demo 的视频、评论、会话、Run 和审计均为进程内数据，重启即清空。

评论写入始终需要 Agent 先下发 `comment.prefill`，再由用户点击确认；浏览器没有绕过该流程的直接写评论接口。
