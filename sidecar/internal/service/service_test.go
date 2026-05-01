package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentdeck/sidecar/internal/adapters"
	"agentdeck/sidecar/internal/db"
	"agentdeck/sidecar/internal/domain"
)

func setupServices(t *testing.T) *Services {
	t.Helper()
	temp := t.TempDir()
	store, err := db.Open(filepath.Join(temp, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	registry := adapters.NewRegistry()
	registry.Set(domain.ToolCodex, adapters.NewCLIToolAdapter(domain.ToolCodex, "definitely-not-installed-codex"))
	return NewServices(store, registry)
}

func TestProjectCRUDAndRelations(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P1",
		SourceType:    domain.ProjectSourceLocal,
		SourceURI:     "",
		WorkspacePath: "E:/workspace/p1",
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	_, err = svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID:   project.ID,
		Name:        "T1",
		Description: "core",
	})
	if err != nil {
		t.Fatalf("create team: %v", err)
	}

	projects, err := svcs.Projects.List(ctx)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	if len(projects) != 1 {
		t.Fatalf("expected 1 project, got %d", len(projects))
	}

	teams, err := svcs.Projects.ListTeams(ctx, project.ID)
	if err != nil {
		t.Fatalf("list teams: %v", err)
	}
	if len(teams) != 1 {
		t.Fatalf("expected 1 team, got %d", len(teams))
	}
}

func TestTeamForkNoSessionsCopiedCrossProject(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	sourceProject, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "Source",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/source",
	})
	targetProject, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "Target",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/target",
	})

	sourceTeam, err := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: sourceProject.ID,
		Name:      "SourceTeam",
	})
	if err != nil {
		t.Fatalf("create source team: %v", err)
	}
	_, err = svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      sourceTeam.ID,
		Name:        "Alice",
		RoleName:    "Architect",
		RolePrompt:  "design",
		DefaultTool: domain.ToolCodex,
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}

	_, err = svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: sourceProject.ID,
		TeamID:    &sourceTeam.ID,
		Tool:      domain.ToolCodex,
		Title:     "S",
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	forked, err := svcs.Teams.Fork(ctx, sourceTeam.ID, ForkTeamInput{
		TargetProjectID: targetProject.ID,
		Name:            "ForkedTeam",
	})
	if err != nil {
		t.Fatalf("fork team: %v", err)
	}
	if forked.ProjectID != targetProject.ID {
		t.Fatalf("expected target project id %s, got %s", targetProject.ID, forked.ProjectID)
	}

	forkMembers, err := svcs.Teams.ListMembers(ctx, forked.ID)
	if err != nil {
		t.Fatalf("list fork members: %v", err)
	}
	if len(forkMembers) != 1 {
		t.Fatalf("expected 1 fork member, got %d", len(forkMembers))
	}

	targetSessions, err := svcs.Projects.ListSessions(ctx, targetProject.ID)
	if err != nil {
		t.Fatalf("list target sessions: %v", err)
	}
	if len(targetSessions) != 0 {
		t.Fatalf("expected no copied session, got %d", len(targetSessions))
	}
}

