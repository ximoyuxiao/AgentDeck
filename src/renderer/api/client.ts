import type {
  DiffDetail,
  DiffFile,
  ImportJob,
  MemberCall,
  MemberPermissions,
  Member,
  Message,
  Project,
  Session,
  Team
} from "./types";

async function invoke<T>(
  channel: string,
  payload?: {
    pathParams?: Record<string, string>;
    query?: Record<string, string | number | boolean | undefined>;
    body?: unknown;
  }
): Promise<T> {
  return (await window.agentDeck.invoke(channel as never, payload)) as T;
}

export const api = {
  createProject: (body: {
    name: string;
    source_type: "local" | "git" | "ssh";
    source_uri: string;
    workspace_path: string;
  }) => invoke<Project>("project.create", { body }),
  importProject: (body: {
    name: string;
    source_type: "local" | "git" | "ssh";
    source_uri: string;
    workspace_path: string;
    ssh_profile?: {
      host: string;
      port: number;
      username: string;
      auth_type: string;
      secret_ref: string;
    };
  }) => invoke<Project>("project.import", { body }),
  importProjectStart: (body: {
    name: string;
    source_type: "local" | "git" | "ssh";
    source_uri: string;
    workspace_path: string;
    ssh_profile?: {
      host: string;
      port: number;
      username: string;
      auth_type: string;
      secret_ref: string;
    };
  }) => invoke<ImportJob>("project.importStart", { body }),
  importProjectStatus: (jobId: string) =>
    invoke<ImportJob>("project.importStatus", { pathParams: { jobId } }),
  listProjects: () => invoke<Project[]>("project.list"),
  deleteProject: (projectId: string) =>
    invoke<{ ok: true }>("project.delete", { pathParams: { projectId } }),
  updateProjectWorkspace: (projectId: string, body: { workspace_path: string }) =>
    invoke<Project>("project.updateWorkspace", { pathParams: { projectId }, body }),
  getProjectTeams: (projectId: string) =>
    invoke<Team[]>("project.getTeams", { pathParams: { projectId } }),
  getProjectSessions: (projectId: string) =>
    invoke<Session[]>("project.getSessions", { pathParams: { projectId } }),

  createTeam: (body: { project_id: string; name: string; description: string }) =>
    invoke<Team>("team.create", { body }),
  listMembers: (teamId: string) =>
    invoke<Member[]>("team.listMembers", { pathParams: { teamId } }),
  forkTeam: (teamId: string, body: { target_project_id: string; name: string }) =>
    invoke<Team>("team.fork", { pathParams: { teamId }, body }),
  getTeamProject: (teamId: string) =>
    invoke<Project>("team.getProject", { pathParams: { teamId } }),

  createMember: (body: {
    team_id: string;
    name: string;
    role_name: string;
    role_prompt: string;
    default_tool: "codex" | "claude_code" | "opencode";
    permissions?: MemberPermissions;
  }) => invoke<Member>("member.create", { body }),
  getMember: (memberId: string) =>
    invoke<Member>("member.get", { pathParams: { memberId } }),
  updateMember: (
    memberId: string,
    body: Partial<Pick<Member, "name" | "role_name" | "role_prompt" | "default_tool" | "permissions">>
  ) => invoke<Member>("member.update", { pathParams: { memberId }, body }),
  deleteMember: (memberId: string) =>
    invoke<{ ok: true }>("member.delete", { pathParams: { memberId } }),
  sendRequirement: (
    memberId: string,
    body: { content: string; title?: string; tool?: "codex" | "claude_code" | "opencode" }
  ) => invoke<Session>("member.sendRequirement", { pathParams: { memberId }, body }),

  openSession: (body: {
    project_id: string;
    team_id?: string;
    member_id?: string;
    tool: "codex" | "claude_code" | "opencode";
    title?: string;
  }) => invoke<Session>("session.open", { body }),
  getHistory: (sessionId: string) =>
    invoke<Message[]>("session.getHistory", { pathParams: { sessionId } }),
  sendMessage: (
    sessionId: string,
    body: {
      content: string;
      model?: string;
      image_paths?: string[];
      sandbox_mode?: "read-only" | "workspace-write" | "danger-full-access";
      approval_policy?: "untrusted" | "on-request" | "never";
    }
  ) =>
    (async () => {
      try {
        return await invoke<{ session: Session; assistant_message: Message }>("session.sendMessage", {
          pathParams: { sessionId },
          body
        });
      } catch (err) {
        const text = err instanceof Error ? err.message : String(err);
        const lower = text.toLowerCase();
        const hasUnknownSandbox = lower.includes('unknown field "sandbox_mode"');
        const hasUnknownApproval = lower.includes('unknown field "approval_policy"');
        if (!hasUnknownSandbox && !hasUnknownApproval) {
          throw err;
        }
        const { sandbox_mode: _ignoredSandbox, approval_policy: _ignoredApproval, ...compatBody } = body;
        return await invoke<{ session: Session; assistant_message: Message }>("session.sendMessage", {
          pathParams: { sessionId },
          body: compatBody
        });
      }
    })(),
  retractLast: (sessionId: string) =>
    invoke<{ ok: true; retracted_count: number }>("session.retractLast", {
      pathParams: { sessionId },
      body: {}
    }),
  renameSession: (sessionId: string, body: { title: string }) =>
    invoke<Session>("session.rename", { pathParams: { sessionId }, body }),
  callMember: (
    sessionId: string,
    body: { target_member: string; content: string; mode?: "sync" | "async" | "auto" }
  ) => invoke<MemberCall>("session.callMember", { pathParams: { sessionId }, body }),
  deleteSession: (sessionId: string) =>
    invoke<{ ok: true }>("session.delete", { pathParams: { sessionId } }),

  listProjectDiffFiles: (projectId: string) =>
    invoke<DiffFile[]>("diff.listProjectFiles", { pathParams: { projectId } }),
  getProjectDiffFile: (projectId: string, path: string) =>
    invoke<DiffDetail>("diff.getProjectFile", {
      pathParams: { projectId },
      query: { path }
    }),
  listSessionDiffFiles: (sessionId: string) =>
    invoke<DiffFile[]>("diff.listSessionFiles", { pathParams: { sessionId } }),
  getSessionDiffFile: (sessionId: string, path: string) =>
    invoke<DiffDetail>("diff.getSessionFile", {
      pathParams: { sessionId },
      query: { path }
    }),

  pickDirectory: (defaultPath?: string) => window.agentDeck.pickDirectory(defaultPath),
  pickFiles: () => {
    const bridge = window.agentDeck as unknown as {
      pickFiles?: () => Promise<string[]>;
      pickImages?: () => Promise<string[]>;
    };
    if (typeof bridge.pickFiles === "function") {
      return bridge.pickFiles();
    }
    if (typeof bridge.pickImages === "function") {
      return bridge.pickImages();
    }
    return Promise.reject(
      new Error("当前桌面进程未加载文件上传能力，请完全重启 AgentDeck 后重试。")
    );
  },
  saveImageDataUrl: (dataUrl: string) => {
    const bridge = window.agentDeck as unknown as {
      saveImageDataUrl?: (payload: string) => Promise<{ path: string }>;
    };
    if (typeof bridge.saveImageDataUrl === "function") {
      return bridge.saveImageDataUrl(dataUrl);
    }
    return Promise.reject(
      new Error("当前桌面进程未加载粘贴图片能力，请完全重启 AgentDeck 后重试。")
    );
  },
  openProjectDirectory: (workspacePath: string) =>
    window.agentDeck.openProjectDirectory(workspacePath),
  openProjectInVSCode: (workspacePath: string) =>
    window.agentDeck.openProjectInVSCode(workspacePath)
};
