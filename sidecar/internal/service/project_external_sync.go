package service

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/domain"
	"agentdeck/sidecar/internal/util"
)

const codexImportedMessageLimit = 600

type importedMessage struct {
	Sender    domain.SenderType
	Content   string
	CreatedAt string
}

type importedSession struct {
	ExternalSessionID string
	Title             string
	CreatedAt         string
	LastActivityAt    string
	Messages          []importedMessage
}

type codexLogLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type codexSessionMeta struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Cwd       string `json:"cwd"`
}

type codexEventPayload struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type codexResponseItemPayload struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type codexShellCommandArguments struct {
	Command string `json:"command"`
}

type codexPatchApplyPayload struct {
	Type    string                     `json:"type"`
	Success bool                       `json:"success"`
	Changes map[string]json.RawMessage `json:"changes"`
}

func (s *ProjectService) syncExternalSessionsByProject(ctx context.Context, projectID string) error {
	if strings.TrimSpace(projectID) == "" {
		return nil
	}

	project, err := s.GetByID(ctx, projectID)
	if err != nil {
		return err
	}
	if project.SourceType == domain.ProjectSourceSSH {
		return nil
	}

	_, err = s.syncCodexSessionsByWorkspace(ctx, project)
	return err
}

func (s *ProjectService) syncCodexSessionsByWorkspace(ctx context.Context, project domain.Project) (int, error) {
	root := canonicalProjectPath(project.WorkspacePath)
	if root == "" {
		return 0, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return 0, nil
	}
	sessionsRoot := filepath.Join(home, ".codex", "sessions")
	if _, statErr := os.Stat(sessionsRoot); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return 0, nil
		}
		return 0, statErr
	}

	importedCount := 0
	walkErr := filepath.WalkDir(sessionsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".jsonl") {
			return nil
		}

		session, parseErr := parseCodexSessionFile(path, root)
		if parseErr != nil || session == nil || strings.TrimSpace(session.ExternalSessionID) == "" {
			return nil
		}
		existingSessionID, existsErr := s.sessionIDByExternalID(ctx, project.ID, domain.ToolCodex, session.ExternalSessionID)
		if existsErr != nil {
			return existsErr
		}
		if existingSessionID != "" {
			if updateErr := s.updateImportedSessionMeta(ctx, existingSessionID, *session); updateErr != nil {
				return updateErr
			}
			return nil
		}

		if insertErr := s.insertImportedSession(ctx, project.ID, domain.ToolCodex, *session); insertErr != nil {
			return insertErr
		}
		importedCount++
		return nil
	})
	if walkErr != nil {
		return importedCount, walkErr
	}
	return importedCount, nil
}