func TestProjectDeleteHidesProjectOnly(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "DeleteTarget",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/delete-target",
	})
	team, _ := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: project.ID,
		Name:      "Team",
	})
	member, err := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "Worker",
		RoleName:    "Role",
		RolePrompt:  "do work",
		DefaultTool: domain.ToolCodex,
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	if member.PrimarySessionID == nil || *member.PrimarySessionID == "" {
		t.Fatalf("expected primary session created")
	}
	if _, err := svcs.Sessions.SendMessage(ctx, *member.PrimarySessionID, SendMessageInput{
		Content: "hello",
	}); err != nil {
		t.Fatalf("send message: %v", err)
	}

	if err := svcs.Projects.Delete(ctx, project.ID); err != nil {
		t.Fatalf("delete project: %v", err)
	}

	projects, err := svcs.Projects.List(ctx)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	if len(projects) != 0 {
		t.Fatalf("expected no projects after delete, got %d", len(projects))
	}

	var sessionsCount, membersCount, teamsCount, messagesCount int
	_ = svcs.Sessions.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM sessions`).Scan(&sessionsCount)
	_ = svcs.Sessions.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM members`).Scan(&membersCount)
	_ = svcs.Sessions.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM teams`).Scan(&teamsCount)
	_ = svcs.Sessions.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM messages`).Scan(&messagesCount)

	if sessionsCount == 0 || membersCount == 0 || teamsCount == 0 || messagesCount == 0 {
		t.Fatalf("expected project delete to hide only and keep data, got sessions=%d members=%d teams=%d messages=%d",
			sessionsCount, membersCount, teamsCount, messagesCount)
	}

	if _, err := svcs.Projects.GetByID(ctx, project.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected deleted project to be hidden from GetByID, got %v", err)
	}

	err = svcs.Projects.Delete(ctx, project.ID)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on deleting same project again, got %v", err)
	}
}

func TestSessionDeleteAlsoRemovesCodexExternalSessionFile(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	session, err := svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: project.ID,
		Tool:      domain.ToolCodex,
		Title:     "codex",
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	externalID := "codex-delete-session-test"
	sessionsRoot := filepath.Join(home, ".codex", "sessions", "2026", "04", "24")
	if err := os.MkdirAll(sessionsRoot, 0o755); err != nil {
		t.Fatalf("mkdir sessions root: %v", err)
	}
	filePath := filepath.Join(sessionsRoot, "delete-session.jsonl")
	content := fmt.Sprintf("{\"timestamp\":\"2026-04-24T00:00:00Z\",\"type\":\"session_meta\",\"payload\":{\"id\":\"%s\",\"timestamp\":\"2026-04-24T00:00:00Z\",\"cwd\":\"%s\"}}\n", externalID, filepath.ToSlash(workspace))
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write codex session file: %v", err)
	}
	if _, err := svcs.Sessions.DB.ExecContext(ctx, `UPDATE sessions SET external_session_id = ? WHERE id = ?`, externalID, session.ID); err != nil {
		t.Fatalf("update external session id: %v", err)
	}

	if err := svcs.Sessions.Delete(ctx, session.ID); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if _, err := os.Stat(filePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected codex session file removed, got err=%v", err)
	}
}

func TestMemberDeleteAlsoDeletesMemberSessionsAndCodexExternalFiles(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	volume := filepath.VolumeName(home)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(home, volume))

	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: workspace,
	})
	team, _ := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: project.ID,
		Name:      "T",
	})
	member, err := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "M",
		RoleName:    "R",
		RolePrompt:  "rp",
		DefaultTool: domain.ToolCodex,
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	if member.PrimarySessionID == nil {
		t.Fatalf("expected primary session")
	}

	externalID := "codex-delete-member-test"
	sessionsRoot := filepath.Join(home, ".codex", "sessions", "2026", "04", "24")
	if err := os.MkdirAll(sessionsRoot, 0o755); err != nil {
		t.Fatalf("mkdir sessions root: %v", err)
	}
	filePath := filepath.Join(sessionsRoot, "delete-member.jsonl")
	content := fmt.Sprintf("{\"timestamp\":\"2026-04-24T00:00:00Z\",\"type\":\"session_meta\",\"payload\":{\"id\":\"%s\",\"timestamp\":\"2026-04-24T00:00:00Z\",\"cwd\":\"%s\"}}\n", externalID, filepath.ToSlash(workspace))
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write codex session file: %v", err)
	}
	if _, err := svcs.Sessions.DB.ExecContext(ctx, `UPDATE sessions SET external_session_id = ? WHERE id = ?`, externalID, *member.PrimarySessionID); err != nil {
		t.Fatalf("update external session id: %v", err)
	}

	if err := svcs.Members.Delete(ctx, member.ID); err != nil {
		t.Fatalf("delete member: %v", err)
	}

	var memberDeletedAt sql.NullString
	if err := svcs.Members.DB.QueryRowContext(ctx, `SELECT deleted_at FROM members WHERE id = ?`, member.ID).Scan(&memberDeletedAt); err != nil {
		t.Fatalf("query deleted member: %v", err)
	}
	if !memberDeletedAt.Valid || memberDeletedAt.String == "" {
		t.Fatalf("expected member to be soft deleted")
	}

	var sessionDeletedAt sql.NullString
	if err := svcs.Sessions.DB.QueryRowContext(ctx, `SELECT deleted_at FROM sessions WHERE id = ?`, *member.PrimarySessionID).Scan(&sessionDeletedAt); err != nil {
		t.Fatalf("query deleted session: %v", err)
	}
	if !sessionDeletedAt.Valid || sessionDeletedAt.String == "" {
		t.Fatalf("expected primary session to be soft deleted when deleting member")
	}

	if _, err := os.Stat(filePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected member codex session file removed, got err=%v", err)
	}
}

