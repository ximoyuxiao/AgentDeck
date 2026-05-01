package service

import (
	"database/sql"

	"agentdeck/sidecar/internal/adapters"
	"agentdeck/sidecar/internal/db"
)

type Services struct {
	Projects *ProjectService
	Teams    *TeamService
	Members  *MemberService
	Sessions *SessionService
	Diffs    *DiffService
}

func NewServices(store *db.Store, adapterRegistry *adapters.Registry) *Services {
	diffService := &DiffService{
		DB: store.DB,
	}
	sessionService := &SessionService{
		DB:       store.DB,
		Adapters: adapterRegistry,
		Diffs:    diffService,
	}
	teamService := &TeamService{
		DB: store.DB,
	}
	memberService := &MemberService{
		DB:       store.DB,
		Sessions: sessionService,
	}

	return &Services{
		Projects: &ProjectService{DB: store.DB},
		Teams:    teamService,
		Members:  memberService,
		Sessions: sessionService,
		Diffs:    diffService,
	}
}

func nullString(s *string) sql.NullString {
	if s == nil || *s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}
