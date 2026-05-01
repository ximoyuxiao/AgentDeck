export const IPC_CHANNELS = {
  "project.create": { method: "POST", path: "/api/projects" },
  "project.import": { method: "POST", path: "/api/projects/import" },
  "project.importStart": { method: "POST", path: "/api/projects/import/start" },
  "project.importStatus": {
    method: "GET",
    path: "/api/projects/import/jobs/:jobId"
  },
  "project.list": { method: "GET", path: "/api/projects" },
  "project.delete": { method: "DELETE", path: "/api/projects/:projectId" },
  "project.updateWorkspace": {
    method: "PATCH",
    path: "/api/projects/:projectId/workspace"
  },
  "project.getSessions": {
    method: "GET",
    path: "/api/projects/:projectId/sessions"
  },
  "project.getTeams": { method: "GET", path: "/api/projects/:projectId/teams" },
  "team.create": { method: "POST", path: "/api/teams" },
  "team.listMembers": { method: "GET", path: "/api/teams/:teamId/members" },
  "team.getProject": { method: "GET", path: "/api/teams/:teamId/project" },
  "team.fork": { method: "POST", path: "/api/teams/:teamId/fork" },
  "member.create": { method: "POST", path: "/api/members" },
  "member.get": { method: "GET", path: "/api/members/:memberId" },
  "member.update": { method: "PUT", path: "/api/members/:memberId" },
  "member.delete": { method: "DELETE", path: "/api/members/:memberId" },
  "member.sendRequirement": {
    method: "POST",
    path: "/api/members/:memberId/send-requirement"
  },
  "session.listByProject": {
    method: "GET",
    path: "/api/projects/:projectId/sessions"
  },
  "session.open": { method: "POST", path: "/api/sessions/open" },
  "session.getHistory": { method: "GET", path: "/api/sessions/:sessionId/history" },
  "session.sendMessage": { method: "POST", path: "/api/sessions/:sessionId/messages" },
  "session.retractLast": { method: "POST", path: "/api/sessions/:sessionId/retract-last" },
  "session.rename": { method: "PATCH", path: "/api/sessions/:sessionId/title" },
  "session.callMember": { method: "POST", path: "/api/sessions/:sessionId/calls" },
  "session.delete": { method: "DELETE", path: "/api/sessions/:sessionId" },
  "diff.listProjectFiles": {
    method: "GET",
    path: "/api/diff/projects/:projectId/files"
  },
  "diff.getProjectFile": {
    method: "GET",
    path: "/api/diff/projects/:projectId/files/content"
  },
  "diff.listSessionFiles": {
    method: "GET",
    path: "/api/diff/sessions/:sessionId/files"
  },
  "diff.getSessionFile": {
    method: "GET",
    path: "/api/diff/sessions/:sessionId/files/content"
  }
} as const;

export type IpcChannel = keyof typeof IPC_CHANNELS;
