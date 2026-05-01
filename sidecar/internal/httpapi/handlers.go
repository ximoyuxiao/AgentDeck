package httpapi

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"agentdeck/sidecar/internal/service"
)

func (a *API) createProject(w http.ResponseWriter, r *http.Request) {
	var in service.CreateProjectInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Projects.Create(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) importProject(w http.ResponseWriter, r *http.Request) {
	var in service.ImportProjectInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Projects.Import(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) importProjectStart(w http.ResponseWriter, r *http.Request) {
	var in service.ImportProjectInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Projects.ImportStart(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) importProjectStatus(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "jobId")
	out, err := a.Services.Projects.ImportStatus(r.Context(), jobID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) listProjects(w http.ResponseWriter, r *http.Request) {
	out, err := a.Services.Projects.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) deleteProject(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "projectId")
	if err := a.Services.Projects.Delete(r.Context(), projectID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) updateProjectWorkspace(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "projectId")
	var in service.UpdateProjectWorkspaceInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Projects.UpdateWorkspace(r.Context(), projectID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) listProjectSessions(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "projectId")
	out, err := a.Services.Projects.ListSessions(r.Context(), projectID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) listProjectTeams(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "projectId")
	out, err := a.Services.Projects.ListTeams(r.Context(), projectID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) createTeam(w http.ResponseWriter, r *http.Request) {
	var in service.CreateTeamInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Teams.Create(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) listTeamMembers(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "teamId")
	out, err := a.Services.Teams.ListMembers(r.Context(), teamID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getTeamProject(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "teamId")
	out, err := a.Services.Teams.GetProject(r.Context(), teamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, service.ErrNotFound)
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) forkTeam(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "teamId")
	var in service.ForkTeamInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Teams.Fork(r.Context(), teamID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) createMember(w http.ResponseWriter, r *http.Request) {
	var in service.CreateMemberInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Members.Create(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) getMember(w http.ResponseWriter, r *http.Request) {
	memberID := chi.URLParam(r, "memberId")
	out, err := a.Services.Members.Get(r.Context(), memberID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, service.ErrNotFound)
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) updateMember(w http.ResponseWriter, r *http.Request) {
	memberID := chi.URLParam(r, "memberId")
	var in service.UpdateMemberInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Members.Update(r.Context(), memberID, in)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, service.ErrNotFound)
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) deleteMember(w http.ResponseWriter, r *http.Request) {
	memberID := chi.URLParam(r, "memberId")
	if err := a.Services.Members.Delete(r.Context(), memberID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) sendRequirement(w http.ResponseWriter, r *http.Request) {
	memberID := chi.URLParam(r, "memberId")
	var in service.SendRequirementInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Members.SendRequirement(r.Context(), memberID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) openSession(w http.ResponseWriter, r *http.Request) {
	var in service.OpenSessionInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Sessions.Open(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) sessionHistory(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	out, err := a.Services.Sessions.History(r.Context(), sessionID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) sendSessionMessage(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	var in service.SendMessageInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	assistantMsg, err := a.Services.Sessions.SendMessage(r.Context(), sessionID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	session, err := a.Services.Sessions.GetByID(r.Context(), sessionID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session":           session,
		"assistant_message": assistantMsg,
	})
}

func (a *API) retractLastSessionRound(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	count, err := a.Services.Sessions.RetractLastRound(r.Context(), sessionID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"retracted_count": count,
	})
}

func (a *API) renameSession(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	var in service.RenameSessionInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	session, err := a.Services.Sessions.Rename(r.Context(), sessionID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, session)
}

func (a *API) callMember(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	var in service.CallMemberInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	out, err := a.Services.Sessions.CallMember(r.Context(), sessionID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) deleteSession(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	if err := a.Services.Sessions.Delete(r.Context(), sessionID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) listProjectDiffFiles(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "projectId")
	out, err := a.Services.Diffs.ListProjectFiles(r.Context(), projectID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) projectDiffFileContent(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "projectId")
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, errors.New("path query is required"))
		return
	}
	out, err := a.Services.Diffs.GetProjectFileDetail(r.Context(), projectID, path)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) listSessionDiffFiles(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	out, err := a.Services.Diffs.ListSessionFiles(r.Context(), sessionID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) sessionDiffFileContent(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, errors.New("path query is required"))
		return
	}
	out, err := a.Services.Diffs.GetSessionFileDetail(r.Context(), sessionID, path)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
