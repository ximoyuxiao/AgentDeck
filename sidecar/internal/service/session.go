package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/adapters"
	"agentdeck/sidecar/internal/domain"
	"agentdeck/sidecar/internal/util"
)

type SessionService struct {
	DB       *sql.DB
	Adapters *adapters.Registry
	Diffs    *DiffService
}

type OpenSessionInput struct {
	ProjectID string           `json:"project_id"`
	TeamID    *string          `json:"team_id"`
	MemberID  *string          `json:"member_id"`
	Tool      domain.AgentTool `json:"tool"`
	Title     string           `json:"title"`
}

type SendMessageInput struct {
	Content        string   `json:"content"`
	Model          string   `json:"model"`
	ImagePaths     []string `json:"image_paths"`
	SandboxMode    string   `json:"sandbox_mode"`
	ApprovalPolicy string   `json:"approval_policy"`
}

type RenameSessionInput struct {
	Title string `json:"title"`
}

type CallMemberInput struct {
	TargetMember string          `json:"target_member"`
	Content      string          `json:"content"`
	Mode         domain.CallMode `json:"mode"`
}

func (s *SessionService) Open(ctx context.Context, in OpenSessionInput) (domain.Session, error) {
	if strings.TrimSpace(in.ProjectID) == "" {
		return domain.Session{}, fmt.Errorf("project_id is required")
	}
	if strings.TrimSpace(string(in.Tool)) == "" {
		return domain.Session{}, fmt.Errorf("tool is required")
	}

	adapter, err := s.Adapters.Get(in.Tool)
	if err != nil {
		return domain.Session{}, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Untitled Session"
	}

	externalSessionID, err := adapter.StartSession(ctx, adapters.StartContext{
		Tool:      in.Tool,
		ProjectID: in.ProjectID,
		TeamID:    in.TeamID,
		MemberID:  in.MemberID,
		Title:     title,
	})
	if err != nil {
		return domain.Session{}, err
	}

	now := util.NowISO()
	out := domain.Session{
		ID:                uuid.NewString(),
		ProjectID:         in.ProjectID,
		TeamID:            in.TeamID,
		MemberID:          in.MemberID,
		Tool:              in.Tool,
		ExternalSessionID: externalSessionID,
		Title:             title,
		Status:            domain.SessionIdle,
		LastActivityAt:    now,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO sessions(id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,NULL)`,
		out.ID,
		out.ProjectID,
		nullString(out.TeamID),
		nullString(out.MemberID),
		out.Tool,
		out.ExternalSessionID,
		out.Title,
		out.Status,
		out.LastActivityAt,
		out.CreatedAt,
		out.UpdatedAt,
	)
	return out, err
}

func (s *SessionService) OpenOrReuseForMember(ctx context.Context, in OpenSessionInput) (domain.Session, error) {
	if in.MemberID != nil && *in.MemberID != "" {
		existing, err := s.FindLatestActiveByMember(ctx, *in.MemberID)
		if err == nil {
			return existing, nil
		}
		if err != nil && err != sql.ErrNoRows {
			return domain.Session{}, err
		}
	}
	return s.Open(ctx, in)
}

func (s *SessionService) EnsurePrimarySessionForMember(ctx context.Context, member domain.Member) (domain.Session, error) {
	if member.PrimarySessionID != nil && *member.PrimarySessionID != "" {
		existing, err := s.findOne(ctx, `
			SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
			FROM sessions WHERE id = ? AND deleted_at IS NULL`, *member.PrimarySessionID)
		if err == nil {
			return existing, nil
		}
		if err != nil && err != sql.ErrNoRows {
			return domain.Session{}, err
		}
	}

	projectID, err := s.projectIDByTeam(ctx, member.TeamID)
	if err != nil {
		return domain.Session{}, err
	}

	session, err := s.Open(ctx, OpenSessionInput{
		ProjectID: projectID,
		TeamID:    &member.TeamID,
		MemberID:  &member.ID,
		Tool:      member.DefaultTool,
		Title:     member.Name,
	})
	if err != nil {
		return domain.Session{}, err
	}

	now := util.NowISO()
	_, err = s.DB.ExecContext(ctx, `
		UPDATE members SET primary_session_id = ?, updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`, session.ID, now, member.ID)
	if err != nil {
		return domain.Session{}, err
	}
	return session, nil
}

func (s *SessionService) FindLatestActiveByMember(ctx context.Context, memberID string) (domain.Session, error) {
	return s.findOne(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions
		WHERE member_id = ? AND deleted_at IS NULL AND status IN ('idle','running')
		ORDER BY last_activity_at DESC LIMIT 1`, memberID)
}

