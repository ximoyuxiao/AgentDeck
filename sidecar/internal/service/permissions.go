package service

import (
	"encoding/json"

	"agentdeck/sidecar/internal/domain"
)

func defaultMemberPermissions() domain.MemberPermissions {
	return domain.MemberPermissions{
		CanSendMessage: true,
		CanSendImages:  true,
		CanCallMembers: true,
		CanAsyncCall:   true,
		SandboxMode:    "workspace-write",
		ApprovalPolicy: "on-request",
		AllowedTools: []domain.AgentTool{
			domain.ToolCodex,
			domain.ToolClaudeCode,
			domain.ToolOpenCode,
		},
	}
}

func normalizeMemberPermissions(in domain.MemberPermissions) domain.MemberPermissions {
	out := in
	if out.SandboxMode != "read-only" && out.SandboxMode != "workspace-write" && out.SandboxMode != "danger-full-access" {
		out.SandboxMode = defaultMemberPermissions().SandboxMode
	}
	if out.ApprovalPolicy != "untrusted" && out.ApprovalPolicy != "on-request" && out.ApprovalPolicy != "never" {
		out.ApprovalPolicy = defaultMemberPermissions().ApprovalPolicy
	}
	if len(out.AllowedTools) == 0 {
		out.AllowedTools = defaultMemberPermissions().AllowedTools
	}
	out.AllowedTools = uniqueTools(out.AllowedTools)
	return out
}

func uniqueTools(in []domain.AgentTool) []domain.AgentTool {
	seen := map[domain.AgentTool]bool{}
	out := make([]domain.AgentTool, 0, len(in))
	for _, tool := range in {
		if tool == "" {
			continue
		}
		if seen[tool] {
			continue
		}
		seen[tool] = true
		out = append(out, tool)
	}
	return out
}

func encodeMemberPermissions(in domain.MemberPermissions) string {
	normalized := normalizeMemberPermissions(in)
	b, err := json.Marshal(normalized)
	if err != nil {
		fallback, _ := json.Marshal(defaultMemberPermissions())
		return string(fallback)
	}
	return string(b)
}

func decodeMemberPermissions(raw string) domain.MemberPermissions {
	if raw == "" {
		return defaultMemberPermissions()
	}
	out := defaultMemberPermissions()
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return defaultMemberPermissions()
	}
	return normalizeMemberPermissions(out)
}

func allowsTool(permissions domain.MemberPermissions, tool domain.AgentTool) bool {
	for _, item := range permissions.AllowedTools {
		if item == tool {
			return true
		}
	}
	return false
}