func parseCodexSessionFile(filePath string, projectRoot string) (*importedSession, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	reader := bufio.NewScanner(file)
	reader.Buffer(make([]byte, 1024*1024), 32*1024*1024)

	var (
		meta            codexSessionMeta
		session         importedSession
		metaLoaded      bool
		firstUserPrompt string
	)

	for reader.Scan() {
		lineText := strings.TrimSpace(reader.Text())
		if lineText == "" {
			continue
		}

		var line codexLogLine
		if err := json.Unmarshal([]byte(lineText), &line); err != nil {
			continue
		}

		if !metaLoaded {
			if line.Type != "session_meta" {
				return nil, nil
			}
			if err := json.Unmarshal(line.Payload, &meta); err != nil {
				return nil, nil
			}
			cwd := canonicalProjectPath(meta.Cwd)
			if !isPathWithinProject(cwd, projectRoot) {
				return nil, nil
			}

			metaLoaded = true
			session.ExternalSessionID = strings.TrimSpace(meta.ID)
			session.CreatedAt = pickTime(line.Timestamp, meta.Timestamp)
			session.LastActivityAt = session.CreatedAt
			continue
		}

		if line.Type == "response_item" {
			var item codexResponseItemPayload
			if err := json.Unmarshal(line.Payload, &item); err != nil {
				continue
			}
			if item.Type != "function_call" || item.Name != "shell_command" {
				continue
			}
			command := parseShellCommandFromArguments(item.Arguments)
			if command == "" {
				command = "Running command"
			} else {
				command = fmt.Sprintf("Running command\n%s", command)
			}
			createdAt := pickTime(line.Timestamp, session.CreatedAt)
			session.LastActivityAt = maxISOTime(session.LastActivityAt, createdAt)
			appendImportedMessage(&session, importedMessage{
				Sender:    domain.SenderSystem,
				Content:   command,
				CreatedAt: createdAt,
			})
			continue
		}

		if line.Type != "event_msg" {
			continue
		}

		var payload codexEventPayload
		if err := json.Unmarshal(line.Payload, &payload); err != nil {
			continue
		}

		if payload.Type == "patch_apply_end" {
			var patch codexPatchApplyPayload
			if err := json.Unmarshal(line.Payload, &patch); err == nil {
				edited := len(patch.Changes)
				if edited > 0 {
					createdAt := pickTime(line.Timestamp, session.CreatedAt)
					session.LastActivityAt = maxISOTime(session.LastActivityAt, createdAt)
					label := "files"
					if edited == 1 {
						label = "file"
					}
					appendImportedMessage(&session, importedMessage{
						Sender:    domain.SenderSystem,
						Content:   fmt.Sprintf("Edited %d %s", edited, label),
						CreatedAt: createdAt,
					})
				}
			}
			continue
		}

		var sender domain.SenderType
		switch payload.Type {
		case "user_message":
			sender = domain.SenderUser
		case "agent_message":
			sender = domain.SenderAssistant
		default:
			continue
		}

		content := strings.TrimSpace(payload.Message)
		if content == "" {
			continue
		}

		createdAt := pickTime(line.Timestamp, session.CreatedAt)
		session.LastActivityAt = maxISOTime(session.LastActivityAt, createdAt)
		if sender == domain.SenderUser && firstUserPrompt == "" {
			firstUserPrompt = content
		}

		appendImportedMessage(&session, importedMessage{
			Sender:    sender,
			Content:   content,
			CreatedAt: createdAt,
		})
	}
	if err := reader.Err(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if !metaLoaded || session.ExternalSessionID == "" {
		return nil, nil
	}

	title := shortenSingleLine(firstUserPrompt, 72)
	if title == "" {
		shortID := session.ExternalSessionID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		title = fmt.Sprintf("Codex %s", shortID)
	}
	session.Title = title
	if session.CreatedAt == "" {
		session.CreatedAt = util.NowISO()
	}
	if session.LastActivityAt == "" {
		session.LastActivityAt = session.CreatedAt
	}
	return &session, nil
}

func appendImportedMessage(session *importedSession, msg importedMessage) {
	session.Messages = append(session.Messages, msg)
	if len(session.Messages) > codexImportedMessageLimit {
		session.Messages = session.Messages[len(session.Messages)-codexImportedMessageLimit:]
	}
}

func parseShellCommandFromArguments(arguments string) string {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return ""
	}
	var parsed codexShellCommandArguments
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Command)
}

func (s *ProjectService) sessionIDByExternalID(
	ctx context.Context,
	projectID string,
	tool domain.AgentTool,
	externalID string,
) (string, error) {
	var sessionID string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id
		FROM sessions
		WHERE project_id = ? AND tool = ? AND external_session_id = ?
		ORDER BY created_at DESC
		LIMIT 1`,
		projectID,
		tool,
		externalID,
	).Scan(&sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return sessionID, nil
}

func (s *ProjectService) insertImportedSession(
	ctx context.Context,
	projectID string,
	tool domain.AgentTool,
	session importedSession,
) error {
	now := util.NowISO()
	createdAt := pickTime(session.CreatedAt, now)
	lastActivityAt := pickTime(session.LastActivityAt, createdAt)
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = "Imported Session"
	}

	sessionID := uuid.NewString()
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO sessions(id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,NULL)`,
		sessionID,
		projectID,
		nil,
		nil,
		tool,
		session.ExternalSessionID,
		title,
		domain.SessionIdle,
		lastActivityAt,
		createdAt,
		lastActivityAt,
	)
	if err != nil {
		return err
	}
	return nil
}

func (s *ProjectService) updateImportedSessionMeta(
	ctx context.Context,
	sessionID string,
	session importedSession,
) error {
	now := util.NowISO()
	lastActivityAt := pickTime(session.LastActivityAt, now)
	_, err := s.DB.ExecContext(ctx, `
		UPDATE sessions
		SET last_activity_at = CASE
				WHEN last_activity_at > ? THEN last_activity_at
				ELSE ?
			END,
		    updated_at = CASE
				WHEN last_activity_at > ? THEN updated_at
				ELSE ?
			END
		WHERE id = ?`,
		lastActivityAt,
		lastActivityAt,
		lastActivityAt,
		now,
		sessionID,
	)
	return err
}