func (s *SessionService) findOne(ctx context.Context, query string, args ...any) (domain.Session, error) {
	var out domain.Session
	var teamID, memberID, deletedAt sql.NullString
	err := s.DB.QueryRowContext(ctx, query, args...).Scan(
		&out.ID,
		&out.ProjectID,
		&teamID,
		&memberID,
		&out.Tool,
		&out.ExternalSessionID,
		&out.Title,
		&out.Status,
		&out.LastActivityAt,
		&out.CreatedAt,
		&out.UpdatedAt,
		&deletedAt,
	)
	if teamID.Valid {
		out.TeamID = &teamID.String
	}
	if memberID.Valid {
		out.MemberID = &memberID.String
	}
	if deletedAt.Valid {
		out.DeletedAt = &deletedAt.String
	}
	return out, err
}

func (s *SessionService) GetByID(ctx context.Context, sessionID string) (domain.Session, error) {
	return s.findOne(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions WHERE id = ?`, sessionID)
}

func (s *SessionService) Rename(ctx context.Context, sessionID string, in RenameSessionInput) (domain.Session, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return domain.Session{}, fmt.Errorf("title is required")
	}

	now := util.NowISO()
	res, err := s.DB.ExecContext(ctx, `
		UPDATE sessions
		SET title = ?, updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`, title, now, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return domain.Session{}, err
	}
	if affected == 0 {
		return domain.Session{}, ErrNotFound
	}
	return s.GetByID(ctx, sessionID)
}

func (s *SessionService) History(ctx context.Context, sessionID string) ([]domain.Message, error) {
	session, err := s.GetByID(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, session_id, sender_type, content, metadata_json, created_at
		FROM messages
		WHERE session_id = ?
		ORDER BY rowid ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Message, 0)
	for rows.Next() {
		var msg domain.Message
		if err := rows.Scan(
			&msg.ID,
			&msg.SessionID,
			&msg.SenderType,
			&msg.Content,
			&msg.MetadataJSON,
			&msg.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if strings.TrimSpace(session.ExternalSessionID) == "" {
		return out, nil
	}

	externalMessages, externalErr := s.loadExternalHistory(ctx, session)
	if externalErr != nil {
		return out, nil
	}
	for i := range externalMessages {
		externalMessages[i].SessionID = sessionID
	}
	return pickPreferredHistory(out, externalMessages), nil
}

func (s *SessionService) loadExternalHistory(ctx context.Context, session domain.Session) ([]domain.Message, error) {
	if strings.TrimSpace(session.ExternalSessionID) == "" {
		return nil, nil
	}

	workspacePath, err := s.projectWorkspacePath(ctx, session.ProjectID)
	if err != nil {
		return nil, err
	}

	switch session.Tool {
	case domain.ToolCodex:
		return loadCodexHistoryForWorkspaceAndExternalID(workspacePath, session.ExternalSessionID)
	default:
		return nil, nil
	}
}

func pickPreferredHistory(local []domain.Message, external []domain.Message) []domain.Message {
	if len(external) == 0 {
		return local
	}
	if len(local) == 0 {
		return external
	}

	localLast := local[len(local)-1]
	externalLast := external[len(external)-1]
	if externalLast.CreatedAt > localLast.CreatedAt {
		return external
	}
	if externalLast.CreatedAt < localLast.CreatedAt {
		return local
	}
	if len(external) > len(local) {
		return external
	}
	if len(external) < len(local) {
		return local
	}
	if externalLast.Content != localLast.Content {
		return external
	}
	return local
}

func (s *SessionService) SendMessage(ctx context.Context, sessionID string, in SendMessageInput) (domain.Message, error) {
	trimmedContent := strings.TrimSpace(in.Content)
	if trimmedContent == "" {
		return domain.Message{}, fmt.Errorf("content is required")
	}
	cleanImagePaths := sanitizeImagePaths(in.ImagePaths)
	session, err := s.findOne(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions WHERE id = ? AND deleted_at IS NULL`, sessionID)
	if err != nil {
		return domain.Message{}, err
	}

	var member *domain.Member
	if session.MemberID != nil && *session.MemberID != "" {
		foundMember, memberErr := s.getMemberByID(ctx, *session.MemberID)
		if memberErr != nil {
			return domain.Message{}, memberErr
		}
		member = &foundMember
		if !member.Permissions.CanSendMessage {
			return domain.Message{}, fmt.Errorf("permission denied: member cannot send messages")
		}
		if !allowsTool(member.Permissions, session.Tool) {
			return domain.Message{}, fmt.Errorf("permission denied: tool %s is not allowed", session.Tool)
		}
		if len(cleanImagePaths) > 0 && !member.Permissions.CanSendImages {
			return domain.Message{}, fmt.Errorf("permission denied: member cannot send images")
		}
	}
	effectivePermissions := resolveExecutionPermissions(member, in)
	if err := validateImagePaths(cleanImagePaths); err != nil {
		return domain.Message{}, err
	}

	var beforeSnapshotID string
	if s.Diffs != nil {
		if snapshotID, captureErr := s.Diffs.CaptureSnapshot(
			ctx,
			session.ProjectID,
			&session.ID,
			domain.ChangeScopeSession,
			"before_message",
		); captureErr == nil {
			beforeSnapshotID = snapshotID
		}
	}

	userMsg, err := s.appendMessage(ctx, sessionID, domain.SenderUser, trimmedContent)
	if err != nil {
		return domain.Message{}, err
	}

	dispatchInput := SendMessageInput{
		Content:        userMsg.Content,
		Model:          strings.TrimSpace(in.Model),
		ImagePaths:     cleanImagePaths,
		SandboxMode:    effectivePermissions.SandboxMode,
		ApprovalPolicy: effectivePermissions.ApprovalPolicy,
	}
	replyContent, externalSessionID, usage, err := s.dispatchToTool(ctx, session, dispatchInput, effectivePermissions)
	if session.Tool == domain.ToolCodex {
		shouldRecover := (err != nil && isCodexSandboxSpawnRefreshSignal(err.Error())) ||
			(err == nil && isCodexSandboxSpawnRefreshSignal(replyContent))
		if shouldRecover {
			_ = s.clearSessionExternalID(ctx, session.ID)
			session.ExternalSessionID = ""
			replyContent, externalSessionID, usage, err = s.dispatchToTool(ctx, session, dispatchInput, effectivePermissions)
			if err == nil && isCodexSandboxSpawnRefreshSignal(replyContent) {
				err = fmt.Errorf("codex runtime failed: windows sandbox: spawn setup refresh")
			}
		}
	}
	if err != nil {
		_ = s.updateSessionStatus(ctx, sessionID, domain.SessionError)
		return domain.Message{}, err
	}
	if strings.TrimSpace(externalSessionID) != "" && externalSessionID != session.ExternalSessionID {
		if updateErr := s.updateSessionExternalID(ctx, session.ID, externalSessionID); updateErr == nil {
			session.ExternalSessionID = externalSessionID
		}
	}

	assistantMetadataJSON := buildAssistantMetadataJSON(
		session.Tool,
		strings.TrimSpace(in.Model),
		usage,
		effectivePermissions.SandboxMode,
		effectivePermissions.ApprovalPolicy,
	)
	assistantMsg, err := s.appendMessageWithMetadata(
		ctx,
		sessionID,
		domain.SenderAssistant,
		replyContent,
		assistantMetadataJSON,
	)
	if err != nil {
		return domain.Message{}, err
	}

	if s.Diffs != nil && beforeSnapshotID != "" {
		afterSnapshotID, captureErr := s.Diffs.CaptureSnapshot(
			ctx,
			session.ProjectID,
			&session.ID,
			domain.ChangeScopeSession,
			"after_message",
		)
		if captureErr == nil {
			_ = s.Diffs.RecordSessionChangesFromSnapshots(
				ctx,
				session.ProjectID,
				session.ID,
				beforeSnapshotID,
				afterSnapshotID,
				domain.ChangeSourceAgent,
			)
		}
	}

	_ = s.updateSessionStatus(ctx, sessionID, domain.SessionIdle)
	return assistantMsg, nil
}

