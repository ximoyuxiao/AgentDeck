package service

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/domain"
	"agentdeck/sidecar/internal/util"
)

var gitProgressPattern = regexp.MustCompile(`(\d+)%`)

type ImportFailure struct {
	Code    string
	Message string
}

func (e *ImportFailure) Error() string {
	return e.Message
}

type ProjectService struct {
	DB *sql.DB
}

type CreateProjectInput struct {
	Name          string                   `json:"name"`
	SourceType    domain.ProjectSourceType `json:"source_type"`
	SourceURI     string                   `json:"source_uri"`
	WorkspacePath string                   `json:"workspace_path"`
}

type ImportProjectInput struct {
	Name          string                   `json:"name"`
	SourceType    domain.ProjectSourceType `json:"source_type"`
	SourceURI     string                   `json:"source_uri"`
	WorkspacePath string                   `json:"workspace_path"`
	SSHProfile    *struct {
		Host      string `json:"host"`
		Port      int    `json:"port"`
		Username  string `json:"username"`
		AuthType  string `json:"auth_type"`
		SecretRef string `json:"secret_ref"`
	} `json:"ssh_profile"`
}

type UpdateProjectWorkspaceInput struct {
	WorkspacePath string `json:"workspace_path"`
}

func validateSourceType(sourceType domain.ProjectSourceType) error {
	switch sourceType {
	case domain.ProjectSourceLocal, domain.ProjectSourceGit, domain.ProjectSourceSSH:
		return nil
	default:
		return fmt.Errorf("invalid source_type: %s", sourceType)
	}
}

