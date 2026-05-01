package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/domain"
	"agentdeck/sidecar/internal/util"
)

type MemberService struct {
	DB       *sql.DB
	Sessions *SessionService
}

type CreateMemberInput struct {
	TeamID      string                    `json:"team_id"`
	Name        string                    `json:"name"`
	RoleName    string                    `json:"role_name"`
	RolePrompt  string                    `json:"role_prompt"`
	DefaultTool domain.AgentTool          `json:"default_tool"`
	Permissions *domain.MemberPermissions `json:"permissions"`
}

type UpdateMemberInput struct {
	Name        *string                   `json:"name"`
	RoleName    *string                   `json:"role_name"`
	RolePrompt  *string                   `json:"role_prompt"`
	DefaultTool *domain.AgentTool         `json:"default_tool"`
	Permissions *domain.MemberPermissions `json:"permissions"`
}

type SendRequirementInput struct {
	Content string            `json:"content"`
	Title   string            `json:"title"`
	Tool    *domain.AgentTool `json:"tool"`
}

func (s *MemberService) Create(ctx context.Context, in CreateMemberInput) (domain.Member, error) {
	if strings.TrimSpace(in.TeamID) == "" {
		return domain.Member{}, fmt.Errorf("team_id is required")
	}
	if strings.TrimSpace(in.Name) == "" {
		return domain.Member{}, fmt.Errorf("name is required")
	}
	if strings.TrimSpace(in.RoleName) == "" {
		return domain.Member{}, fmt.Errorf("role_name is required")
	}

	permissions := defaultMemberPermissions()
	if in.Permissions != nil {
		permissions = normalizeMemberPermissions(*in.Permissions)
	}
	if !allowsTool(permissions, in.DefaultTool) {
		return domain.Member{}, fmt.Errorf("default_tool is not allowed by member permissions")
	}

	now := util.NowISO()
	out := domain.Member{
		ID:          uuid.NewString(),
		TeamID:      strings.TrimSpace(in.TeamID),
		Name:        strings.TrimSpace(in.Name),
		RoleName:    strings.TrimSpace(in.RoleName),
		RolePrompt:  in.RolePrompt,
		DefaultTool: in.DefaultTool,
		Permissions: permissions,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO members(id, team_id, name, role_name, role_prompt, default_tool, permissions_json, primary_session_id, created_at, updated_at, deleted_at)
		VALUES(?,?,?,?,?,?,?,NULL,?,?,NULL)`,
		out.ID,
		out.TeamID,
		out.Name,
		out.RoleName,
		out.RolePrompt,
		out.DefaultTool,
		encodeMemberPermissions(out.Permissions),
		now,
		now,
	)
	if err != nil {
		return domain.Member{}, err
	}

	primarySession, err := s.Sessions.EnsurePrimarySessionForMember(ctx, out)
	if err != nil {
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM members WHERE id = ?`, out.ID)
		return domain.Member{}, err
	}
	out.PrimarySessionID = &primarySession.ID
	out.UpdatedAt = util.NowISO()
	return out, nil
}

func (s *MemberService) Get(ctx context.Context, memberID string) (domain.Member, error) {
	var out domain.Member
	var permissionsJSON string
	var primarySessionID, deletedAt sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, team_id, name, role_name, role_prompt, default_tool, permissions_json, primary_session_id, created_at, updated_at, deleted_at
		FROM members WHERE id = ?`, memberID).Scan(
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
	if err != nil {
		return out, err
	}
	out.Permissions = decodeMemberPermissions(permissionsJSON)
	if primarySessionID.Valid {
		out.PrimarySessionID = &primarySessionID.String
	}
	if deletedAt.Valid {
		out.DeletedAt = &deletedAt.String
	}
	return out, nil
}

func (s *MemberService) Update(ctx context.Context, memberID string, in UpdateMemberInput) (domain.Member, error) {
	current, err := s.Get(ctx, memberID)
	if err != nil {
		return domain.Member{}, err
	}

	if in.Name != nil {
		current.Name = strings.TrimSpace(*in.Name)
	}
	if in.RoleName != nil {
		current.RoleName = strings.TrimSpace(*in.RoleName)
	}
	if in.RolePrompt != nil {
		current.RolePrompt = *in.RolePrompt
	}
	if in.DefaultTool != nil {
		current.DefaultTool = *in.DefaultTool
	}
	if in.Permissions != nil {
		current.Permissions = normalizeMemberPermissions(*in.Permissions)
	}
	if !allowsTool(current.Permissions, current.DefaultTool) {
		return domain.Member{}, fmt.Errorf("default_tool is not allowed by member permissions")
	}
	current.UpdatedAt = util.NowISO()

	_, err = s.DB.ExecContext(ctx, `
		UPDATE members
		SET name = ?, role_name = ?, role_prompt = ?, default_tool = ?, permissions_json = ?, updated_at = ?
		WHERE id = ?`,
		current.Name,
		current.RoleName,
		current.RolePrompt,
		current.DefaultTool,
		encodeMemberPermissions(current.Permissions),
		current.UpdatedAt,
		memberID,
	)
	if err != nil {
		return domain.Member{}, err
	}
	return current, nil
}

func (s *MemberService) Delete(ctx context.Context, memberID string) error {
	member, err := s.Get(ctx, memberID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if member.DeletedAt != nil {
		return ErrNotFound
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT id
		FROM sessions
		WHERE member_id = ? AND deleted_at IS NULL
		ORDER BY created_at DESC`, memberID)
	if err != nil {
		return err
	}
	defer rows.Close()

	sessionIDs := make([]string, 0, 4)
	for rows.Next() {
		var sessionID string
		if scanErr := rows.Scan(&sessionID); scanErr != nil {
			return scanErr
		}
		sessionIDs = append(sessionIDs, sessionID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, sessionID := range sessionIDs {
		if deleteErr := s.Sessions.Delete(ctx, sessionID); deleteErr != nil && !errors.Is(deleteErr, ErrNotFound) {
			return deleteErr
		}
	}

	now := util.NowISO()
	res, err := s.DB.ExecContext(ctx, `
		UPDATE members
		SET deleted_at = ?, primary_session_id = NULL, updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`, now, now, memberID)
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

func (s *MemberService) SendRequirement(ctx context.Context, memberID string, in SendRequirementInput) (domain.Session, error) {
	if strings.TrimSpace(in.Content) == "" {
		return domain.Session{}, fmt.Errorf("content is required")
	}
	member, err := s.Get(ctx, memberID)
	if err != nil {
		return domain.Session{}, err
	}
	if member.DeletedAt != nil {
		return domain.Session{}, fmt.Errorf("member is deleted")
	}
	if !member.Permissions.CanSendMessage {
		return domain.Session{}, fmt.Errorf("permission denied: member cannot send messages")
	}
	if !allowsTool(member.Permissions, member.DefaultTool) {
		return domain.Session{}, fmt.Errorf("permission denied: default tool is not allowed")
	}

	session, err := s.Sessions.EnsurePrimarySessionForMember(ctx, member)
	if err != nil {
		return domain.Session{}, err
	}

	_, err = s.Sessions.SendMessage(ctx, session.ID, SendMessageInput{Content: in.Content})
	if err != nil {
		return domain.Session{}, err
	}
	return session, nil
}