func (s *ProjectService) findProjectByWorkspacePath(ctx context.Context, workspacePath string) (domain.Project, error) {
	target := canonicalProjectPath(workspacePath)
	if target == "" {
		return domain.Project{}, ErrNotFound
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, name, source_type, source_uri, workspace_path, created_at, updated_at, deleted_at
		FROM projects
		ORDER BY updated_at DESC`)
	if err != nil {
		return domain.Project{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var p domain.Project
		var deletedAt sql.NullString
		if err := rows.Scan(
			&p.ID,
			&p.Name,
			&p.SourceType,
			&p.SourceURI,
			&p.WorkspacePath,
			&p.CreatedAt,
			&p.UpdatedAt,
			&deletedAt,
		); err != nil {
			return domain.Project{}, err
		}
		if canonicalProjectPath(p.WorkspacePath) == target {
			return p, nil
		}
	}
	if err := rows.Err(); err != nil {
		return domain.Project{}, err
	}
	return domain.Project{}, ErrNotFound
}

func loadCodexHistoryForWorkspaceAndExternalID(workspacePath string, externalSessionID string) ([]domain.Message, error) {
	root := canonicalProjectPath(workspacePath)
	if root == "" || strings.TrimSpace(externalSessionID) == "" {
		return nil, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil
	}
	sessionsRoot := filepath.Join(home, ".codex", "sessions")
	if _, statErr := os.Stat(sessionsRoot); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, nil
		}
		return nil, statErr
	}

	target := strings.TrimSpace(externalSessionID)
	var result []domain.Message
	walkErr := filepath.WalkDir(sessionsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".jsonl") {
			return nil
		}
		session, parseErr := parseCodexSessionFile(path, root)
		if parseErr != nil || session == nil {
			return nil
		}
		if session.ExternalSessionID != target {
			return nil
		}
		result = make([]domain.Message, 0, len(session.Messages))
		for i, m := range session.Messages {
			result = append(result, domain.Message{
				ID:           fmt.Sprintf("external:%s:%s:%06d", target, m.CreatedAt, i+1),
				SessionID:    "",
				SenderType:   m.Sender,
				Content:      m.Content,
				MetadataJSON: "{}",
				CreatedAt:    pickTime(m.CreatedAt, session.LastActivityAt),
			})
		}
		return io.EOF
	})
	if walkErr != nil && !errors.Is(walkErr, io.EOF) {
		return nil, walkErr
	}
	return result, nil
}

func deleteCodexSessionFilesForWorkspaceAndExternalID(workspacePath string, externalSessionID string) (int, error) {
	root := canonicalProjectPath(workspacePath)
	target := strings.TrimSpace(externalSessionID)
	if root == "" || target == "" || strings.HasPrefix(target, "codex-pending-") {
		return 0, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return 0, nil
	}
	sessionsRoot := filepath.Join(home, ".codex", "sessions")
	if _, statErr := os.Stat(sessionsRoot); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return 0, nil
		}
		return 0, statErr
	}

	deleted := 0
	walkErr := filepath.WalkDir(sessionsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".jsonl") {
			return nil
		}

		session, parseErr := parseCodexSessionFile(path, root)
		if parseErr != nil || session == nil {
			return nil
		}
		if session.ExternalSessionID != target {
			return nil
		}
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return removeErr
		}
		deleted++
		return nil
	})
	if walkErr != nil {
		return deleted, walkErr
	}
	return deleted, nil
}

func canonicalProjectPath(path string) string {
	clean := normalizeWorkspacePath(path)
	if clean == "" {
		return ""
	}
	if abs, err := filepath.Abs(clean); err == nil {
		clean = filepath.Clean(abs)
	}
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return clean
}

func isPathWithinProject(path, projectRoot string) bool {
	if path == "" || projectRoot == "" {
		return false
	}
	if path == projectRoot {
		return true
	}
	rel, err := filepath.Rel(projectRoot, path)
	if err != nil {
		return false
	}
	rel = filepath.Clean(rel)
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func pickTime(primary, fallback string) string {
	if strings.TrimSpace(primary) != "" {
		return primary
	}
	return fallback
}

func maxISOTime(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if b > a {
		return b
	}
	return a
}

func shortenSingleLine(text string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	flat := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if flat == "" {
		return ""
	}
	runes := []rune(flat)
	if len(runes) <= maxRunes {
		return flat
	}
	return string(runes[:maxRunes]) + "..."
}