func normalizeWorkspacePath(in string) string {
	trimmed := strings.TrimSpace(in)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

func (s *ProjectService) Create(ctx context.Context, in CreateProjectInput) (domain.Project, error) {
	if err := validateSourceType(in.SourceType); err != nil {
		return domain.Project{}, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return domain.Project{}, fmt.Errorf("name is required")
	}

	workspacePath := normalizeWorkspacePath(in.WorkspacePath)
	if workspacePath == "" {
		return domain.Project{}, fmt.Errorf("workspace_path is required")
	}
	if in.SourceType != domain.ProjectSourceLocal && strings.TrimSpace(in.SourceURI) == "" {
		return domain.Project{}, fmt.Errorf("source_uri is required for non-local project")
	}

	now := util.NowISO()
	out := domain.Project{
		ID:            uuid.NewString(),
		Name:          strings.TrimSpace(in.Name),
		SourceType:    in.SourceType,
		SourceURI:     strings.TrimSpace(in.SourceURI),
		WorkspacePath: workspacePath,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO projects(id, name, source_type, source_uri, workspace_path, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?)`,
		out.ID, out.Name, out.SourceType, out.SourceURI, out.WorkspacePath, out.CreatedAt, out.UpdatedAt,
	)
	return out, err
}

func (s *ProjectService) Import(ctx context.Context, in ImportProjectInput) (domain.Project, error) {
	job, err := s.ImportStart(ctx, in)
	if err != nil {
		return domain.Project{}, err
	}

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	timeout := time.NewTimer(30 * time.Minute)
	defer timeout.Stop()

	for {
		select {
		case <-ctx.Done():
			return domain.Project{}, ctx.Err()
		case <-timeout.C:
			return domain.Project{}, &ImportFailure{
				Code:    "IMPORT_TIMEOUT",
				Message: "import timeout",
			}
		case <-ticker.C:
			current, err := s.ImportStatus(ctx, job.ID)
			if err != nil {
				return domain.Project{}, err
			}
			switch current.Status {
			case domain.ImportJobSucceeded:
				if current.ResultProjectID == nil {
					return domain.Project{}, errors.New("import finished without project id")
				}
				return s.GetByID(ctx, *current.ResultProjectID)
			case domain.ImportJobFailed:
				code := "IMPORT_FAILED"
				if current.ErrorCode != nil && *current.ErrorCode != "" {
					code = *current.ErrorCode
				}
				message := "import failed"
				if current.ErrorMessage != nil && *current.ErrorMessage != "" {
					message = *current.ErrorMessage
				}
				return domain.Project{}, &ImportFailure{Code: code, Message: message}
			}
		}
	}
}

func (s *ProjectService) ImportStart(ctx context.Context, in ImportProjectInput) (domain.ImportJob, error) {
	if err := validateSourceType(in.SourceType); err != nil {
		return domain.ImportJob{}, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return domain.ImportJob{}, errors.New("name is required")
	}
	if normalizeWorkspacePath(in.WorkspacePath) == "" {
		return domain.ImportJob{}, errors.New("workspace_path is required")
	}
	if in.SourceType != domain.ProjectSourceLocal && strings.TrimSpace(in.SourceURI) == "" {
		return domain.ImportJob{}, errors.New("source_uri is required for non-local project")
	}

	now := util.NowISO()
	inputJSON, _ := json.Marshal(in)
	out := domain.ImportJob{
		ID:        uuid.NewString(),
		Status:    domain.ImportJobPending,
		Percent:   0,
		Stage:     "queued",
		CreatedAt: now,
		UpdatedAt: now,
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO import_jobs(id, status, percent, stage, error_code, error_message, input_json, result_project_id, created_at, updated_at)
		VALUES(?,?,?,?,NULL,NULL,?,?,?,?)`,
		out.ID,
		out.Status,
		out.Percent,
		out.Stage,
		string(inputJSON),
		nil,
		out.CreatedAt,
		out.UpdatedAt,
	)
	if err != nil {
		return domain.ImportJob{}, err
	}

	go s.runImportJob(out.ID, in)
	return out, nil
}

func (s *ProjectService) ImportStatus(ctx context.Context, jobID string) (domain.ImportJob, error) {
	var job domain.ImportJob
	var errorCode, errorMessage, resultProjectID sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, status, percent, stage, error_code, error_message, result_project_id, created_at, updated_at
		FROM import_jobs
		WHERE id = ?`, jobID).
		Scan(
			&job.ID,
			&job.Status,
			&job.Percent,
			&job.Stage,
			&errorCode,
			&errorMessage,
			&resultProjectID,
			&job.CreatedAt,
			&job.UpdatedAt,
		)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ImportJob{}, ErrNotFound
		}
		return domain.ImportJob{}, err
	}
	if errorCode.Valid {
		job.ErrorCode = &errorCode.String
	}
	if errorMessage.Valid {
		job.ErrorMessage = &errorMessage.String
	}
	if resultProjectID.Valid {
		job.ResultProjectID = &resultProjectID.String
	}
	return job, nil
}

func (s *ProjectService) runImportJob(jobID string, in ImportProjectInput) {
	ctx := context.Background()

	updateProgress := func(percent int, stage string) {
		_ = s.updateJobProgress(ctx, jobID, percent, stage)
	}
	fail := func(code, message string) {
		_ = s.finishJobFailure(ctx, jobID, code, message)
	}

	_ = s.updateJobProgress(ctx, jobID, 1, "starting")

	project, err := s.performImport(ctx, in, updateProgress)
	if err != nil {
		var failure *ImportFailure
		if errors.As(err, &failure) {
			fail(failure.Code, failure.Message)
			return
		}
		fail("IMPORT_FAILED", err.Error())
		return
	}
	_ = s.finishJobSuccess(ctx, jobID, project.ID)
}

func (s *ProjectService) performImport(
	ctx context.Context,
	in ImportProjectInput,
	updateProgress func(percent int, stage string),
) (domain.Project, error) {
	switch in.SourceType {
	case domain.ProjectSourceLocal:
		return s.importLocal(ctx, in, updateProgress)
	case domain.ProjectSourceGit:
		return s.importGit(ctx, in, updateProgress)
	case domain.ProjectSourceSSH:
		return s.importSSH(ctx, in, updateProgress)
	default:
		return domain.Project{}, &ImportFailure{
			Code:    "INVALID_SOURCE_TYPE",
			Message: fmt.Sprintf("invalid source type: %s", in.SourceType),
		}
	}
}

func (s *ProjectService) importLocal(
	ctx context.Context,
	in ImportProjectInput,
	updateProgress func(percent int, stage string),
) (domain.Project, error) {
	updateProgress(10, "validating local workspace")

	workspacePath := normalizeWorkspacePath(in.WorkspacePath)
	info, err := os.Stat(workspacePath)
	if err != nil {
		return domain.Project{}, &ImportFailure{
			Code:    "LOCAL_PATH_NOT_FOUND",
			Message: fmt.Sprintf("workspace path not found: %s", workspacePath),
		}
	}
	if !info.IsDir() {
		return domain.Project{}, &ImportFailure{
			Code:    "LOCAL_PATH_NOT_DIR",
			Message: "workspace_path must be a directory",
		}
	}

	sourceType := domain.ProjectSourceLocal
	sourceURI := ""
	if s.hasGitMetadata(workspacePath) {
		sourceType = domain.ProjectSourceGit
		sourceURI = workspacePath
	}

	// Re-importing the same workspace should reuse the existing project so
	// previously created sessions remain visible.
	existing, err := s.findProjectByWorkspacePath(ctx, workspacePath)
	if err == nil {
		now := util.NowISO()
		_, updateErr := s.DB.ExecContext(ctx, `
			UPDATE projects
			SET name = ?, source_type = ?, source_uri = ?, updated_at = ?, deleted_at = NULL
			WHERE id = ?`,
			strings.TrimSpace(in.Name),
			sourceType,
			sourceURI,
			now,
			existing.ID,
		)
		if updateErr != nil {
			return domain.Project{}, updateErr
		}
		updateProgress(100, "completed")
		return s.GetByID(ctx, existing.ID)
	}
	if !errors.Is(err, ErrNotFound) {
		return domain.Project{}, err
	}

	updateProgress(90, "creating project record")
	project, err := s.Create(ctx, CreateProjectInput{
		Name:          in.Name,
		SourceType:    sourceType,
		SourceURI:     sourceURI,
		WorkspacePath: workspacePath,
	})
	if err != nil {
		return domain.Project{}, err
	}
	updateProgress(100, "completed")
	return project, nil
}

func (s *ProjectService) importGit(
	ctx context.Context,
	in ImportProjectInput,
	updateProgress func(percent int, stage string),
) (domain.Project, error) {
	if strings.TrimSpace(in.SourceURI) == "" {
		return domain.Project{}, &ImportFailure{
			Code:    "GIT_SOURCE_REQUIRED",
			Message: "source_uri is required for git import",
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		return domain.Project{}, &ImportFailure{
			Code:    "GIT_NOT_FOUND",
			Message: "git binary not found in PATH",
		}
	}

	workspacePath := normalizeWorkspacePath(in.WorkspacePath)
	if workspacePath == "" {
		return domain.Project{}, &ImportFailure{
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace_path is required",
		}
	}

	updateProgress(5, "checking target directory")
	if info, err := os.Stat(workspacePath); err == nil && info.IsDir() {
		entries, readErr := os.ReadDir(workspacePath)
		if readErr != nil {
			return domain.Project{}, &ImportFailure{
				Code:    "WORKSPACE_NOT_ACCESSIBLE",
				Message: readErr.Error(),
			}
		}
		if len(entries) > 0 {
			return domain.Project{}, &ImportFailure{
				Code:    "WORKSPACE_NOT_EMPTY",
				Message: "workspace_path must be empty for git clone",
			}
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return domain.Project{}, &ImportFailure{
			Code:    "WORKSPACE_NOT_ACCESSIBLE",
			Message: err.Error(),
		}
	}
	if err := os.MkdirAll(filepath.Dir(workspacePath), 0o755); err != nil {
		return domain.Project{}, &ImportFailure{
			Code:    "WORKSPACE_CREATE_FAILED",
			Message: err.Error(),
		}
	}

	updateProgress(10, "cloning repository")
	cmd := exec.CommandContext(ctx, "git", "clone", "--progress", in.SourceURI, workspacePath)
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()

	if err := cmd.Start(); err != nil {
		return domain.Project{}, &ImportFailure{
			Code:    "GIT_CLONE_START_FAILED",
			Message: err.Error(),
		}
	}

	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		s.consumeGitProgress(stderr, updateProgress)
	}()
	go io.Copy(io.Discard, stdout)

	if err := cmd.Wait(); err != nil {
		<-progressDone
		return domain.Project{}, &ImportFailure{
			Code:    "GIT_CLONE_FAILED",
			Message: err.Error(),
		}
	}
	<-progressDone

	updateProgress(95, "creating project record")
	project, err := s.Create(ctx, CreateProjectInput{
		Name:          in.Name,
		SourceType:    domain.ProjectSourceGit,
		SourceURI:     strings.TrimSpace(in.SourceURI),
		WorkspacePath: workspacePath,
	})
	if err != nil {
		return domain.Project{}, err
	}
	updateProgress(100, "completed")
	return project, nil
}

func (s *ProjectService) importSSH(
	ctx context.Context,
	in ImportProjectInput,
	updateProgress func(percent int, stage string),
) (domain.Project, error) {
	workspacePath := normalizeWorkspacePath(in.WorkspacePath)
	if workspacePath == "" {
		return domain.Project{}, &ImportFailure{
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace_path is required",
		}
	}
	updateProgress(10, "validating ssh uri")

	target, err := util.ParseSSHHost(in.SourceURI)
	if err != nil {
		return domain.Project{}, &ImportFailure{
			Code:    "SSH_URI_INVALID",
			Message: err.Error(),
		}
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		return domain.Project{}, &ImportFailure{
			Code:    "SSH_NOT_FOUND",
			Message: "ssh binary not found in PATH",
		}
	}
	updateProgress(40, "checking ssh connectivity")

	check := exec.CommandContext(
		ctx,
		"ssh",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=8",
		target,
		"echo",
		"ok",
	)
	output, err := check.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(output))
		if msg == "" {
			msg = err.Error()
		}
		return domain.Project{}, &ImportFailure{
			Code:    "SSH_CONNECT_FAILED",
			Message: msg,
		}
	}

	updateProgress(85, "creating project record")
	project, err := s.Create(ctx, CreateProjectInput{
		Name:          in.Name,
		SourceType:    domain.ProjectSourceSSH,
		SourceURI:     strings.TrimSpace(in.SourceURI),
		WorkspacePath: workspacePath,
	})
	if err != nil {
		return domain.Project{}, err
	}

	if in.SSHProfile != nil {
		now := util.NowISO()
		_, err = s.DB.ExecContext(ctx, `
			INSERT INTO ssh_profiles(id, host, port, username, auth_type, secret_ref, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?)`,
			uuid.NewString(),
			strings.TrimSpace(in.SSHProfile.Host),
			in.SSHProfile.Port,
			strings.TrimSpace(in.SSHProfile.Username),
			strings.TrimSpace(in.SSHProfile.AuthType),
			strings.TrimSpace(in.SSHProfile.SecretRef),
			now,
			now,
		)
		if err != nil {
			return domain.Project{}, err
		}
	}

	updateProgress(100, "completed")
	return project, nil
}

func (s *ProjectService) consumeGitProgress(stderr io.Reader, updateProgress func(percent int, stage string)) {
	scanner := bufio.NewScanner(stderr)
	scanner.Split(scanCRLF)
	currentPercent := 10
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		percent, stage, ok := parseGitProgressLine(line)
		if !ok {
			continue
		}
		if percent < currentPercent {
			percent = currentPercent
		}
		currentPercent = percent
		updateProgress(percent, stage)
	}
}

func parseGitProgressLine(line string) (int, string, bool) {
	match := gitProgressPattern.FindStringSubmatch(line)
	if len(match) < 2 {
		return 0, "", false
	}
	value := 0
	fmt.Sscanf(match[1], "%d", &value)

	switch {
	case strings.Contains(line, "Receiving objects"):
		return 10 + value*70/100, "receiving objects", true
	case strings.Contains(line, "Resolving deltas"):
		return 80 + value*15/100, "resolving deltas", true
	case strings.Contains(line, "Checking out files"):
		return 95 + value*4/100, "checking out files", true
	default:
		return value, "cloning", true
	}
}

func scanCRLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] == '\n' || data[i] == '\r' {
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func (s *ProjectService) hasGitMetadata(workspacePath string) bool {
	gitPath := filepath.Join(workspacePath, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return false
	}
	return info.IsDir() || !info.IsDir()
}

func (s *ProjectService) updateJobProgress(ctx context.Context, jobID string, percent int, stage string) error {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	_, err := s.DB.ExecContext(ctx, `
		UPDATE import_jobs
		SET status = ?,
		    percent = CASE WHEN percent > ? THEN percent ELSE ? END,
		    stage = ?,
		    updated_at = ?
		WHERE id = ?`,
		domain.ImportJobRunning,
		percent,
		percent,
		stage,
		util.NowISO(),
		jobID,
	)
	return err
}

func (s *ProjectService) finishJobFailure(ctx context.Context, jobID, code, message string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE import_jobs
		SET status = ?, percent = ?, stage = ?, error_code = ?, error_message = ?, updated_at = ?
		WHERE id = ?`,
		domain.ImportJobFailed,
		100,
		"failed",
		code,
		message,
		util.NowISO(),
		jobID,
	)
	return err
}

