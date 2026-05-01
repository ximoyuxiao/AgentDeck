package adapters

import (
	"context"
	"strings"
	"testing"

	"agentdeck/sidecar/internal/domain"
)

func TestCLIAdapterLifecycle(t *testing.T) {
	adapter := NewCLIToolAdapter(domain.ToolCodex, "definitely-not-installed-codex")

	availability, err := adapter.Probe(context.Background())
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if availability.Tool != domain.ToolCodex {
		t.Fatalf("unexpected tool: %s", availability.Tool)
	}

	sid, err := adapter.StartSession(context.Background(), StartContext{
		Tool:      domain.ToolCodex,
		ProjectID: "p1",
		Title:     "t",
	})
	if err != nil || sid == "" {
		t.Fatalf("start session failed: %v sid=%s", err, sid)
	}

	if err := adapter.ResumeSession(context.Background(), sid); err != nil {
		t.Fatalf("resume: %v", err)
	}

	reply, err := adapter.SendMessage(context.Background(), sid, SendInput{
		Content:    "hello",
		Model:      "gpt-5.4",
		ImagePaths: []string{"a.png", "b.png"},
	})
	if err != nil || reply.Content == "" {
		t.Fatalf("send: %v reply=%+v", err, reply)
	}

	history, err := adapter.PullHistory(context.Background(), sid)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if history != nil {
		t.Fatalf("expected nil history placeholder")
	}
}

func TestParseCodexJSONL(t *testing.T) {
	input := strings.Join([]string{
		`{"type":"thread.started","thread_id":"thread-123"}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"first"}}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"second"}}`,
	}, "\n")

	threadID, content, usage, err := parseCodexJSONL(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if threadID != "thread-123" {
		t.Fatalf("unexpected thread id: %q", threadID)
	}
	if content != "second" {
		t.Fatalf("unexpected content: %q", content)
	}
	if usage != nil {
		t.Fatalf("expected nil usage, got %+v", usage)
	}
}