func TestMemberSendRequirementUsesPrimarySession(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/p",
	})
	team, _ := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: project.ID,
		Name:      "T",
	})
	member, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "M",
		RoleName:    "Dev",
		RolePrompt:  "do it",
		DefaultTool: domain.ToolCodex,
	})
	if member.PrimarySessionID == nil || *member.PrimarySessionID == "" {
		t.Fatalf("expected member primary session to be created")
	}

	first, err := svcs.Members.SendRequirement(ctx, member.ID, SendRequirementInput{
		Content: "first",
	})
	if err != nil {
		t.Fatalf("first requirement: %v", err)
	}
	second, err := svcs.Members.SendRequirement(ctx, member.ID, SendRequirementInput{
		Content: "second",
	})
	if err != nil {
		t.Fatalf("second requirement: %v", err)
	}
	if first.ID != *member.PrimarySessionID {
		t.Fatalf("expected first requirement to use primary session")
	}
	if second.ID != *member.PrimarySessionID {
		t.Fatalf("expected second requirement to use primary session")
	}

	history, err := svcs.Sessions.History(ctx, first.ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) < 4 {
		t.Fatalf("expected at least 4 messages, got %d", len(history))
	}
}

func TestSessionRename(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/rename",
	})
	session, err := svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: project.ID,
		Tool:      domain.ToolCodex,
		Title:     "old title",
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	renamed, err := svcs.Sessions.Rename(ctx, session.ID, RenameSessionInput{Title: "new title"})
	if err != nil {
		t.Fatalf("rename session: %v", err)
	}
	if renamed.Title != "new title" {
		t.Fatalf("expected title updated, got %s", renamed.Title)
	}
	if renamed.UpdatedAt == "" {
		t.Fatalf("expected updated_at to be populated")
	}
}

func TestProjectUpdateWorkspace(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	oldWorkspace := filepath.Join(t.TempDir(), "old")
	if err := os.MkdirAll(oldWorkspace, 0o755); err != nil {
		t.Fatalf("mkdir old workspace: %v", err)
	}
	project, err := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: oldWorkspace,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	newWorkspace := filepath.Join(t.TempDir(), "new")
	if err := os.MkdirAll(newWorkspace, 0o755); err != nil {
		t.Fatalf("mkdir new workspace: %v", err)
	}
	updated, err := svcs.Projects.UpdateWorkspace(ctx, project.ID, UpdateProjectWorkspaceInput{
		WorkspacePath: newWorkspace,
	})
	if err != nil {
		t.Fatalf("update workspace: %v", err)
	}
	if updated.WorkspacePath != newWorkspace {
		t.Fatalf("expected workspace updated to %s, got %s", newWorkspace, updated.WorkspacePath)
	}

	_, err = svcs.Projects.UpdateWorkspace(ctx, project.ID, UpdateProjectWorkspaceInput{
		WorkspacePath: filepath.Join(t.TempDir(), "missing"),
	})
	if err == nil {
		t.Fatalf("expected update workspace to fail for missing directory")
	}
}