func (s *SessionService) RetractLastRound(ctx context.Context, sessionID string) (int, error) {
	_, err := s.findOne(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions WHERE id = ? AND deleted_at IS NULL`, sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}

	type row struct {
		ID     string
		Sender domain.SenderType
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, sender_type
		FROM messages
		WHERE session_id = ?
		ORDER BY rowid ASC`, sessionID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	items := make([]row, 0)
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.ID, &item.Sender); err != nil {
			return 0, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	lastUserIndex := -1
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Sender == domain.SenderUser {
			lastUserIndex = i
			break
		}
	}
	if lastUserIndex < 0 {
		return 0, nil
	}

	toDelete := items[lastUserIndex:]
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, item := range toDelete {
		if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE id = ?`, item.ID); err != nil {
			return 0, err
		}
	}

	var lastActivityAt string
	lastErr := tx.QueryRowContext(ctx, `
		SELECT created_at
		FROM messages
		WHERE session_id = ?
		ORDER BY rowid DESC
		LIMIT 1`, sessionID).Scan(&lastActivityAt)
	if lastErr != nil {
		if errors.Is(lastErr, sql.ErrNoRows) {
			lastActivityAt = util.NowISO()
		} else {
			return 0, lastErr
		}
	}
	now := util.NowISO()
	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions
		SET last_activity_at = ?, updated_at = ?
		WHERE id = ?`, lastActivityAt, now, sessionID); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(toDelete), nil
}

