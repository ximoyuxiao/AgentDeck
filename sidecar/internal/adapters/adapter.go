package adapters

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/domain"
)

type Availability struct {
	Tool      domain.AgentTool `json:"tool"`
	Available bool             `json:"available"`
	Binary    string           `json:"binary"`
}

type AdapterReply struct {
	Content           string      `json:"content"`
	ExternalSessionID string      `json:"external_session_id"`
	Usage             *TokenUsage `json:"usage,omitempty"`
}

type TokenUsage struct {
	InputTokens       int `json:"input_tokens"`
	CachedInputTokens int `json:"cached_input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	TotalTokens       int `json:"total_tokens"`
}

type AdapterMessage struct {
	Role    domain.SenderType `json:"role"`
	Content string            `json:"content"`
}

type StartContext struct {
	Tool      domain.AgentTool
	ProjectID string
	TeamID    *string
	MemberID  *string
	Title     string
}

type SendInput struct {
	Content        string
	Model          string
	ImagePaths     []string
	WorkspacePath  string
	SandboxMode    string
	ApprovalPolicy string
}

type Adapter interface {
	Probe(ctx context.Context) (Availability, error)
	StartSession(ctx context.Context, start StartContext) (string, error)
	ResumeSession(ctx context.Context, externalSessionID string) error
	SendMessage(ctx context.Context, externalSessionID string, input SendInput) (AdapterReply, error)
	PullHistory(ctx context.Context, externalSessionID string) ([]AdapterMessage, error)
}

type CLIToolAdapter struct {
	Tool   domain.AgentTool
	Binary string
}

func NewCLIToolAdapter(tool domain.AgentTool, binary string) *CLIToolAdapter {
	return &CLIToolAdapter{Tool: tool, Binary: binary}
}

func (a *CLIToolAdapter) Probe(_ context.Context) (Availability, error) {
	path, err := exec.LookPath(a.Binary)
	if err != nil {
		return Availability{Tool: a.Tool, Available: false, Binary: a.Binary}, nil
	}
	return Availability{Tool: a.Tool, Available: true, Binary: path}, nil
}

func (a *CLIToolAdapter) StartSession(_ context.Context, start StartContext) (string, error) {
	return fmt.Sprintf("%s-%s", start.Tool, uuid.NewString()), nil
}

func (a *CLIToolAdapter) ResumeSession(_ context.Context, _ string) error {
	return nil
}

func (a *CLIToolAdapter) SendMessage(_ context.Context, externalSessionID string, input SendInput) (AdapterReply, error) {
	trimmed := strings.TrimSpace(input.Content)
	if trimmed == "" {
		return AdapterReply{
			Content:           "输入为空，未发送给工具。",
			ExternalSessionID: externalSessionID,
		}, nil
	}

	probe, _ := a.Probe(context.Background())
	if !probe.Available {
		modelText := ""
		if model := strings.TrimSpace(input.Model); model != "" {
			modelText = fmt.Sprintf("\n模型: %s", model)
		}
		imageText := ""
		if len(input.ImagePaths) > 0 {
			imageText = fmt.Sprintf("\n图片: %d 张", len(input.ImagePaths))
		}

		return AdapterReply{
			Content: fmt.Sprintf(
				"[%s] 未检测到本地 CLI（二进制: %s），当前返回模拟回复。会话: %s%s%s\n\n需求已记录：%s",
				a.Tool,
				a.Binary,
				externalSessionID,
				modelText,
				imageText,
				trimmed,
			),
			ExternalSessionID: externalSessionID,
		}, nil
	}

	return AdapterReply{
		Content:           fmt.Sprintf("[%s] 会话 %s 已接收：%s", a.Tool, externalSessionID, trimmed),
		ExternalSessionID: externalSessionID,
	}, nil
}

func (a *CLIToolAdapter) PullHistory(_ context.Context, _ string) ([]AdapterMessage, error) {
	return nil, nil
}

type Registry struct {
	adapters map[domain.AgentTool]Adapter
}

func NewRegistry() *Registry {
	return &Registry{
		adapters: map[domain.AgentTool]Adapter{
			domain.ToolCodex:      NewCodexExecAdapter(),
			domain.ToolClaudeCode: NewCLIToolAdapter(domain.ToolClaudeCode, "claude"),
			domain.ToolOpenCode:   NewCLIToolAdapter(domain.ToolOpenCode, "opencode"),
		},
	}
}

func (r *Registry) Get(tool domain.AgentTool) (Adapter, error) {
	adapter, ok := r.adapters[tool]
	if !ok {
		return nil, fmt.Errorf("unsupported tool: %s", tool)
	}
	return adapter, nil
}

func (r *Registry) Set(tool domain.AgentTool, adapter Adapter) {
	if r.adapters == nil {
		r.adapters = make(map[domain.AgentTool]Adapter)
	}
	r.adapters[tool] = adapter
}