func (s *ProjectService) finishJobSuccess(ctx context.Context, jobID, projectID string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE import_jobs
		SET status = ?, percent = ?, stage = ?, result_project_id = ?, updated_at = ?
		WHERE id = ?`,
		domain.ImportJobSucceeded,
		100,
		"completed",
		projectID,
		util.NowISO(),
		jobID,
	)
	return err
}

func (s *ProjectService) GetByID(ctx context.Context, projectID string) (domain.Project, error) {
	var out domain.Project
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, name, source_type, source_uri, workspace_path, created_at, updated_at
		FROM projects
		WHERE id = ? AND deleted_at IS NULL`, projectID).
		Scan(
			&out.ID,
			&out.Name,
			&out.SourceType,
			&out.SourceURI,
			&out.WorkspacePath,
			&out.CreatedAt,
			&out.UpdatedAt,
		)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Project{}, ErrNotFound
		}
		return domain.Project{}, err
	}
	return out, nil
}

func (s *ProjectService) UpdateWorkspace(ctx context.Context, projectID string, in UpdateProjectWorkspaceInput) (domain.Project, error) {
	workspacePath := normalizeWorkspacePath(in.WorkspacePath)
	if workspacePath == "" {
		return domain.Project{}, fmt.Errorf("workspace_path is required")
	}
	info, err := os.Stat(workspacePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return domain.Project{}, fmt.Errorf("workspace_path does not exist")
		}
		return domain.Project{}, err
	}
	if !info.IsDir() {
		return domain.Project{}, fmt.Errorf("workspace_path must be a directory")
	}

	now := util.NowISO()
	res, err := s.DB.ExecContext(ctx, `
		UPDATE projects
		SET workspace_path = ?, updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`,
		workspacePath,
		now,
		projectID,
	)
	if err != nil {
		return domain.Project{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return domain.Project{}, err
	}
	if affected == 0 {
		return domain.Project{}, ErrNotFound
	}
	return s.GetByID(ctx, projectID)
}