func (s *SessionService) CallMember(ctx context.Context, sourceSessionID string, in CallMemberInput) (domain.MemberCall, error) {
	target := strings.TrimSpace(strings.TrimPrefix(in.TargetMember, "@"))
	if target == "" {
		return domain.MemberCall{}, fmt.Errorf("target_member is required")
	}
	if strings.TrimSpace(in.Content) == "" {
		return domain.MemberCall{}, fmt.Errorf("content is required")
	}

	sourceSession, err := s.findOne(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions WHERE id = ? AND deleted_at IS NULL`, sourceSessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.MemberCall{}, ErrNotFound
		}
		return domain.MemberCall{}, err
	}
	if sourceSession.TeamID == nil || *sourceSession.TeamID == "" {
		return domain.MemberCall{}, fmt.Errorf("source session must belong to a team")
	}
	if sourceSession.MemberID == nil || *sourceSession.MemberID == "" {
		return domain.MemberCall{}, fmt.Errorf("source session must belong to a member")
	}

	sourceMember, err := s.getMemberByID(ctx, *sourceSession.MemberID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.MemberCall{}, ErrNotFound
		}
		return domain.MemberCall{}, err
	}
	targetMember, err := s.findTeamMemberByNameOrID(ctx, *sourceSession.TeamID, target)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.MemberCall{}, fmt.Errorf("target member not found in team")
		}
		return domain.MemberCall{}, err
	}
	if targetMember.ID == sourceMember.ID {
		return domain.MemberCall{}, fmt.Errorf("cannot call self member")
	}
	if !sourceMember.Permissions.CanCallMembers {
		return domain.MemberCall{}, fmt.Errorf("permission denied: member cannot call others")
	}

	targetSession, err := s.EnsurePrimarySessionForMember(ctx, targetMember)
	if err != nil {
		return domain.MemberCall{}, err
	}

	mode := normalizeCallMode(in.Mode)
	resolvedMode := mode
	if resolvedMode == domain.CallModeAuto {
		resolvedMode = domain.CallModeSync
	}
	if resolvedMode == domain.CallModeAsync && !sourceMember.Permissions.CanAsyncCall {
		return domain.MemberCall{}, fmt.Errorf("permission denied: member cannot start async calls")
	}

	now := util.NowISO()
	call := domain.MemberCall{
		ID:              uuid.NewString(),
		SourceSessionID: sourceSession.ID,
		SourceMemberID:  sourceMember.ID,
		TargetMemberID:  targetMember.ID,
		TargetSessionID: targetSession.ID,
		Mode:            mode,
		ResolvedMode:    resolvedMode,
		Status:          domain.CallStatusPending,
		RequestContent:  strings.TrimSpace(in.Content),
		ResponseContent: "",
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO member_calls(id, source_session_id, source_member_id, target_member_id, target_session_id, mode, resolved_mode, status, request_content, response_content, error_message, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,NULL,?,?)`,
		call.ID,
		call.SourceSessionID,
		call.SourceMemberID,
		call.TargetMemberID,
		call.TargetSessionID,
		call.Mode,
		call.ResolvedMode,
		call.Status,
		call.RequestContent,
		call.ResponseContent,
		call.CreatedAt,
		call.UpdatedAt,
	)
	if err != nil {
		return domain.MemberCall{}, err
	}

	_ = s.appendSystemMessage(ctx, sourceSession.ID, fmt.Sprintf("[ToolCall] 已发起成员调用：%s -> %s", sourceMember.Name, targetMember.Name))

	if resolvedMode == domain.CallModeAsync {
		call.Status = domain.CallStatusRunning
		call.UpdatedAt = util.NowISO()
		_, _ = s.DB.ExecContext(ctx, `
			UPDATE member_calls SET status = ?, updated_at = ? WHERE id = ?`,
			call.Status,
			call.UpdatedAt,
			call.ID,
		)
		_ = s.appendSystemMessage(ctx, sourceSession.ID, fmt.Sprintf("[ToolCall] 已异步派发调用 call_id=%s", call.ID))

		go s.runAsyncMemberCall(call, sourceMember.Name, targetMember.Name)
		return call, nil
	}

	call.Status = domain.CallStatusRunning
	call.UpdatedAt = util.NowISO()
	_, err = s.DB.ExecContext(ctx, `
		UPDATE member_calls SET status = ?, updated_at = ? WHERE id = ?`,
		call.Status,
		call.UpdatedAt,
		call.ID,
	)
	if err != nil {
		return domain.MemberCall{}, err
	}

	targetPrompt := fmt.Sprintf("[ToolCall from %s]\n%s", sourceMember.Name, call.RequestContent)
	reply, sendErr := s.SendMessage(ctx, targetSession.ID, SendMessageInput{Content: targetPrompt})
	if sendErr != nil {
		errMsg := sendErr.Error()
		call.Status = domain.CallStatusFailed
		call.ErrorMessage = &errMsg
		call.UpdatedAt = util.NowISO()
		_, _ = s.DB.ExecContext(ctx, `
			UPDATE member_calls
			SET status = ?, error_message = ?, updated_at = ?
			WHERE id = ?`, call.Status, errMsg, call.UpdatedAt, call.ID)
		_ = s.appendSystemMessage(ctx, sourceSession.ID, fmt.Sprintf("[ToolCall] 调用失败 call_id=%s: %s", call.ID, errMsg))
		return call, sendErr
	}

	call.Status = domain.CallStatusSucceeded
	call.ResponseContent = reply.Content
	call.UpdatedAt = util.NowISO()
	_, err = s.DB.ExecContext(ctx, `
		UPDATE member_calls
		SET status = ?, response_content = ?, updated_at = ?
		WHERE id = ?`, call.Status, call.ResponseContent, call.UpdatedAt, call.ID)
	if err != nil {
		return domain.MemberCall{}, err
	}
	_ = s.appendSystemMessage(ctx, sourceSession.ID, fmt.Sprintf("[ToolCall] 调用完成 call_id=%s\n%s", call.ID, call.ResponseContent))

	return call, nil
}

