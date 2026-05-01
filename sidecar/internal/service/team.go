package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/domain"
	"agentdeck/sidecar/internal/util"
)

type TeamService struct {
	DB *sql.DB
}

type CreateTeamInput struct {
	ProjectID   string `json:"project_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ForkTeamInput struct {
	TargetProjectID string `json:"target_project_id"`
	Name            string `json:"name"`
}

func (s *TeamService) Create(ctx context.Context, in CreateTeamInput) (domain.Team, error) {
	if strings.TrimSpace(in.ProjectID) == "" {
		return domain.Team{}, fmt.Errorf("project_id is required")
	}
	if strings.TrimSpace(in.Name) == "" {
		return domain.Team{}, fmt.Errorf("name is required")
	}
	now := util.NowISO()
	out := domain.Team{
		ID:          uuid.NewString(),
		ProjectID:   strings.TrimSpace(in.ProjectID),
		Name:        strings.TrimSpace(in.Name),
		Description: strings.TrimSpace(in.Description),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO teams(id, project_id, name, description, forked_from_team_id, created_at, updated_at)
		VALUES(?,?,?,?,NULL,?,?)`,
		out.ID, out.ProjectID, out.Name, out.Description, out.CreatedAt, out.UpdatedAt,
	)
	return out, err
}

func (s *TeamService) ListMembers(ctx context.Context, teamID string) ([]domain.Member, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, team_id, name, role_name, role_prompt, default_tool, permissions_json, primary_session_id, created_at, updated_at, deleted_at
		FROM members
		WHERE team_id = ? AND deleted_at IS NULL
		ORDER BY created_at DESC`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Member, 0)
	for rows.Next() {
		var m domain.Member
		var permissionsJSON string
		var primarySessionID, deletedAt sql.NullString
		if err := rows.Scan(
			&m.ID,
			&m.TeamID,
			&m.Name,
			&m.RoleName,
			&m.RolePrompt,
			&m.DefaultTool,
			&permissionsJSON,
			&primarySessionID,
			&m.CreatedAt,
			&m.UpdatedAt,
			&deletedAt,
		); err != nil {
			return nil, err
		}
		m.Permissions = decodeMemberPermissions(permissionsJSON)
		if primarySessionID.Valid {
			m.PrimarySessionID = &primarySessionID.String
		}
		if deletedAt.Valid {
			m.DeletedAt = &deletedAt.String
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *TeamService) GetProject(ctx context.Context, teamID string) (domain.Project, error) {
	var project domain.Project
	err := s.DB.QueryRowContext(ctx, `
		SELECT p.id, p.name, p.source_type, p.source_uri, p.workspace_path, p.created_at, p.updated_at
		FROM projects p
		INNER JOIN teams t ON t.project_id = p.id
		WHERE t.id = ? AND p.deleted_at IS NULL`, teamID).
		Scan(
			&project.ID,
			&project.Name,
			&project.SourceType,
			&project.SourceURI,
			&project.WorkspacePath,
			&project.CreatedAt,
			&project.UpdatedAt,
		)
	return project, err
}

func (s *TeamService) Fork(ctx context.Context, sourceTeamID string, in ForkTeamInput) (domain.Team, error) {
	if strings.TrimSpace(in.TargetProjectID) == "" {
		return domain.Team{}, fmt.Errorf("target_project_id is required")
	}
	if strings.TrimSpace(in.Name) == "" {
		return domain.Team{}, fmt.Errorf("name is required")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return domain.Team{}, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var source domain.Team
	var forked sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id, project_id, name, description, forked_from_team_id, created_at, updated_at
		FROM teams WHERE id = ?`, sourceTeamID).
		Scan(
			&source.ID,
			&source.ProjectID,
			&source.Name,
			&source.Description,
			&forked,
			&source.CreatedAt,
			&source.UpdatedAt,
		)
	if err != nil {
		return domain.Team{}, err
	}

	now := util.NowISO()
	newTeam := domain.Team{
		ID:               uuid.NewString(),
		ProjectID:        in.TargetProjectID,
		Name:             strings.TrimSpace(in.Name),
		Description:      source.Description,
		ForkedFromTeamID: &sourceTeamID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO teams(id, project_id, name, description, forked_from_team_id, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?)`,
		newTeam.ID, newTeam.ProjectID, newTeam.Name, newTeam.Description, sourceTeamID, now, now,
	)
	if err != nil {
		return domain.Team{}, err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT name, role_name, role_prompt, default_tool, permissions_json
		FROM members
		WHERE team_id = ? AND deleted_at IS NULL`, sourceTeamID)
	if err != nil {
		return domain.Team{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var name, roleName, rolePrompt string
		var defaultTool domain.AgentTool
		var permissionsJSON string
		if err = rows.Scan(&name, &roleName, &rolePrompt, &defaultTool, &permissionsJSON); err != nil {
			return domain.Team{}, err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO members(id, team_id, name, role_name, role_prompt, default_tool, permissions_json, primary_session_id, created_at, updated_at, deleted_at)
			VALUES(?,?,?,?,?,?,?,NULL,?,?,NULL)`,
			uuid.NewString(), newTeam.ID, name, roleName, rolePrompt, defaultTool, permissionsJSON, now, now,
		)
		if err != nil {
			return domain.Team{}, err
		}
	}
	if err = rows.Err(); err != nil {
		return domain.Team{}, err
	}

	err = tx.Commit()
	if err != nil {
		return domain.Team{}, err
	}
	return newTeam, nil
}