func TestSessionRetractLastRoundRemovesLatestConversationRound(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/retract",
	})
	session, err := svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: project.ID,
		Tool:      domain.ToolCodex,
		Title:     "chat",
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	if _, err := svcs.Sessions.SendMessage(ctx, session.ID, SendMessageInput{Content: "first"}); err != nil {
		t.Fatalf("send first: %v", err)
	}
	if _, err := svcs.Sessions.SendMessage(ctx, session.ID, SendMessageInput{Content: "second"}); err != nil {
		t.Fatalf("send second: %v", err)
	}

	retracted, err := svcs.Sessions.RetractLastRound(ctx, session.ID)
	if err != nil {
		t.Fatalf("retract last round: %v", err)
	}
	if retracted != 2 {
		t.Fatalf("expected 2 messages retracted, got %d", retracted)
	}

	history, err := svcs.Sessions.History(ctx, session.ID)
	if err != nil {
		t.Fatalf("history after retract: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("expected 2 messages left, got %d", len(history))
	}
	if history[0].SenderType != domain.SenderUser || history[0].Content != "first" {
		t.Fatalf("expected first user message to remain after retract")
	}
}

func TestSessionRetractLastRoundWithNoUserMessageReturnsZero(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/retract-empty",
	})
	session, err := svcs.Sessions.Open(ctx, OpenSessionInput{
		ProjectID: project.ID,
		Tool:      domain.ToolCodex,
		Title:     "empty",
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}

	retracted, err := svcs.Sessions.RetractLastRound(ctx, session.ID)
	if err != nil {
		t.Fatalf("retract with empty history: %v", err)
	}
	if retracted != 0 {
		t.Fatalf("expected 0 messages retracted, got %d", retracted)
	}
}

func TestMemberCallSyncAndAutoFallback(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/call",
	})
	team, _ := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: project.ID,
		Name:      "T",
	})
	alice, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "Alice",
		RoleName:    "Planner",
		RolePrompt:  "plan",
		DefaultTool: domain.ToolCodex,
	})
	bob, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "Bob",
		RoleName:    "Coder",
		RolePrompt:  "code",
		DefaultTool: domain.ToolCodex,
	})
	if alice.PrimarySessionID == nil || bob.PrimarySessionID == nil {
		t.Fatalf("expected both members to have primary sessions")
	}

	out, err := svcs.Sessions.CallMember(ctx, *alice.PrimarySessionID, CallMemberInput{
		TargetMember: "Bob",
		Content:      "please implement feature X",
		Mode:         domain.CallModeAuto,
	})
	if err != nil {
		t.Fatalf("call member: %v", err)
	}
	if out.Mode != domain.CallModeAuto {
		t.Fatalf("expected mode auto, got %s", out.Mode)
	}
	if out.ResolvedMode != domain.CallModeSync {
		t.Fatalf("expected auto to resolve to sync, got %s", out.ResolvedMode)
	}
	if out.Status != domain.CallStatusSucceeded {
		t.Fatalf("expected sync call succeeded, got %s", out.Status)
	}
	if out.TargetSessionID != *bob.PrimarySessionID {
		t.Fatalf("expected target session to be bob primary session")
	}
}

func TestMemberCallRejectsCrossTeamAndSelf(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/call-scope",
	})
	teamA, _ := svcs.Teams.Create(ctx, CreateTeamInput{ProjectID: project.ID, Name: "A"})
	teamB, _ := svcs.Teams.Create(ctx, CreateTeamInput{ProjectID: project.ID, Name: "B"})

	alice, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      teamA.ID,
		Name:        "Alice",
		RoleName:    "Planner",
		RolePrompt:  "plan",
		DefaultTool: domain.ToolCodex,
	})
	bob, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      teamB.ID,
		Name:        "Bob",
		RoleName:    "Coder",
		RolePrompt:  "code",
		DefaultTool: domain.ToolCodex,
	})
	if alice.PrimarySessionID == nil || bob.PrimarySessionID == nil {
		t.Fatalf("expected primary sessions")
	}

	_, err := svcs.Sessions.CallMember(ctx, *alice.PrimarySessionID, CallMemberInput{
		TargetMember: bob.Name,
		Content:      "cross team",
		Mode:         domain.CallModeSync,
	})
	if err == nil {
		t.Fatalf("expected cross-team call to fail")
	}

	_, err = svcs.Sessions.CallMember(ctx, *alice.PrimarySessionID, CallMemberInput{
		TargetMember: alice.Name,
		Content:      "self call",
		Mode:         domain.CallModeSync,
	})
	if err == nil {
		t.Fatalf("expected self call to fail")
	}
}