func (s *SessionService) dispatchToTool(
	ctx context.Context,
	session domain.Session,
	input SendMessageInput,
	permissions domain.MemberPermissions,
) (string, string, *adapters.TokenUsage, error) {
	sourceType, sourceURI, err := s.projectSource(ctx, session.ProjectID)
	if err != nil {
		return "", "", nil, err
	}
	if sourceType == domain.ProjectSourceSSH {
		reply, sshErr := s.sendViaSSH(ctx, sourceURI, session.Tool, input.Content)
		return reply, session.ExternalSessionID, nil, sshErr
	}

	workspacePath, err := s.projectWorkspacePath(ctx, session.ProjectID)
	if err != nil {
		return "", "", nil, err
	}

	adapter, err := s.Adapters.Get(session.Tool)
	if err != nil {
		return "", "", nil, err
	}
	reply, err := adapter.SendMessage(ctx, session.ExternalSessionID, adapters.SendInput{
		Content:        input.Content,
		Model:          input.Model,
		ImagePaths:     input.ImagePaths,
		WorkspacePath:  workspacePath,
		SandboxMode:    permissions.SandboxMode,
		ApprovalPolicy: permissions.ApprovalPolicy,
	})
	if err != nil {
		return "", "", nil, err
	}
	return reply.Content, reply.ExternalSessionID, reply.Usage, nil
}

