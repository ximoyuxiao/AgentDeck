package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentdeck/sidecar/internal/domain"
)

func TestImportStartAndStatusLocal(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	job, err := svcs.Projects.ImportStart(ctx, ImportProjectInput{
		Name:          "ImportedLocal",
		SourceType:    domain.ProjectSourceLocal,
		SourceURI:     "",
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("import start: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		current, statusErr := svcs.Projects.ImportStatus(ctx, job.ID)
		if statusErr != nil {
			t.Fatalf("import status: %v", statusErr)
		}
		if current.Status == domain.ImportJobSucceeded {
			if current.ResultProjectID == nil || *current.ResultProjectID == "" {
				t.Fatalf("result_project_id not set")
			}
			project, getErr := svcs.Projects.GetByID(ctx, *current.ResultProjectID)
			if getErr != nil {
				t.Fatalf("get imported project: %v", getErr)
			}
			if project.Name != "ImportedLocal" {
				t.Fatalf("unexpected project name: %s", project.Name)
			}
			return
		}
		if current.Status == domain.ImportJobFailed {
			t.Fatalf("import failed unexpectedly: code=%v message=%v", current.ErrorCode, current.ErrorMessage)
		}
		if time.Now().After(deadline) {
			t.Fatalf("import status timeout")
		}
		time.Sleep(120 * time.Millisecond)
	}
}

func TestImportLocalReusesExistingProjectByWorkspacePath(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	existing, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "Existing",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create existing project: %v", err)
	}
	if _, err := svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: existing.ID,
		Tool:      domain.ToolCodex,
		Title:     "already-there",
	}); err != nil {
		t.Fatalf("open session on existing project: %v", err)
	}

	job, err := svcs.Projects.ImportStart(ctx, ImportProjectInput{
		Name:          "ImportedName",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("import start: %v", err)
	}
	current := waitImportJobFinished(t, svcs, job.ID)
	if current.ResultProjectID == nil || *current.ResultProjectID == "" {
		t.Fatalf("missing result_project_id")
	}
	if *current.ResultProjectID != existing.ID {
		t.Fatalf("expected import to reuse project %s, got %s", existing.ID, *current.ResultProjectID)
	}

	sessions, err := svcs.Projects.ListSessions(ctx, existing.ID)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(sessions) == 0 {
		t.Fatalf("expected existing sessions to remain visible after re-import")
	}
}