func TestMemberPermissionDeniesSendMessage(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/perm-send",
	})
	team, _ := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: project.ID,
		Name:      "T",
	})
	member, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "NoSend",
		RoleName:    "Blocked",
		RolePrompt:  "none",
		DefaultTool: domain.ToolCodex,
		Permissions: &domain.MemberPermissions{
			CanSendMessage: false,
			CanCallMembers: true,
			CanAsyncCall:   true,
			AllowedTools:   []domain.AgentTool{domain.ToolCodex},
		},
	})

	_, err := svcs.Members.SendRequirement(ctx, member.ID, SendRequirementInput{
		Content: "should fail",
	})
	if err == nil {
		t.Fatalf("expected permission denied when member cannot send messages")
	}
}

func TestMemberPermissionDeniesImageSend(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/perm-image",
	})
	team, _ := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: project.ID,
		Name:      "T",
	})
	member, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "NoImage",
		RoleName:    "BlockedImage",
		RolePrompt:  "none",
		DefaultTool: domain.ToolCodex,
		Permissions: &domain.MemberPermissions{
			CanSendMessage: true,
			CanSendImages:  false,
			CanCallMembers: true,
			CanAsyncCall:   true,
			AllowedTools:   []domain.AgentTool{domain.ToolCodex},
		},
	})
	if member.PrimarySessionID == nil {
		t.Fatalf("expected primary session")
	}

	_, err := svcs.Sessions.SendMessage(ctx, *member.PrimarySessionID, SendMessageInput{
		Content:    "image send",
		ImagePaths: []string{"E:/tmp/a.png"},
	})
	if err == nil {
		t.Fatalf("expected permission denied when member cannot send images")
	}
}

func TestMemberPermissionDeniesMemberCall(t *testing.T) {
	svcs := setupServices(t)
	ctx := context.Background()

	project, _ := svcs.Projects.Create(ctx, CreateProjectInput{
		Name:          "P",
		SourceType:    domain.ProjectSourceLocal,
		WorkspacePath: "E:/workspace/perm-call",
	})
	team, _ := svcs.Teams.Create(ctx, CreateTeamInput{
		ProjectID: project.ID,
		Name:      "T",
	})
	source, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "Caller",
		RoleName:    "BlockedCaller",
		RolePrompt:  "none",
		DefaultTool: domain.ToolCodex,
		Permissions: &domain.MemberPermissions{
			CanSendMessage: true,
			CanCallMembers: false,
			CanAsyncCall:   false,
			AllowedTools:   []domain.AgentTool{domain.ToolCodex},
		},
	})
	target, _ := svcs.Members.Create(ctx, CreateMemberInput{
		TeamID:      team.ID,
		Name:        "Target",
		RoleName:    "Worker",
		RolePrompt:  "work",
		DefaultTool: domain.ToolCodex,
	})

	if source.PrimarySessionID == nil || target.PrimarySessionID == nil {
		t.Fatalf("expected primary sessions")
	}
	_, err := svcs.Sessions.CallMember(ctx, *source.PrimarySessionID, CallMemberInput{
		TargetMember: target.Name,
		Content:      "blocked",
		Mode:         domain.CallModeSync,
	})
	if err == nil {
		t.Fatalf("expected permission denied when member cannot call others")
	}
}