func (s *SessionService) projectSource(ctx context.Context, projectID string) (domain.ProjectSourceType, string, error) {
	var sourceType domain.ProjectSourceType
	var sourceURI string
	err := s.DB.QueryRowContext(ctx, `SELECT source_type, source_uri FROM projects WHERE id = ?`, projectID).
		Scan(&sourceType, &sourceURI)
	return sourceType, sourceURI, err
}

func (s *SessionService) projectWorkspacePath(ctx context.Context, projectID string) (string, error) {
	var workspacePath string
	err := s.DB.QueryRowContext(ctx, `SELECT workspace_path FROM projects WHERE id = ?`, projectID).
		Scan(&workspacePath)
	return workspacePath, err
}

func (s *SessionService) projectIDByTeam(ctx context.Context, teamID string) (string, error) {
	var projectID string
	err := s.DB.QueryRowContext(ctx, `SELECT project_id FROM teams WHERE id = ?`, teamID).Scan(&projectID)
	return projectID, err
}

func (s *SessionService) sendViaSSH(ctx context.Context, sourceURI string, tool domain.AgentTool, input string) (string, error) {
	target, err := util.ParseSSHHost(sourceURI)
	if err != nil {
		return "", err
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		return fmt.Sprintf("[%s] ssh client is not installed. Input recorded: %s", tool, input), nil
	}
	cmd := exec.CommandContext(ctx, "ssh", target, "echo", fmt.Sprintf("[remote/%s] %s", tool, input))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("[%s] remote execution failed: %v\n%s", tool, err, strings.TrimSpace(string(out))), nil
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *SessionService) Delete(ctx context.Context, sessionID string) error {
	session, err := s.findOne(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions WHERE id = ? AND deleted_at IS NULL`, sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}

	if session.Tool == domain.ToolCodex && strings.TrimSpace(session.ExternalSessionID) != "" {
		workspacePath, pathErr := s.projectWorkspacePath(ctx, session.ProjectID)
		if pathErr != nil {
			return pathErr
		}
		if _, deleteErr := deleteCodexSessionFilesForWorkspaceAndExternalID(workspacePath, session.ExternalSessionID); deleteErr != nil {
			return fmt.Errorf("failed to delete codex external session: %w", deleteErr)
		}
	}

	now := util.NowISO()
	if _, err := s.DB.ExecContext(ctx, `
		UPDATE members
		SET primary_session_id = NULL, updated_at = ?
		WHERE primary_session_id = ? AND deleted_at IS NULL`, now, sessionID); err != nil {
		return err
	}

	res, err := s.DB.ExecContext(ctx, `
		UPDATE sessions
		SET deleted_at = ?, status = ?, updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`, now, domain.SessionClosed, now, sessionID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SessionService) updateSessionStatus(ctx context.Context, sessionID string, status domain.SessionStatus) error {
	now := util.NowISO()
	_, err := s.DB.ExecContext(ctx, `
		UPDATE sessions SET status = ?, last_activity_at = ?, updated_at = ? WHERE id = ?`,
		status,
		now,
		now,
		sessionID,
	)
	return err
}

func (s *SessionService) updateSessionExternalID(ctx context.Context, sessionID, externalSessionID string) error {
	if strings.TrimSpace(externalSessionID) == "" {
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `
		UPDATE sessions
		SET external_session_id = ?, updated_at = ?
		WHERE id = ?`,
		externalSessionID,
		util.NowISO(),
		sessionID,
	)
	return err
}

func (s *SessionService) clearSessionExternalID(ctx context.Context, sessionID string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE sessions
		SET external_session_id = '', updated_at = ?
		WHERE id = ?`,
		util.NowISO(),
		sessionID,
	)
	return err
}