func (s *ProjectService) Delete(ctx context.Context, projectID string) error {
	if strings.TrimSpace(projectID) == "" {
		return fmt.Errorf("project_id is required")
	}
	now := util.NowISO()
	res, err := s.DB.ExecContext(ctx, `
		UPDATE projects
		SET deleted_at = ?, updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`,
		now,
		now,
		projectID,
	)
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

func (s *ProjectService) List(ctx context.Context) ([]domain.Project, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, name, source_type, source_uri, workspace_path, created_at, updated_at
		FROM projects
		WHERE deleted_at IS NULL
		ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Project, 0)
	for rows.Next() {
		var p domain.Project
		if err := rows.Scan(
			&p.ID,
			&p.Name,
			&p.SourceType,
			&p.SourceURI,
			&p.WorkspacePath,
			&p.CreatedAt,
			&p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *ProjectService) ListTeams(ctx context.Context, projectID string) ([]domain.Team, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, project_id, name, description, forked_from_team_id, created_at, updated_at
		FROM teams
		WHERE project_id = ?
		  AND EXISTS (SELECT 1 FROM projects WHERE id = ? AND deleted_at IS NULL)
		ORDER BY created_at DESC`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Team, 0)
	for rows.Next() {
		var t domain.Team
		var forked sql.NullString
		if err := rows.Scan(
			&t.ID,
			&t.ProjectID,
			&t.Name,
			&t.Description,
			&forked,
			&t.CreatedAt,
			&t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if forked.Valid {
			t.ForkedFromTeamID = &forked.String
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *ProjectService) ListSessions(ctx context.Context, projectID string) ([]domain.Session, error) {
	if _, err := s.GetByID(ctx, projectID); err != nil {
		return nil, err
	}

	// Best effort: always refresh external agent sessions (for example Codex)
	// from tool-owned history files before querying local index.
	_ = s.syncExternalSessionsByProject(ctx, projectID)

	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions
		WHERE project_id = ? AND deleted_at IS NULL
		ORDER BY last_activity_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Session, 0)
	for rows.Next() {
		var sRow domain.Session
		var teamID, memberID, deletedAt sql.NullString
		if err := rows.Scan(
			&sRow.ID,
			&sRow.ProjectID,
			&teamID,
			&memberID,
			&sRow.Tool,
			&sRow.ExternalSessionID,
			&sRow.Title,
			&sRow.Status,
			&sRow.LastActivityAt,
			&sRow.CreatedAt,
			&sRow.UpdatedAt,
			&deletedAt,
		); err != nil {
			return nil, err
		}
		if teamID.Valid {
			sRow.TeamID = &teamID.String
		}
		if memberID.Valid {
			sRow.MemberID = &memberID.String
		}
		if deletedAt.Valid {
			sRow.DeletedAt = &deletedAt.String
		}
		out = append(out, sRow)
	}
	return out, rows.Err()
}
