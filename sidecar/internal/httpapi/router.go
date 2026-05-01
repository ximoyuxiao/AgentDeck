package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"agentdeck/sidecar/internal/service"
)

type API struct {
	Services *service.Services
}

func NewRouter(services *service.Services) http.Handler {
	api := &API{Services: services}
	r := chi.NewRouter()

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	r.Route("/api", func(r chi.Router) {
		r.Post("/projects", api.createProject)
		r.Post("/projects/import", api.importProject)
		r.Post("/projects/import/start", api.importProjectStart)
		r.Get("/projects/import/jobs/{jobId}", api.importProjectStatus)
		r.Get("/projects", api.listProjects)
		r.Delete("/projects/{projectId}", api.deleteProject)
		r.Patch("/projects/{projectId}/workspace", api.updateProjectWorkspace)
		r.Get("/projects/{projectId}/sessions", api.listProjectSessions)
		r.Get("/projects/{projectId}/teams", api.listProjectTeams)

		r.Post("/teams", api.createTeam)
		r.Get("/teams/{teamId}/members", api.listTeamMembers)
		r.Get("/teams/{teamId}/project", api.getTeamProject)
		r.Post("/teams/{teamId}/fork", api.forkTeam)

		r.Post("/members", api.createMember)
		r.Get("/members/{memberId}", api.getMember)
		r.Put("/members/{memberId}", api.updateMember)
		r.Delete("/members/{memberId}", api.deleteMember)
		r.Post("/members/{memberId}/send-requirement", api.sendRequirement)

		r.Post("/sessions/open", api.openSession)
		r.Get("/sessions/{sessionId}/history", api.sessionHistory)
		r.Post("/sessions/{sessionId}/messages", api.sendSessionMessage)
		r.Post("/sessions/{sessionId}/retract-last", api.retractLastSessionRound)
		r.Patch("/sessions/{sessionId}/title", api.renameSession)
		r.Post("/sessions/{sessionId}/calls", api.callMember)
		r.Delete("/sessions/{sessionId}", api.deleteSession)

		r.Get("/diff/projects/{projectId}/files", api.listProjectDiffFiles)
		r.Get("/diff/projects/{projectId}/files/content", api.projectDiffFileContent)
		r.Get("/diff/sessions/{sessionId}/files", api.listSessionDiffFiles)
		r.Get("/diff/sessions/{sessionId}/files/content", api.sessionDiffFileContent)
	})
	return r
}

func decodeJSON(r *http.Request, out any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(out)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, service.ErrNotFound) {
		status = http.StatusNotFound
	}
	var importFailure *service.ImportFailure
	if errors.As(err, &importFailure) {
		writeJSON(w, status, map[string]any{
			"error": importFailure.Message,
			"code":  importFailure.Code,
		})
		return
	}
	writeJSON(w, status, map[string]any{
		"error": err.Error(),
	})
}