func (s *SessionService) appendMessage(ctx context.Context, sessionID string, sender domain.SenderType, content string) (domain.Message, error) {
	return s.appendMessageWithMetadata(ctx, sessionID, sender, content, "{}")
}

func (s *SessionService) appendMessageWithMetadata(
	ctx context.Context,
	sessionID string,
	sender domain.SenderType,
	content string,
	metadataJSON string,
) (domain.Message, error) {
	trimmedMetadata := strings.TrimSpace(metadataJSON)
	if trimmedMetadata == "" {
		trimmedMetadata = "{}"
	}
	msg := domain.Message{
		ID:           uuid.NewString(),
		SessionID:    sessionID,
		SenderType:   sender,
		Content:      content,
		MetadataJSON: trimmedMetadata,
		CreatedAt:    util.NowISO(),
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO messages(id, session_id, sender_type, content, metadata_json, created_at)
		VALUES(?,?,?,?,?,?)`,
		msg.ID,
		msg.SessionID,
		msg.SenderType,
		msg.Content,
		msg.MetadataJSON,
		msg.CreatedAt,
	)
	if err != nil {
		return domain.Message{}, err
	}
	_ = s.touchSession(ctx, sessionID)
	return msg, nil
}

func buildAssistantMetadataJSON(
	tool domain.AgentTool,
	model string,
	usage *adapters.TokenUsage,
	sandboxMode string,
	approvalPolicy string,
) string {
	payload := map[string]any{
		"tool": string(tool),
	}
	if strings.TrimSpace(model) != "" {
		payload["model"] = strings.TrimSpace(model)
	}
	if usage != nil {
		payload["usage"] = map[string]any{
			"input_tokens":        usage.InputTokens,
			"cached_input_tokens": usage.CachedInputTokens,
			"output_tokens":       usage.OutputTokens,
			"total_tokens":        usage.TotalTokens,
		}
	}
	payload["execution_policy"] = map[string]any{
		"sandbox_mode":    normalizeSandboxModeForSendInput(sandboxMode),
		"approval_policy": normalizeApprovalPolicyForSendInput(approvalPolicy),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func isCodexSandboxSpawnRefreshSignal(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "windows sandbox: spawn setup refresh") ||
		strings.Contains(lower, "spawn setup refresh")
}

func resolveExecutionPermissions(member *domain.Member, in SendMessageInput) domain.MemberPermissions {
	if member != nil {
		return member.Permissions
	}
	out := defaultMemberPermissions()
	out.SandboxMode = normalizeSandboxModeForSendInput(in.SandboxMode)
	out.ApprovalPolicy = normalizeApprovalPolicyForSendInput(in.ApprovalPolicy)
	return out
}

func normalizeSandboxModeForSendInput(value string) string {
	switch strings.TrimSpace(value) {
	case "read-only", "workspace-write", "danger-full-access":
		return strings.TrimSpace(value)
	default:
		return defaultMemberPermissions().SandboxMode
	}
}

func normalizeApprovalPolicyForSendInput(value string) string {
	switch strings.TrimSpace(value) {
	case "untrusted", "on-request", "never":
		return strings.TrimSpace(value)
	default:
		return defaultMemberPermissions().ApprovalPolicy
	}
}

func (s *SessionService) appendSystemMessage(ctx context.Context, sessionID string, content string) error {
	_, err := s.appendMessage(ctx, sessionID, domain.SenderSystem, content)
	return err
}

func (s *SessionService) touchSession(ctx context.Context, sessionID string) error {
	now := util.NowISO()
	_, err := s.DB.ExecContext(ctx, `
		UPDATE sessions SET last_activity_at = ?, updated_at = ? WHERE id = ?`, now, now, sessionID)
	return err
}

func (s *SessionService) getMemberByID(ctx context.Context, memberID string) (domain.Member, error) {
	var out domain.Member
	var permissionsJSON string
	var primarySessionID, deletedAt sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, team_id, name, role_name, role_prompt, default_tool, permissions_json, primary_session_id, created_at, updated_at, deleted_at
		FROM members WHERE id = ? AND deleted_at IS NULL`, memberID).Scan(
		&out.ID,
		&out.TeamID,
		&out.Name,
		&out.RoleName,
		&out.RolePrompt,
		&out.DefaultTool,
		&permissionsJSON,
		&primarySessionID,
		&out.CreatedAt,
		&out.UpdatedAt,
		&deletedAt,
	)
	out.Permissions = decodeMemberPermissions(permissionsJSON)
	if primarySessionID.Valid {
		out.PrimarySessionID = &primarySessionID.String
	}
	if deletedAt.Valid {
		out.DeletedAt = &deletedAt.String
	}
	return out, err
}

