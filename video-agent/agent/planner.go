package agent

import (
	"context"
	"fmt"
	"os"

	"github.com/cloudwego/eino-examples/quickstart/chatwitheino/chatmodel"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

type Planner interface {
	Generate(context.Context, []*schema.Message, []*schema.ToolInfo) (*schema.Message, error)
}

type EinoPlanner struct{ model model.ToolCallingChatModel }

func NewEinoPlanner(ctx context.Context) (*EinoPlanner, error) {
	if os.Getenv("OPENAI_API_KEY") == "" || os.Getenv("OPENAI_MODEL") == "" {
		return nil, fmt.Errorf("OPENAI_API_KEY and OPENAI_MODEL are required")
	}
	m, err := chatmodel.NewModel[*schema.Message](ctx)
	if err != nil {
		return nil, err
	}
	toolModel, ok := m.(model.ToolCallingChatModel)
	if !ok {
		return nil, fmt.Errorf("configured model does not support tool calling")
	}
	return &EinoPlanner{model: toolModel}, nil
}
func (p *EinoPlanner) Generate(ctx context.Context, messages []*schema.Message, tools []*schema.ToolInfo) (*schema.Message, error) {
	m, err := p.model.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return m.Generate(ctx, messages)
}

type listVideosInput struct{}
type listCommentsInput struct {
	VideoID string `json:"videoId" jsonschema:"description=Video id to inspect,required"`
}
type createCommentInput struct {
	VideoID string `json:"videoId" jsonschema:"description=Video id,required"`
	Content string `json:"content" jsonschema:"description=Comment text,required"`
}
type openVideoInput struct {
	VideoID string `json:"videoId" jsonschema:"description=Video id to open in the web app,required"`
}
type prefillInput struct {
	VideoID string `json:"videoId" jsonschema:"description=Video id,required"`
	Content string `json:"content" jsonschema:"description=Draft comment text,required"`
}
type weeklyInput struct {
	LikeMin int `json:"likeMin" jsonschema:"description=Minimum like count,required"`
}
type collectionInput struct {
	Title    string   `json:"title" jsonschema:"description=Collection title,required"`
	VideoIDs []string `json:"videoIds" jsonschema:"description=Video ids,required"`
}
type replyInput struct {
	CommentID string `json:"commentId" jsonschema:"description=Comment id,required"`
	Content   string `json:"content" jsonschema:"description=Reply text,required"`
}

// ToolInfos are Eino schemas. Function names use underscores because OpenAI's
// compatible function-name grammar does not accept dots; logical catalog names
// remain video.open and comment.prefill in the cross-device protocol.
func ToolInfos() ([]*schema.ToolInfo, error) {
	defs := []struct {
		name, desc string
		make       func() (*schema.ToolInfo, error)
	}{
		{"frontend_video_open", "Ask the registered web host to open and highlight a video.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[openVideoInput]("frontend_video_open", "Open video on host")
		}},
		{"frontend_comment_prefill", "Ask the registered web host to fill a comment draft. Never publishes it.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[prefillInput]("frontend_comment_prefill", "Prefill a user-visible draft only; it never publishes a comment or reply")
		}},
		{"frontend_comment_list", "Ask the registered web host to return comment IDs, authors, and content for one video. Must be called before replying to a comment.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[listCommentsInput]("frontend_comment_list", "List comments and their content through the web host")
		}},
		{"frontend_comment_publish", "Ask the registered web host to publish the already visible comment draft. Requires explicit user confirmation.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[prefillInput]("frontend_comment_publish", "Publish the prepared comment draft after explicit confirmation")
		}},
		{"frontend_video_list_mine", "Ask the web host to list the current user's videos. The agent cannot query business data directly.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[listVideosInput]("frontend_video_list_mine", "List videos through web host")
		}},
		{"frontend_video_analyze_weekly", "Ask the web host to analyze this week's videos by likes and playback metrics.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[weeklyInput]("frontend_video_analyze_weekly", "Analyze weekly videos through web host")
		}},
		{"frontend_collection_preview", "Ask the web host to preview a collection plan. This never creates a collection.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[collectionInput]("frontend_collection_preview", "Preview collection through web host")
		}},
		{"frontend_collection_create", "Ask the web host to create the already previewed collection, only after explicit user confirmation.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[collectionInput]("frontend_collection_create", "Create approved collection through web host")
		}},
		{"frontend_comment_reply", "Ask the web host to reply to one comment, only after explicit user confirmation.", func() (*schema.ToolInfo, error) {
			return utils.GoStruct2ToolInfo[replyInput]("frontend_comment_reply", "Reply to an inspected comment after explicit confirmation; success exists only when this tool returns ok=true")
		}},
	}
	out := make([]*schema.ToolInfo, 0, len(defs))
	for _, d := range defs {
		info, err := d.make()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.name, err)
		}
		out = append(out, info)
	}
	return out, nil
}