func TestListSessionsAutoImportsCodexHistoryByWorkspace(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	workspace := filepath.Join(t.TempDir(), "AgentViewer")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "ImportedFromCodex",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	sessionsRoot := filepath.Join(home, ".codex", "sessions", "2026", "04", "23")
	if err := os.MkdirAll(sessionsRoot, 0o755); err != nil {
		t.Fatalf("mkdir codex sessions root: %v", err)
	}

	externalID := "test-codex-session-001"
	filePath := filepath.Join(sessionsRoot, "rollout-test-codex.jsonl")
	lines := []map[string]any{
		{
			"timestamp": "2026-04-23T12:00:00Z",
			"type":      "session_meta",
			"payload": map[string]any{
				"id":        externalID,
				"timestamp": "2026-04-23T12:00:00Z",
				"cwd":       workspace,
			},
		},
		{
			"timestamp": "2026-04-23T12:01:00Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "user_message",
				"message": "请帮我修复导入问题",
			},
		},
		{
			"timestamp": "2026-04-23T12:01:30Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "agent_message",
				"message": "好的，我先定位导入链路。",
			},
		},
	}
	var builder strings.Builder
	for _, line := range lines {
		raw, marshalErr := json.Marshal(line)
		if marshalErr != nil {
			t.Fatalf("marshal line: %v", marshalErr)
		}
		builder.Write(raw)
		builder.WriteString("\n")
	}
	if err := os.WriteFile(filePath, []byte(builder.String()), 0o644); err != nil {
		t.Fatalf("write codex jsonl: %v", err)
	}

	listed, err := svcs.Projects.ListSessions(ctx, project.ID)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 imported codex session, got %d", len(listed))
	}
	if listed[0].Tool != domain.ToolCodex {
		t.Fatalf("expected tool codex, got %s", listed[0].Tool)
	}
	if listed[0].ExternalSessionID != externalID {
		t.Fatalf("unexpected external_session_id: %s", listed[0].ExternalSessionID)
	}
	var messageRows int
	if err := svcs.Projects.DB.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM messages WHERE session_id = ?`, listed[0].ID).Scan(&messageRows); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if messageRows != 0 {
		t.Fatalf("expected imported external session to avoid local message duplication, got %d rows", messageRows)
	}

	listedAgain, err := svcs.Projects.ListSessions(ctx, project.ID)
	if err != nil {
		t.Fatalf("list sessions again: %v", err)
	}
	if len(listedAgain) != 1 {
		t.Fatalf("expected no duplicate imported sessions, got %d", len(listedAgain))
	}

	history, err := svcs.Sessions.History(ctx, listed[0].ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("expected 2 imported messages, got %d", len(history))
	}
	if history[0].SenderType != domain.SenderUser {
		t.Fatalf("expected first message sender user, got %s", history[0].SenderType)
	}
	if history[1].SenderType != domain.SenderAssistant {
		t.Fatalf("expected second message sender assistant, got %s", history[1].SenderType)
	}
}

func TestImportedCodexSessionRenamePersistsAfterResync(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	workspace := filepath.Join(t.TempDir(), "AgentViewer")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "RenameCheck",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	sessionsRoot := filepath.Join(home, ".codex", "sessions", "2026", "04", "23")
	if err := os.MkdirAll(sessionsRoot, 0o755); err != nil {
		t.Fatalf("mkdir codex sessions root: %v", err)
	}

	externalID := "test-codex-session-rename"
	filePath := filepath.Join(sessionsRoot, "rollout-test-codex-rename.jsonl")
	lines := []map[string]any{
		{
			"timestamp": "2026-04-23T12:00:00Z",
			"type":      "session_meta",
			"payload": map[string]any{
				"id":        externalID,
				"timestamp": "2026-04-23T12:00:00Z",
				"cwd":       workspace,
			},
		},
		{
			"timestamp": "2026-04-23T12:01:00Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "user_message",
				"message": "原始标题来源",
			},
		},
	}
	var builder strings.Builder
	for _, line := range lines {
		raw, marshalErr := json.Marshal(line)
		if marshalErr != nil {
			t.Fatalf("marshal line: %v", marshalErr)
		}
		builder.Write(raw)
		builder.WriteString("\n")
	}
	if err := os.WriteFile(filePath, []byte(builder.String()), 0o644); err != nil {
		t.Fatalf("write codex jsonl: %v", err)
	}

	listed, err := svcs.Projects.ListSessions(ctx, project.ID)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 imported session, got %d", len(listed))
	}

	renamed, err := svcs.Sessions.Rename(ctx, listed[0].ID, RenameSessionInput{
		Title: "我手动改的标题",
	})
	if err != nil {
		t.Fatalf("rename session: %v", err)
	}
	if renamed.Title != "我手动改的标题" {
		t.Fatalf("expected renamed title, got %s", renamed.Title)
	}

	listedAgain, err := svcs.Projects.ListSessions(ctx, project.ID)
	if err != nil {
		t.Fatalf("list sessions again: %v", err)
	}
	if len(listedAgain) != 1 {
		t.Fatalf("expected 1 session after resync, got %d", len(listedAgain))
	}
	if listedAgain[0].Title != "我手动改的标题" {
		t.Fatalf("expected renamed title to persist, got %s", listedAgain[0].Title)
	}
}

func TestCodexHistoryIncludesToolLifecycleMessages(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	workspace := filepath.Join(t.TempDir(), "AgentViewer")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "ToolEvents",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	sessionsRoot := filepath.Join(home, ".codex", "sessions", "2026", "04", "24")
	if err := os.MkdirAll(sessionsRoot, 0o755); err != nil {
		t.Fatalf("mkdir codex sessions root: %v", err)
	}

	externalID := "test-codex-tool-events"
	filePath := filepath.Join(sessionsRoot, "rollout-test-codex-tool-events.jsonl")
	lines := []map[string]any{
		{
			"timestamp": "2026-04-24T10:00:00Z",
			"type":      "session_meta",
			"payload": map[string]any{
				"id":        externalID,
				"timestamp": "2026-04-24T10:00:00Z",
				"cwd":       workspace,
			},
		},
		{
			"timestamp": "2026-04-24T10:00:10Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "user_message",
				"message": "please fix import",
			},
		},
		{
			"timestamp": "2026-04-24T10:00:20Z",
			"type":      "response_item",
			"payload": map[string]any{
				"type":      "function_call",
				"name":      "shell_command",
				"arguments": "{\"command\":\"npm run lint\"}",
			},
		},
		{
			"timestamp": "2026-04-24T10:00:30Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "patch_apply_end",
				"success": true,
				"changes": map[string]any{
					filepath.ToSlash(filepath.Join(workspace, "src", "app.tsx")): map[string]any{
						"type": "update",
					},
				},
			},
		},
		{
			"timestamp": "2026-04-24T10:00:40Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "agent_message",
				"message": "done",
			},
		},
	}
	var builder strings.Builder
	for _, line := range lines {
		raw, marshalErr := json.Marshal(line)
		if marshalErr != nil {
			t.Fatalf("marshal line: %v", marshalErr)
		}
		builder.Write(raw)
		builder.WriteString("\n")
	}
	if err := os.WriteFile(filePath, []byte(builder.String()), 0o644); err != nil {
		t.Fatalf("write codex jsonl: %v", err)
	}

	listed, err := svcs.Projects.ListSessions(ctx, project.ID)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 imported session, got %d", len(listed))
	}
	history, err := svcs.Sessions.History(ctx, listed[0].ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 4 {
		t.Fatalf("expected 4 messages including tool events, got %d", len(history))
	}
	if history[1].SenderType != domain.SenderSystem || !strings.Contains(history[1].Content, "Running command") {
		t.Fatalf("expected Running command system message, got sender=%s content=%s", history[1].SenderType, history[1].Content)
	}
	if history[2].SenderType != domain.SenderSystem || history[2].Content != "Edited 1 file" {
		t.Fatalf("expected Edited 1 file system message, got sender=%s content=%s", history[2].SenderType, history[2].Content)
	}
}

func TestCodexHistoryKeepsLatestMessagesWindow(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	workspace := filepath.Join(t.TempDir(), "AgentViewer")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "TailHistory",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	sessionsRoot := filepath.Join(home, ".codex", "sessions", "2026", "04", "23")
	if err := os.MkdirAll(sessionsRoot, 0o755); err != nil {
		t.Fatalf("mkdir codex sessions root: %v", err)
	}

	externalID := "test-codex-tail-window"
	filePath := filepath.Join(sessionsRoot, "rollout-test-codex-tail.jsonl")
	lines := make([]map[string]any, 0, codexImportedMessageLimit+32)
	lines = append(lines, map[string]any{
		"timestamp": "2026-04-23T12:00:00Z",
		"type":      "session_meta",
		"payload": map[string]any{
			"id":        externalID,
			"timestamp": "2026-04-23T12:00:00Z",
			"cwd":       workspace,
		},
	})
	totalMessages := codexImportedMessageLimit + 20
	for i := 1; i <= totalMessages; i++ {
		lines = append(lines, map[string]any{
			"timestamp": fmt.Sprintf("2026-04-23T12:%02d:%02dZ", (i/60)%60, i%60),
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "user_message",
				"message": fmt.Sprintf("msg-%03d", i),
			},
		})
	}

	var builder strings.Builder
	for _, line := range lines {
		raw, marshalErr := json.Marshal(line)
		if marshalErr != nil {
			t.Fatalf("marshal line: %v", marshalErr)
		}
		builder.Write(raw)
		builder.WriteString("\n")
	}
	if err := os.WriteFile(filePath, []byte(builder.String()), 0o644); err != nil {
		t.Fatalf("write codex jsonl: %v", err)
	}

	listed, err := svcs.Projects.ListSessions(ctx, project.ID)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 imported codex session, got %d", len(listed))
	}

	history, err := svcs.Sessions.History(ctx, listed[0].ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != codexImportedMessageLimit {
		t.Fatalf("expected %d messages, got %d", codexImportedMessageLimit, len(history))
	}
	if history[0].Content != "msg-021" {
		t.Fatalf("expected first kept message msg-021, got %s", history[0].Content)
	}
	if history[len(history)-1].Content != "msg-620" {
		t.Fatalf("expected last kept message msg-620, got %s", history[len(history)-1].Content)
	}
}

func TestHistoryPrefersExternalWhenExternalIsNewer(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	workspace := filepath.Join(t.TempDir(), "AgentViewer")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "ExternalNewer",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	sessionsRoot := filepath.Join(home, ".codex", "sessions", "2026", "04", "23")
	if err := os.MkdirAll(sessionsRoot, 0o755); err != nil {
		t.Fatalf("mkdir codex sessions root: %v", err)
	}

	externalID := "test-codex-newer-external"
	filePath := filepath.Join(sessionsRoot, "rollout-test-codex-newer.jsonl")
	lines := []map[string]any{
		{
			"timestamp": "2026-04-23T12:00:00Z",
			"type":      "session_meta",
			"payload": map[string]any{
				"id":        externalID,
				"timestamp": "2026-04-23T12:00:00Z",
				"cwd":       workspace,
			},
		},
		{
			"timestamp": "2026-04-23T12:01:00Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "user_message",
				"message": "external-user",
			},
		},
		{
			"timestamp": "2026-04-23T12:02:00Z",
			"type":      "event_msg",
			"payload": map[string]any{
				"type":    "agent_message",
				"message": "external-assistant",
			},
		},
	}
	var builder strings.Builder
	for _, line := range lines {
		raw, marshalErr := json.Marshal(line)
		if marshalErr != nil {
			t.Fatalf("marshal line: %v", marshalErr)
		}
		builder.Write(raw)
		builder.WriteString("\n")
	}
	if err := os.WriteFile(filePath, []byte(builder.String()), 0o644); err != nil {
		t.Fatalf("write codex jsonl: %v", err)
	}

	listed, err := svcs.Projects.ListSessions(ctx, project.ID)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 imported codex session, got %d", len(listed))
	}

	_, err = svcs.Projects.DB.ExecContext(ctx, `
		INSERT INTO messages(id, session_id, sender_type, content, metadata_json, created_at)
		VALUES(?,?,?,?,?,?)`,
		"local-older-message",
		listed[0].ID,
		domain.SenderAssistant,
		"local-stale",
		"{}",
		"2026-04-23T11:59:00Z",
	)
	if err != nil {
		t.Fatalf("insert local message: %v", err)
	}

	history, err := svcs.Sessions.History(ctx, listed[0].ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("expected external history (2 rows), got %d", len(history))
	}
	if history[len(history)-1].Content != "external-assistant" {
		t.Fatalf("expected latest external assistant message, got %s", history[len(history)-1].Content)
	}
}

func waitImportJobFinished(t *testing.T, svcs *Services, jobID string) domain.ImportJob {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	for {
		current, err := svcs.Projects.ImportStatus(ctx, jobID)
		if err != nil {
			t.Fatalf("import status: %v", err)
		}
		switch current.Status {
		case domain.ImportJobSucceeded:
			return current
		case domain.ImportJobFailed:
			t.Fatalf("import failed: code=%v message=%v", current.ErrorCode, current.ErrorMessage)
		}
		if time.Now().After(deadline) {
			t.Fatalf("import status timeout for job=%s", jobID)
		}
		time.Sleep(120 * time.Millisecond)
	}
}

func TestRecordSessionChangesFromSnapshots(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	workspace := filepath.Join(t.TempDir(), "diff-workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "DiffProject",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	session, err := svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: project.ID,
		Tool:      domain.ToolCodex,
		Title:     "diff-session",
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	beforeSnapshot, err := svcs.Diffs.CaptureSnapshot(ctx, project.ID, &session.ID, domain.ChangeScopeSession, "before")
	if err != nil {
		t.Fatalf("capture before snapshot: %v", err)
	}

	targetFile := filepath.Join(workspace, "hello.txt")
	if err := os.WriteFile(targetFile, []byte("hello\nagent\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	afterSnapshot, err := svcs.Diffs.CaptureSnapshot(ctx, project.ID, &session.ID, domain.ChangeScopeSession, "after")
	if err != nil {
		t.Fatalf("capture after snapshot: %v", err)
	}

	if err := svcs.Diffs.RecordSessionChangesFromSnapshots(
		ctx,
		project.ID,
		session.ID,
		beforeSnapshot,
		afterSnapshot,
		domain.ChangeSourceAgent,
	); err != nil {
		t.Fatalf("record changes: %v", err)
	}

	files, err := svcs.Diffs.ListSessionFiles(ctx, session.ID)
	if err != nil {
		t.Fatalf("list session files: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("expected at least one changed file")
	}
	if files[0].Path != "hello.txt" {
		t.Fatalf("unexpected first changed file: %s", files[0].Path)
	}

	detail, err := svcs.Diffs.GetSessionFileDetail(ctx, session.ID, "hello.txt")
	if err != nil {
		t.Fatalf("get detail: %v", err)
	}
	if detail.ChangeType != "A" {
		t.Fatalf("expected change type A, got %s", detail.ChangeType)
	}
	if detail.Patch == "" {
		t.Fatalf("expected non-empty patch")
	}
}

func TestListProjectFilesIncludesLiveWorkspaceChanges(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	workspace := filepath.Join(t.TempDir(), "live-project-diff")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "LiveProjectDiff",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	targetFile := filepath.Join(workspace, "notes.txt")
	if err := os.WriteFile(targetFile, []byte("before\n"), 0o644); err != nil {
		t.Fatalf("write baseline file: %v", err)
	}
	if _, err := svcs.Diffs.CaptureSnapshot(ctx, project.ID, nil, domain.ChangeScopeProject, "baseline"); err != nil {
		t.Fatalf("capture baseline snapshot: %v", err)
	}
	if err := os.WriteFile(targetFile, []byte("before\nafter\n"), 0o644); err != nil {
		t.Fatalf("write changed file: %v", err)
	}

	files, err := svcs.Diffs.ListProjectFiles(ctx, project.ID)
	if err != nil {
		t.Fatalf("list project files: %v", err)
	}
	var found bool
	for _, file := range files {
		if file.Path == "notes.txt" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected notes.txt in project diff list")
	}

	detail, err := svcs.Diffs.GetProjectFileDetail(ctx, project.ID, "notes.txt")
	if err != nil {
		t.Fatalf("get project file detail: %v", err)
	}
	if strings.TrimSpace(detail.Patch) == "" {
		t.Fatalf("expected non-empty live project patch")
	}
}

func TestListSessionFilesFallsBackToLiveWorkspaceChanges(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	workspace := filepath.Join(t.TempDir(), "live-session-diff")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "LiveSessionDiff",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	session, err := svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: project.ID,
		Tool:      domain.ToolCodex,
		Title:     "session-live",
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	targetFile := filepath.Join(workspace, "todo.md")
	if err := os.WriteFile(targetFile, []byte("line1\n"), 0o644); err != nil {
		t.Fatalf("write baseline file: %v", err)
	}
	if _, err := svcs.Diffs.CaptureSnapshot(ctx, project.ID, &session.ID, domain.ChangeScopeSession, "baseline"); err != nil {
		t.Fatalf("capture baseline snapshot: %v", err)
	}
	if err := os.WriteFile(targetFile, []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatalf("write changed file: %v", err)
	}

	files, err := svcs.Diffs.ListSessionFiles(ctx, session.ID)
	if err != nil {
		t.Fatalf("list session files: %v", err)
	}
	var found bool
	for _, file := range files {
		if file.Path == "todo.md" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected todo.md in session diff list")
	}

	detail, err := svcs.Diffs.GetSessionFileDetail(ctx, session.ID, "todo.md")
	if err != nil {
		t.Fatalf("get session file detail: %v", err)
	}
	if strings.TrimSpace(detail.Patch) == "" {
		t.Fatalf("expected non-empty live session patch")
	}
}

func TestListProjectFilesFallbackWithoutSnapshotUsesCreateTimeCutoff(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	workspace := filepath.Join(t.TempDir(), "live-project-cutoff")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "ProjectCutoff",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	if err := os.WriteFile(filepath.Join(workspace, "fresh.txt"), []byte("new content\n"), 0o644); err != nil {
		t.Fatalf("write changed file: %v", err)
	}

	files, err := svcs.Diffs.ListProjectFiles(ctx, project.ID)
	if err != nil {
		t.Fatalf("list project files: %v", err)
	}
	var found bool
	for _, file := range files {
		if file.Path == "fresh.txt" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected fresh.txt in fallback project diff list")
	}
}