func (s *SessionService) findTeamMemberByNameOrID(ctx context.Context, teamID, target string) (domain.Member, error) {
	var out domain.Member
	var permissionsJSON string
	var primarySessionID, deletedAt sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, team_id, name, role_name, role_prompt, default_tool, permissions_json, primary_session_id, created_at, updated_at, deleted_at
		FROM members
		WHERE team_id = ? AND deleted_at IS NULL AND (id = ? OR name = ?)
		ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END, created_at DESC
		LIMIT 1`, teamID, target, target, target).Scan(
		&out.ID,
		&out.TeamID,
		&out.Name,
		&out.RoleName,
		&out.RolePrompt,
		&out.DefaultTool,
		&permissionsJSON,
		&primarySessionID,
		&out.CreatedAt,
		&out.UpdatedAt,
		&deletedAt,
	)
	out.Permissions = decodeMemberPermissions(permissionsJSON)
	if primarySessionID.Valid {
		out.PrimarySessionID = &primarySessionID.String
	}
	if deletedAt.Valid {
		out.DeletedAt = &deletedAt.String
	}
	return out, err
}

func (s *SessionService) runAsyncMemberCall(call domain.MemberCall, sourceMemberName, targetMemberName string) {
	ctx := context.Background()
	targetPrompt := fmt.Sprintf("[ToolCall from %s]\n%s", sourceMemberName, call.RequestContent)
	reply, err := s.SendMessage(ctx, call.TargetSessionID, SendMessageInput{Content: targetPrompt})
	if err != nil {
		errMsg := err.Error()
		now := util.NowISO()
		_, _ = s.DB.ExecContext(ctx, `
			UPDATE member_calls
			SET status = ?, error_message = ?, updated_at = ?
			WHERE id = ?`, domain.CallStatusFailed, errMsg, now, call.ID)
		_ = s.appendSystemMessage(ctx, call.SourceSessionID, fmt.Sprintf("[ToolCall] 异步调用失败 call_id=%s: %s", call.ID, errMsg))
		return
	}

	now := util.NowISO()
	_, _ = s.DB.ExecContext(ctx, `
		UPDATE member_calls
		SET status = ?, response_content = ?, updated_at = ?
		WHERE id = ?`, domain.CallStatusSucceeded, reply.Content, now, call.ID)
	_ = s.appendSystemMessage(ctx, call.SourceSessionID, fmt.Sprintf("[ToolCall] 异步调用完成 %s -> %s call_id=%s\n%s", sourceMemberName, targetMemberName, call.ID, reply.Content))
}

func normalizeCallMode(mode domain.CallMode) domain.CallMode {
	switch mode {
	case domain.CallModeSync, domain.CallModeAsync, domain.CallModeAuto:
		return mode
	default:
		return domain.CallModeAuto
	}
}

func sanitizeImagePaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

func validateImagePaths(paths []string) error {
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("image path not found: %s", path)
		}
		if info.IsDir() {
			return fmt.Errorf("image path must be a file: %s", path)
		}
	}
	return nil
}
