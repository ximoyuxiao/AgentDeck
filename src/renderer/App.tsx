import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent as ReactClipboardEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent
} from "react";
import { api } from "./api/client";
import type {
  AgentTool,
  DiffDetail,
  DiffFile,
  ImportJob,
  MemberPermissions,
  Member,
  Message,
  Project,
  SessionStatus,
  Session,
  Team
} from "./api/types";

type CenterTab = "chat" | "team";
type DiffScope = "session" | "project";

type ProjectNodes = {
  sessions: Session[];
  teams: Team[];
  loaded: boolean;
};

type ContextMenuState = {
  kind: "project";
  x: number;
  y: number;
  projectId: string;
} | null;

type SessionContextMenuState = {
  kind: "session";
  x: number;
  y: number;
  projectId: string;
  sessionId: string;
} | null;

type ParsedCallCommand = {
  targetMember: string;
  mode: "sync" | "async" | "auto";
  content: string;
};

type TokenUsageSummary = {
  inputTokens: number;
  cachedInputTokens: number;
  outputTokens: number;
  totalTokens: number;
  turns: number;
};

type SessionRuntimePolicy = Pick<MemberPermissions, "sandbox_mode" | "approval_policy">;

const COLLAPSE_DEFAULT = { sessions: false, teams: false };
const SESSION_MODEL_STORAGE_KEY = "agentdeck.sessionModels.v1";
const SESSION_POLICY_STORAGE_KEY = "agentdeck.sessionPolicies.v1";
const MODEL_OPTIONS = [
  { value: "", label: "自动（推荐）" },
  { value: "gpt-5.4", label: "gpt-5.4" },
  { value: "gpt-5.4-mini", label: "gpt-5.4-mini" },
  { value: "gpt-5.3-codex", label: "gpt-5.3-codex" },
  { value: "gpt-5.2", label: "gpt-5.2" }
] as const;
const SUPPORTED_IMAGE_EXTENSIONS = new Set([".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp"]);
const DEFAULT_SESSION_RUNTIME_POLICY: SessionRuntimePolicy = {
  sandbox_mode: "workspace-write",
  approval_policy: "on-request"
};

function defaultMemberPermissions(): MemberPermissions {
  return {
    can_send_message: true,
    can_send_images: true,
    can_call_members: true,
    can_async_call: true,
    sandbox_mode: "workspace-write",
    approval_policy: "on-request",
    allowed_tools: ["codex", "claude_code", "opencode"]
  };
}

function asArray<T>(value: unknown): T[] {
  return Array.isArray(value) ? (value as T[]) : [];
}

function sleep(ms: number) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function formatRelative(iso: string): string {
  const value = Date.parse(iso);
  if (Number.isNaN(value)) return "";

  const diff = Date.now() - value;
  const minute = 60_000;
  const hour = 60 * minute;
  const day = 24 * hour;
  const week = 7 * day;

  if (diff < minute) return "刚刚";
  if (diff < hour) return `${Math.max(1, Math.floor(diff / minute))} 分钟前`;
  if (diff < day) return `${Math.floor(diff / hour)} 小时前`;
  if (diff < week) return `${Math.floor(diff / day)} 天前`;
  return `${Math.floor(diff / week)} 周前`;
}

function formatClock(iso: string): string {
  const value = Date.parse(iso);
  if (Number.isNaN(value)) return "";
  return new Date(value).toLocaleTimeString("zh-CN", {
    hour12: false,
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit"
  });
}

function inferProjectNameFromPath(pathInput: string): string {
  const trimmed = pathInput.trim().replace(/[\\/]+$/, "");
  if (!trimmed) return "";
  const parts = trimmed.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] ?? "";
}

function fileNameFromPath(pathInput: string): string {
  const trimmed = pathInput.trim().replace(/[\\/]+$/, "");
  if (!trimmed) return pathInput;
  const parts = trimmed.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] ?? trimmed;
}

function isSupportedImageFilePath(pathInput: string): boolean {
  const normalized = pathInput.trim().toLowerCase();
  for (const ext of SUPPORTED_IMAGE_EXTENSIONS) {
    if (normalized.endsWith(ext)) {
      return true;
    }
  }
  return false;
}

function readBlobAsDataUrl(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const result = reader.result;
      if (typeof result === "string") {
        resolve(result);
        return;
      }
      reject(new Error("读取粘贴图片失败"));
    };
    reader.onerror = () => reject(new Error("读取粘贴图片失败"));
    reader.readAsDataURL(blob);
  });
}

function parseError(err: unknown): { message: string; detail: string } {
  if (err instanceof Error) {
    return { message: err.message, detail: err.stack ?? err.message };
  }
  if (typeof err === "string") {
    return { message: err, detail: err };
  }
  return { message: "未知错误", detail: JSON.stringify(err, null, 2) };
}

function isWorkspaceNotFoundError(err: unknown): boolean {
  const text = err instanceof Error ? `${err.message}\n${err.stack ?? ""}` : String(err);
  return text.includes("WORKSPACE_PATH_NOT_FOUND") || text.includes("ENOENT");
}

function isNotFoundError(err: unknown): boolean {
  const text = err instanceof Error ? `${err.message}\n${err.stack ?? ""}` : String(err);
  return text.toLowerCase().includes("not found");
}

function getDiffScopeLabel(scope: DiffScope) {
  return scope === "session" ? "会话" : "项目";
}

function parseTokenUsageFromMetadata(metadataJSON: string): TokenUsageSummary | null {
  const trimmed = metadataJSON.trim();
  if (!trimmed || trimmed === "{}") return null;
  try {
    const parsed = JSON.parse(trimmed) as {
      usage?: {
        input_tokens?: number;
        cached_input_tokens?: number;
        output_tokens?: number;
        total_tokens?: number;
      };
    };
    const usage = parsed.usage;
    if (!usage) return null;
    const inputTokens = Number(usage.input_tokens ?? 0);
    const cachedInputTokens = Number(usage.cached_input_tokens ?? 0);
    const outputTokens = Number(usage.output_tokens ?? 0);
    const totalTokens = Number(usage.total_tokens ?? inputTokens + outputTokens);
    if (inputTokens <= 0 && cachedInputTokens <= 0 && outputTokens <= 0 && totalTokens <= 0) {
      return null;
    }
    return {
      inputTokens,
      cachedInputTokens,
      outputTokens,
      totalTokens,
      turns: 1
    };
  } catch {
    return null;
  }
}

function formatTokenCount(value: number): string {
  return value.toLocaleString("zh-CN");
}

function buildPlanModePrompt(content: string): string {
  return [
    "[PLAN MODE]",
    "请先仅输出执行计划，不要执行命令，不要修改文件。",
    "输出格式：",
    "1) 目标",
    "2) 分步计划",
    "3) 风险与回滚",
    "4) 等待我确认后再执行",
    "",
    "用户需求：",
    content
  ].join("\n");
}

function sessionStatusLabel(status: SessionStatus): string {
  switch (status) {
    case "running":
      return "运行中";
    case "error":
      return "错误";
    case "closed":
      return "已关闭";
    default:
      return "空闲";
  }
}

function getDiffLineClass(line: string): string {
  if (line.startsWith("+") && !line.startsWith("+++")) return "added";
  if (line.startsWith("-") && !line.startsWith("---")) return "removed";
  if (line.startsWith("@@")) return "hunk";
  if (
    line.startsWith("diff ") ||
    line.startsWith("index ") ||
    line.startsWith("+++ ") ||
    line.startsWith("--- ")
  ) {
    return "meta";
  }
  return "";
}

function renderDiffPatch(patch: string) {
  const lines = patch.split("\n");
  return lines.map((line, index) => {
    const className = getDiffLineClass(line);
    return (
      <span
        key={`${index}-${line.slice(0, 24)}`}
        className={`diff-line${className ? ` ${className}` : ""}`}
      >
        {line || " "}
      </span>
    );
  });
}

function parseCallCommand(rawInput: string): ParsedCallCommand | null {
  const trimmed = rawInput.trim();
  if (!trimmed.startsWith("/call ")) return null;

  const body = trimmed.slice(6).trim();
  if (!body) {
    throw new Error("调用格式错误：请使用 /call @成员名 需求内容");
  }

  const tokens = body.split(/\s+/);
  const targetToken = tokens.shift();
  if (!targetToken) {
    throw new Error("调用格式错误：缺少目标成员");
  }
  const targetMember = targetToken.replace(/^@/, "").trim();
  if (!targetMember) {
    throw new Error("调用格式错误：目标成员不能为空");
  }

  let mode: "sync" | "async" | "auto" = "auto";
  if (tokens[0] === "--sync" || tokens[0] === "--async" || tokens[0] === "--auto") {
    const flag = tokens.shift();
    if (flag === "--sync") mode = "sync";
    if (flag === "--async") mode = "async";
    if (flag === "--auto") mode = "auto";
  }

  const content = tokens.join(" ").trim();
  if (!content) {
    throw new Error("调用格式错误：缺少调用内容");
  }

  return { targetMember, mode, content };
}

function hasSandboxSpawnRefreshSignal(text: string): boolean {
  const lower = text.toLowerCase();
  return (
    lower.includes("windows sandbox: spawn setup refresh") ||
    lower.includes("spawn setup refresh")
  );
}

function readMapFromStorage(storageKey: string): Record<string, string> {
  try {
    const raw = window.localStorage.getItem(storageKey);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    const out: Record<string, string> = {};
    for (const [key, value] of Object.entries(parsed)) {
      if (typeof value === "string") {
        out[key] = value;
      }
    }
    return out;
  } catch {
    return {};
  }
}

function readPolicyMapFromStorage(storageKey: string): Record<string, SessionRuntimePolicy> {
  try {
    const raw = window.localStorage.getItem(storageKey);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, Partial<SessionRuntimePolicy>>;
    const out: Record<string, SessionRuntimePolicy> = {};
    for (const [key, value] of Object.entries(parsed)) {
      out[key] = {
        sandbox_mode:
          value?.sandbox_mode === "read-only" ||
          value?.sandbox_mode === "workspace-write" ||
          value?.sandbox_mode === "danger-full-access"
            ? value.sandbox_mode
            : DEFAULT_SESSION_RUNTIME_POLICY.sandbox_mode,
        approval_policy:
          value?.approval_policy === "untrusted" ||
          value?.approval_policy === "on-request" ||
          value?.approval_policy === "never"
            ? value.approval_policy
            : DEFAULT_SESSION_RUNTIME_POLICY.approval_policy
      };
    }
    return out;
  } catch {
    return {};
  }
}

export function App() {
  const HISTORY_POLL_INTERVAL_MS = 2500;
  const PROJECT_NODES_POLL_INTERVAL_MS = 3000;

  const [projects, setProjects] = useState<Project[]>([]);
  const [projectNodes, setProjectNodes] = useState<Record<string, ProjectNodes>>({});
  const [membersByTeam, setMembersByTeam] = useState<Record<string, Member[]>>({});
  const [memberById, setMemberById] = useState<Record<string, Member>>({});

  const [selectedProjectId, setSelectedProjectId] = useState("");
  const [selectedSessionId, setSelectedSessionId] = useState("");
  const [selectedTeamId, setSelectedTeamId] = useState("");
  const [selectedMemberId, setSelectedMemberId] = useState("");

  const [centerTab, setCenterTab] = useState<CenterTab>("chat");
  const [diffScope, setDiffScope] = useState<DiffScope>("session");

  const [expandedProjects, setExpandedProjects] = useState<Record<string, boolean>>({});
  const [expandedTeams, setExpandedTeams] = useState<Record<string, boolean>>({});
  const [collapsedSection, setCollapsedSection] = useState<
    Record<string, { sessions: boolean; teams: boolean }>
  >({});
  const [contextMenu, setContextMenu] = useState<ContextMenuState>(null);
  const [sessionContextMenu, setSessionContextMenu] = useState<SessionContextMenuState>(null);

  const [history, setHistory] = useState<Message[]>([]);
  const [localOverlayMessagesBySession, setLocalOverlayMessagesBySession] = useState<
    Record<string, Message[]>
  >({});
  const [historyLastRefreshedAt, setHistoryLastRefreshedAt] = useState("");
  const [messageInput, setMessageInput] = useState("");
  const [sessionModels, setSessionModels] = useState<Record<string, string>>(() =>
    readMapFromStorage(SESSION_MODEL_STORAGE_KEY)
  );
  const [sessionPolicies, setSessionPolicies] = useState<Record<string, SessionRuntimePolicy>>(
    () => readPolicyMapFromStorage(SESSION_POLICY_STORAGE_KEY)
  );
  const [planMode, setPlanMode] = useState(false);
  const [sending, setSending] = useState(false);
  const [sendingSince, setSendingSince] = useState<number | null>(null);
  const [sendingTick, setSendingTick] = useState(Date.now());
  const [pendingImagePaths, setPendingImagePaths] = useState<string[]>([]);
  const [requirementInput, setRequirementInput] = useState("");

  const [diffFiles, setDiffFiles] = useState<DiffFile[]>([]);
  const [selectedDiffPath, setSelectedDiffPath] = useState("");
  const [diffDetail, setDiffDetail] = useState<DiffDetail | null>(null);

  const [teamForm, setTeamForm] = useState({ name: "", description: "" });
  const [memberForm, setMemberForm] = useState({
    name: "",
    role_name: "",
    role_prompt: "",
    default_tool: "codex" as AgentTool,
    permissions: defaultMemberPermissions()
  });
  const [memberPermissionDraft, setMemberPermissionDraft] = useState<MemberPermissions>(
    defaultMemberPermissions()
  );

  const [importForm, setImportForm] = useState({
    name: "",
    source_type: "local" as "local" | "git" | "ssh",
    source_uri: "",
    workspace_path: ""
  });
  const [importFieldErrors, setImportFieldErrors] = useState<Record<string, string>>({});
  const [importJob, setImportJob] = useState<ImportJob | null>(null);
  const [importing, setImporting] = useState(false);

  const [loading, setLoading] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");
  const [errorDetail, setErrorDetail] = useState("");
  const [editingSessionId, setEditingSessionId] = useState("");
  const [sessionRenameInput, setSessionRenameInput] = useState("");

  const chatHistoryRef = useRef<HTMLDivElement | null>(null);
  const selectedSessionIdRef = useRef("");
  const historyPollingInFlightRef = useRef(false);
  const forceScrollToBottomRef = useRef(false);
  const stickToBottomRef = useRef(true);

  const selectedProject = useMemo(
    () => projects.find((item) => item.id === selectedProjectId) ?? null,
    [projects, selectedProjectId]
  );

  const selectedNodes = useMemo(() => {
    if (!selectedProjectId) return { sessions: [] as Session[], teams: [] as Team[], loaded: false };
    return projectNodes[selectedProjectId] ?? { sessions: [], teams: [], loaded: false };
  }, [projectNodes, selectedProjectId]);

  const selectedMembers = useMemo(() => {
    if (!selectedTeamId) return [] as Member[];
    return membersByTeam[selectedTeamId] ?? [];
  }, [membersByTeam, selectedTeamId]);

  const selectedSession = useMemo(
    () => selectedNodes.sessions.find((item) => item.id === selectedSessionId) ?? null,
    [selectedNodes.sessions, selectedSessionId]
  );
  const selectedSessionMember = useMemo(() => {
    const memberId = selectedSession?.member_id ?? "";
    if (!memberId) return null;
    const fromCache = memberById[memberId];
    if (fromCache) return fromCache;
    for (const members of Object.values(membersByTeam)) {
      const found = members.find((item) => item.id === memberId);
      if (found) return found;
    }
    return null;
  }, [memberById, membersByTeam, selectedSession]);
  const selectedSessionModel = useMemo(() => {
    if (!selectedSessionId) return MODEL_OPTIONS[0].value;
    return sessionModels[selectedSessionId] ?? MODEL_OPTIONS[0].value;
  }, [selectedSessionId, sessionModels]);
  const selectedSessionPolicy = useMemo<SessionRuntimePolicy>(() => {
    if (selectedSessionMember?.permissions) {
      return {
        sandbox_mode: selectedSessionMember.permissions.sandbox_mode,
        approval_policy: selectedSessionMember.permissions.approval_policy
      };
    }
    if (!selectedSessionId) {
      return DEFAULT_SESSION_RUNTIME_POLICY;
    }
    return sessionPolicies[selectedSessionId] ?? DEFAULT_SESSION_RUNTIME_POLICY;
  }, [selectedSessionId, selectedSessionMember, sessionPolicies]);
  const isSessionPolicyLockedByMember = Boolean(selectedSessionMember);
  const selectedMember = useMemo(
    () => selectedMembers.find((item) => item.id === selectedMemberId) ?? null,
    [selectedMembers, selectedMemberId]
  );
  const sendingElapsedSec = useMemo(() => {
    if (!sendingSince) return 0;
    return Math.max(0, Math.floor((sendingTick - sendingSince) / 1000));
  }, [sendingSince, sendingTick]);
  const sessionTokenUsage = useMemo<TokenUsageSummary>(() => {
    return history.reduce<TokenUsageSummary>(
      (acc, item) => {
        const usage = parseTokenUsageFromMetadata(item.metadata_json);
        if (!usage) return acc;
        acc.inputTokens += usage.inputTokens;
        acc.cachedInputTokens += usage.cachedInputTokens;
        acc.outputTokens += usage.outputTokens;
        acc.totalTokens += usage.totalTokens;
        acc.turns += 1;
        return acc;
      },
      {
        inputTokens: 0,
        cachedInputTokens: 0,
        outputTokens: 0,
        totalTokens: 0,
        turns: 0
      }
    );
  }, [history]);

  useEffect(() => {
    void refreshProjects();
  }, []);

  useEffect(() => {
    if (!selectedProjectId) return;
    void ensureProjectNodes(selectedProjectId);
  }, [selectedProjectId]);

  useEffect(() => {
    selectedSessionIdRef.current = selectedSessionId;
  }, [selectedSessionId]);

  useEffect(() => {
    if (!selectedSessionId) {
      setHistory([]);
      setHistoryLastRefreshedAt("");
      setPendingImagePaths([]);
      setSending(false);
      setSendingSince(null);
      return;
    }
    setHistory([]);
    setHistoryLastRefreshedAt("");
    setPendingImagePaths([]);
    forceScrollToBottomRef.current = true;
    stickToBottomRef.current = true;
    void refreshHistory(selectedSessionId, { force: true });
  }, [selectedSessionId]);

  useEffect(() => {
    if (!sendingSince) return;
    const timer = window.setInterval(() => setSendingTick(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [sendingSince]);

  useEffect(() => {
    if (!selectedSessionId) return;

    const timer = window.setInterval(() => {
      if (historyPollingInFlightRef.current) return;
      historyPollingInFlightRef.current = true;
      void refreshHistory(selectedSessionId, { silent: true }).finally(() => {
        historyPollingInFlightRef.current = false;
      });
    }, HISTORY_POLL_INTERVAL_MS);

    return () => window.clearInterval(timer);
  }, [selectedSessionId]);

  useEffect(() => {
    if (!selectedProjectId) return;
    const timer = window.setInterval(() => {
      void ensureProjectNodes(selectedProjectId, true);
    }, PROJECT_NODES_POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [selectedProjectId]);

  useEffect(() => {
    if (centerTab !== "chat") return;
    const historyEl = chatHistoryRef.current;
    if (!historyEl) return;
    const shouldScroll = forceScrollToBottomRef.current || stickToBottomRef.current;
    if (!shouldScroll) return;

    const id = window.requestAnimationFrame(() => {
      const el = chatHistoryRef.current;
      if (!el) return;
      el.scrollTop = el.scrollHeight;
      forceScrollToBottomRef.current = false;
    });
    return () => window.cancelAnimationFrame(id);
  }, [history, selectedSessionId, centerTab]);

  useEffect(() => {
    if (!selectedTeamId) return;
    void ensureTeamMembers(selectedTeamId);
  }, [selectedTeamId]);

  useEffect(() => {
    if (!selectedMember) {
      setMemberPermissionDraft(defaultMemberPermissions());
      return;
    }
    setMemberPermissionDraft(selectedMember.permissions ?? defaultMemberPermissions());
  }, [selectedMember]);

  useEffect(() => {
    try {
      window.localStorage.setItem(SESSION_MODEL_STORAGE_KEY, JSON.stringify(sessionModels));
    } catch {
      // ignore local storage write failures
    }
  }, [sessionModels]);

  useEffect(() => {
    try {
      window.localStorage.setItem(SESSION_POLICY_STORAGE_KEY, JSON.stringify(sessionPolicies));
    } catch {
      // ignore local storage write failures
    }
  }, [sessionPolicies]);

  useEffect(() => {
    const memberId = selectedSession?.member_id ?? "";
    if (!memberId || memberById[memberId]) return;
    void api
      .getMember(memberId)
      .then((member) => {
        setMemberById((prev) => ({ ...prev, [member.id]: member }));
      })
      .catch(() => {
        // keep chat usable when member detail cannot be loaded
      });
  }, [memberById, selectedSession]);

  useEffect(() => {
    void refreshDiffFiles();
  }, [selectedProjectId, selectedSessionId, diffScope]);

  useEffect(() => {
    if (!selectedDiffPath) {
      setDiffDetail(null);
      return;
    }
    void refreshDiffDetail(selectedDiffPath);
  }, [selectedDiffPath, selectedProjectId, selectedSessionId, diffScope]);

  useEffect(() => {
    if (!contextMenu && !sessionContextMenu) return;

    const onPointerDown = () => setContextMenu(null);
    const onPointerDownSession = () => setSessionContextMenu(null);
    const onEscape = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setContextMenu(null);
        setSessionContextMenu(null);
      }
    };

    window.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("pointerdown", onPointerDownSession);
    window.addEventListener("keydown", onEscape);

    return () => {
      window.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("pointerdown", onPointerDownSession);
      window.removeEventListener("keydown", onEscape);
    };
  }, [contextMenu, sessionContextMenu]);

  function setUiError(err: unknown) {
    const parsed = parseError(err);
    setErrorMessage(parsed.message);
    setErrorDetail(parsed.detail);
  }

  async function withBusy(action: () => Promise<void>) {
    try {
      setLoading(true);
      setErrorMessage("");
      setErrorDetail("");
      await action();
    } catch (err) {
      setUiError(err);
    } finally {
      setLoading(false);
    }
  }

  async function refreshProjects() {
    await withBusy(async () => {
      const nextProjects = asArray<Project>(await api.listProjects());
      setProjects(nextProjects);
      setExpandedProjects((prev) => {
        const next: Record<string, boolean> = {};
        nextProjects.forEach((project) => {
          next[project.id] = prev[project.id] ?? project.id === selectedProjectId;
        });
        return next;
      });

      if (nextProjects.length === 0) {
        setSelectedProjectId("");
        setSelectedSessionId("");
        setSelectedTeamId("");
        setSelectedMemberId("");
        return;
      }

      const projectExists = nextProjects.some((item) => item.id === selectedProjectId);
      const targetProjectId = projectExists ? selectedProjectId : nextProjects[0].id;
      setSelectedProjectId(targetProjectId);
      await ensureProjectNodes(targetProjectId, true);
    });
  }

  async function ensureProjectNodes(projectId: string, force = false) {
    if (projectNodes[projectId]?.loaded && !force) return;

    const [teams, sessions] = await Promise.all([
      api.getProjectTeams(projectId),
      api.getProjectSessions(projectId)
    ]);

    const safeTeams = asArray<Team>(teams);
    const safeSessions = asArray<Session>(sessions);

    setProjectNodes((prev) => ({
      ...prev,
      [projectId]: {
        teams: safeTeams,
        sessions: safeSessions,
        loaded: true
      }
    }));
    setExpandedTeams((prev) => {
      const next = { ...prev };
      safeTeams.forEach((team) => {
        next[team.id] = prev[team.id] ?? false;
      });
      return next;
    });

    if (projectId === selectedProjectId || !selectedProjectId) {
      if (!safeSessions.some((item) => item.id === selectedSessionId)) {
        setSelectedSessionId(safeSessions[0]?.id ?? "");
      }
      if (!safeTeams.some((item) => item.id === selectedTeamId)) {
        setSelectedTeamId(safeTeams[0]?.id ?? "");
      }
    }
  }

  async function ensureTeamMembers(teamId: string) {
    if (membersByTeam[teamId]) return;

    const members = asArray<Member>(await api.listMembers(teamId));
    setMembersByTeam((prev) => ({ ...prev, [teamId]: members }));
    setMemberById((prev) => {
      const next = { ...prev };
      members.forEach((member) => {
        next[member.id] = member;
      });
      return next;
    });

    if (!members.some((item) => item.id === selectedMemberId)) {
      setSelectedMemberId(members[0]?.id ?? "");
    }
  }

  async function refreshTeamMembers(teamId: string) {
    const members = asArray<Member>(await api.listMembers(teamId));
    setMembersByTeam((prev) => ({ ...prev, [teamId]: members }));
    setMemberById((prev) => {
      const next = { ...prev };
      members.forEach((member) => {
        next[member.id] = member;
      });
      return next;
    });

    if (!members.some((item) => item.id === selectedMemberId)) {
      setSelectedMemberId(members[0]?.id ?? "");
    }
  }

  function hasMeaningfulHistoryChange(prev: Message[], next: Message[]) {
    if (prev.length !== next.length) return true;
    if (prev.length === 0) return false;

    const prevFirst = prev[0];
    const prevLast = prev[prev.length - 1];
    const nextFirst = next[0];
    const nextLast = next[next.length - 1];
    return (
      prevFirst.id !== nextFirst.id ||
      prevLast.id !== nextLast.id ||
      prevLast.content !== nextLast.content
    );
  }

  function updateSessionInNodes(sessionId: string, updater: (session: Session) => Session) {
    setProjectNodes((prev) => {
      const next: Record<string, ProjectNodes> = {};
      for (const [projectId, nodes] of Object.entries(prev)) {
        next[projectId] = {
          ...nodes,
          sessions: nodes.sessions.map((session) =>
            session.id === sessionId ? updater(session) : session
          )
        };
      }
      return next;
    });
  }

  function mergeHistoryWithLocalOverlay(sessionId: string, next: Message[]) {
    const overlays = localOverlayMessagesBySession[sessionId] ?? [];
    if (overlays.length === 0) return next;
    const existingIds = new Set(next.map((item) => item.id));
    const appended = overlays.filter((item) => !existingIds.has(item.id));
    if (appended.length === 0) return next;
    return [...next, ...appended];
  }

  async function refreshHistory(sessionId: string, options?: { silent?: boolean; force?: boolean }) {
    const applyHistory = (nextRaw: unknown) => {
      if (selectedSessionIdRef.current !== sessionId) return;
      const next = asArray<Message>(nextRaw);
      const nextWithOverlay = mergeHistoryWithLocalOverlay(sessionId, next);
      setHistory((prev) => {
        if (options?.force) return nextWithOverlay;
        return hasMeaningfulHistoryChange(prev, nextWithOverlay) ? nextWithOverlay : prev;
      });
      setHistoryLastRefreshedAt(new Date().toISOString());
    };

    if (options?.silent) {
      try {
        applyHistory(await api.getHistory(sessionId));
      } catch {
        // keep silent refresh non-intrusive
      }
      return;
    }

    await withBusy(async () => {
      applyHistory(await api.getHistory(sessionId));
    });
  }

  async function refreshDiffFiles() {
    await withBusy(async () => {
      if (!selectedProjectId) {
        setDiffFiles([]);
        setSelectedDiffPath("");
        return;
      }

      let files: DiffFile[] = [];
      try {
        if (diffScope === "session" && selectedSessionId) {
          files = asArray<DiffFile>(await api.listSessionDiffFiles(selectedSessionId));
        }
        if (diffScope === "project") {
          files = asArray<DiffFile>(await api.listProjectDiffFiles(selectedProjectId));
        }
      } catch (err) {
        if (!isNotFoundError(err)) {
          throw err;
        }
        files = [];
      }

      setDiffFiles(files);
      if (!files.some((item) => item.path === selectedDiffPath)) {
        setSelectedDiffPath(files[0]?.path ?? "");
      }
    });
  }

  async function refreshDiffDetail(path: string) {
    await withBusy(async () => {
      if (!selectedProjectId) {
        setDiffDetail(null);
        return;
      }

      if (diffScope === "session") {
        if (!selectedSessionId) {
          setDiffDetail(null);
          return;
        }
        try {
          setDiffDetail(await api.getSessionDiffFile(selectedSessionId, path));
        } catch (err) {
          if (!isNotFoundError(err)) {
            throw err;
          }
          setDiffDetail(null);
          setSelectedDiffPath("");
        }
        return;
      }

      try {
        setDiffDetail(await api.getProjectDiffFile(selectedProjectId, path));
      } catch (err) {
        if (!isNotFoundError(err)) {
          throw err;
        }
        setDiffDetail(null);
        setSelectedDiffPath("");
      }
    });
  }

  function validateImport() {
    const errors: Record<string, string> = {};
    const inferredName = inferProjectNameFromPath(importForm.workspace_path);
    const effectiveName = importForm.name.trim() || inferredName;

    if (!effectiveName) {
      errors.name = "请填写项目名称，或提供可推断名称的目录路径";
    }
    if (!importForm.workspace_path.trim()) {
      errors.workspace_path = "请填写本地目录路径";
    }
    if (importForm.source_type !== "local" && !importForm.source_uri.trim()) {
      errors.source_uri = "当前来源类型必须填写 source_uri";
    }

    setImportFieldErrors(errors);
    return Object.keys(errors).length === 0;
  }

  function onStartImport() {
    if (!validateImport() || importing) return;

    void withBusy(async () => {
      setImporting(true);
      setImportJob(null);
      const payload = {
        ...importForm,
        name: importForm.name.trim() || inferProjectNameFromPath(importForm.workspace_path),
        source_uri: importForm.source_type === "local" ? "" : importForm.source_uri.trim(),
        workspace_path: importForm.workspace_path.trim()
      };
      const start = await api.importProjectStart(payload);
      setImportJob(start);

      let current = start;
      while (current.status === "pending" || current.status === "running") {
        await sleep(600);
        current = await api.importProjectStatus(start.id);
        setImportJob(current);
      }

      if (current.status === "failed") {
        const errorPrefix = current.error_code ? `[${current.error_code}] ` : "";
        throw new Error(`${errorPrefix}${current.error_message ?? "项目导入失败"}`);
      }

      setImportForm({
        name: "",
        source_type: "local",
        source_uri: "",
        workspace_path: ""
      });
      await refreshProjects();
    }).finally(() => setImporting(false));
  }

  function onPickWorkspacePath() {
    if (loading || importing) return;
    void withBusy(async () => {
      const picked = await api.pickDirectory(importForm.workspace_path.trim() || undefined);
      if (!picked) return;
      setImportForm((prev) => ({
        ...prev,
        workspace_path: picked,
        name: prev.name.trim() ? prev.name : inferProjectNameFromPath(picked)
      }));
      setImportFieldErrors((prev) => {
        const next = { ...prev };
        delete next.workspace_path;
        if (inferProjectNameFromPath(picked)) {
          delete next.name;
        }
        return next;
      });
    });
  }

  function onSelectProject(projectId: string) {
    setSelectedProjectId(projectId);
    setExpandedProjects((prev) => ({ ...prev, [projectId]: true }));
    void ensureProjectNodes(projectId);
  }

  function onProjectContextMenu(event: ReactMouseEvent, projectId: string) {
    event.preventDefault();
    setSessionContextMenu(null);

    const maxX = Math.max(8, window.innerWidth - 170);
    const maxY = Math.max(8, window.innerHeight - 110);

    setSelectedProjectId(projectId);
    setContextMenu({
      kind: "project",
      projectId,
      x: Math.min(event.clientX, maxX),
      y: Math.min(event.clientY, maxY)
    });
  }

  function onSessionContextMenu(event: ReactMouseEvent, projectId: string, sessionId: string) {
    event.preventDefault();
    setContextMenu(null);

    const maxX = Math.max(8, window.innerWidth - 190);
    const maxY = Math.max(8, window.innerHeight - 130);
    setSelectedProjectId(projectId);
    setSelectedSessionId(sessionId);
    setSessionContextMenu({
      kind: "session",
      projectId,
      sessionId,
      x: Math.min(event.clientX, maxX),
      y: Math.min(event.clientY, maxY)
    });
  }

  function onSelectSession(projectId: string, sessionId: string) {
    setSelectedProjectId(projectId);
    setSelectedSessionId(sessionId);
    if (editingSessionId && editingSessionId !== sessionId) {
      setEditingSessionId("");
      setSessionRenameInput("");
    }
    setCenterTab("chat");
    void ensureProjectNodes(projectId);
  }

  function onSelectTeam(projectId: string, teamId: string) {
    setSelectedProjectId(projectId);
    setSelectedTeamId(teamId);
    setExpandedTeams((prev) => ({ ...prev, [teamId]: true }));
    setCenterTab("team");
    void ensureProjectNodes(projectId);
    void ensureTeamMembers(teamId);
  }

  function onSelectTeamMemberSession(projectId: string, teamId: string, member: Member) {
    setSelectedProjectId(projectId);
    setSelectedTeamId(teamId);
    setSelectedMemberId(member.id);
    setCenterTab("chat");
    if (member.primary_session_id) {
      setSelectedSessionId(member.primary_session_id);
    } else {
      setSelectedSessionId("");
    }
    void ensureProjectNodes(projectId);
    void ensureTeamMembers(teamId);
  }

  function toggleProject(projectId: string) {
    setExpandedProjects((prev) => ({ ...prev, [projectId]: !prev[projectId] }));
    if (!projectNodes[projectId]?.loaded) {
      void ensureProjectNodes(projectId);
    }
  }

  function toggleSection(projectId: string, section: "sessions" | "teams") {
    setCollapsedSection((prev) => ({
      ...prev,
      [projectId]: {
        sessions: prev[projectId]?.sessions ?? COLLAPSE_DEFAULT.sessions,
        teams: prev[projectId]?.teams ?? COLLAPSE_DEFAULT.teams,
        [section]: !(prev[projectId]?.[section] ?? COLLAPSE_DEFAULT[section])
      }
    }));
  }

  function toggleTeam(teamId: string) {
    setExpandedTeams((prev) => ({
      ...prev,
      [teamId]: !(prev[teamId] ?? false)
    }));
  }

  function createSessionByContext(projectId: string) {
    setContextMenu(null);

    void withBusy(async () => {
      const session = await api.openSession({
        project_id: projectId,
        tool: "codex",
        title: "新会话"
      });

      setSelectedProjectId(projectId);
      await ensureProjectNodes(projectId, true);
      setSelectedSessionId(session.id);
      setCenterTab("chat");
    });
  }

  function onOpenProjectDirectory(projectId: string) {
    const project = projects.find((item) => item.id === projectId);
    if (!project) return;
    setContextMenu(null);

    void withBusy(async () => {
      await openProjectWithPathRelink(project, (workspacePath) =>
        api.openProjectDirectory(workspacePath)
      );
    });
  }

  function onOpenProjectInVSCode(projectId: string) {
    const project = projects.find((item) => item.id === projectId);
    if (!project) return;
    setContextMenu(null);

    void withBusy(async () => {
      await openProjectWithPathRelink(project, (workspacePath) =>
        api.openProjectInVSCode(workspacePath)
      );
    });
  }

  function onDeleteProject(projectId: string) {
    const project = projects.find((item) => item.id === projectId);
    if (!project) return;
    setContextMenu(null);

    const confirmed = window.confirm(
      `确定移除项目「${project.name}」吗？\n这只会在 AgentDeck 中隐藏该项目，不会删除磁盘文件或 Codex/Claude/OpenCode 原始会话。`
    );
    if (!confirmed) return;

    void withBusy(async () => {
      await api.deleteProject(projectId);
      if (selectedProjectId === projectId) {
        setSelectedProjectId("");
        setSelectedSessionId("");
        setSelectedTeamId("");
        setSelectedMemberId("");
      }
      await refreshProjects();
    });
  }

  async function openProjectWithPathRelink(
    project: Project,
    opener: (workspacePath: string) => Promise<unknown>
  ) {
    try {
      await opener(project.workspace_path);
      return;
    } catch (err) {
      if (!isWorkspaceNotFoundError(err)) {
        throw err;
      }
    }

    const picked = await api.pickDirectory(project.workspace_path.trim() || undefined);
    if (!picked) {
      return;
    }

    const updated = await api.updateProjectWorkspace(project.id, {
      workspace_path: picked
    });
    setProjects((prev) =>
      prev.map((item) => (item.id === updated.id ? updated : item))
    );
    await opener(updated.workspace_path);
  }

  function startRenameSession(sessionId: string, currentTitle: string) {
    setSessionContextMenu(null);
    setEditingSessionId(sessionId);
    setSessionRenameInput(currentTitle);
  }

  function submitRenameSession() {
    if (!editingSessionId || !sessionRenameInput.trim()) return;
    void withBusy(async () => {
      await api.renameSession(editingSessionId, { title: sessionRenameInput.trim() });
      if (selectedProjectId) {
        await ensureProjectNodes(selectedProjectId, true);
      }
      setEditingSessionId("");
      setSessionRenameInput("");
    });
  }

  function onDeleteSession(sessionId: string) {
    if (!selectedProjectId) return;

    void withBusy(async () => {
      await api.deleteSession(sessionId);
      setLocalOverlayMessagesBySession((prev) => {
        const next = { ...prev };
        delete next[sessionId];
        return next;
      });
      if (editingSessionId === sessionId) {
        setEditingSessionId("");
        setSessionRenameInput("");
      }
      await ensureProjectNodes(selectedProjectId, true);
      await refreshDiffFiles();
    });
  }

  function addPendingImagePaths(paths: string[]) {
    if (paths.length === 0) return;
    setPendingImagePaths((prev) => {
      const set = new Set(prev);
      paths.forEach((item) => set.add(item));
      return [...set];
    });
  }

  function onPickFiles() {
    if (loading || !selectedSessionId || selectedSession?.tool !== "codex") return;
    void withBusy(async () => {
      const picked = await api.pickFiles();
      if (!picked || picked.length === 0) return;

      const supported = picked.filter(isSupportedImageFilePath);
      const unsupported = picked.filter((item) => !isSupportedImageFilePath(item));
      addPendingImagePaths(supported);

      if (unsupported.length > 0) {
        throw new Error(`仅支持图片文件（png/jpg/jpeg/gif/webp/bmp），已忽略 ${unsupported.length} 个文件。`);
      }
    });
  }

  function removePendingImage(path: string) {
    setPendingImagePaths((prev) => prev.filter((item) => item !== path));
  }

  function onChangeSelectedSessionModel(model: string) {
    if (!selectedSessionId) return;
    setSessionModels((prev) => ({ ...prev, [selectedSessionId]: model }));
  }

  function onChangeSelectedSessionPolicy(
    key: keyof SessionRuntimePolicy,
    value: SessionRuntimePolicy[keyof SessionRuntimePolicy]
  ) {
    if (!selectedSessionId || isSessionPolicyLockedByMember) return;
    setSessionPolicies((prev) => {
      const current = prev[selectedSessionId] ?? DEFAULT_SESSION_RUNTIME_POLICY;
      return {
        ...prev,
        [selectedSessionId]: {
          ...current,
          [key]: value
        }
      };
    });
  }

  function resetSelectedSessionPolicy() {
    if (!selectedSessionId || isSessionPolicyLockedByMember) return;
    setSessionPolicies((prev) => {
      const next = { ...prev };
      delete next[selectedSessionId];
      return next;
    });
  }

  function onChatInputPaste(event: ReactClipboardEvent<HTMLTextAreaElement>) {
    if (!selectedSessionId || loading || selectedSession?.tool !== "codex") return;
    const items = Array.from(event.clipboardData?.items ?? []);
    const imageItems = items.filter((item) => item.type.startsWith("image/"));
    if (imageItems.length === 0) return;

    event.preventDefault();
    void withBusy(async () => {
      const savedPaths: string[] = [];
      for (const item of imageItems) {
        const file = item.getAsFile();
        if (!file) continue;
        const dataUrl = await readBlobAsDataUrl(file);
        const saved = await api.saveImageDataUrl(dataUrl);
        if (saved.path) {
          savedPaths.push(saved.path);
        }
      }
      addPendingImagePaths(savedPaths);
    });
  }

  function onSendMessage() {
    const trimmedInput = messageInput.trim();
    const hasImage = pendingImagePaths.length > 0;
    if (loading || !selectedSessionId || (!trimmedInput && !hasImage)) return;
    forceScrollToBottomRef.current = true;
    stickToBottomRef.current = true;
    const activeSessionId = selectedSessionId;
    const previousInput = messageInput;
    const outgoingImagePaths = [...pendingImagePaths];

    const nowISO = new Date().toISOString();
    const inputForDisplay = trimmedInput || "请基于附件图片进行分析。";
    let parsedCall: ParsedCallCommand | null = null;
    try {
      parsedCall = parseCallCommand(trimmedInput);
    } catch (err) {
      setUiError(err);
      return;
    }

    setErrorMessage("");
    setErrorDetail("");
    setLoading(true);
    setSending(true);
    setSendingSince(Date.now());
    setSendingTick(Date.now());
    updateSessionInNodes(activeSessionId, (session) => ({
      ...session,
      status: "running",
      updated_at: nowISO
    }));

    if (!parsedCall) {
      setHistory((prev) => [
        ...prev,
        {
          id: `local-user-${Date.now()}`,
          session_id: activeSessionId,
          sender_type: "user",
          content: inputForDisplay,
          metadata_json: "{}",
          created_at: nowISO
        },
        {
          id: `local-assistant-pending-${Date.now() + 1}`,
          session_id: activeSessionId,
          sender_type: "assistant",
          content: "处理中...",
          metadata_json: "{\"pending\":true}",
          created_at: nowISO
        }
      ]);
    }

    const outgoingContent = planMode && !parsedCall
      ? buildPlanModePrompt(inputForDisplay)
      : inputForDisplay;

    setMessageInput("");
    setPendingImagePaths([]);

    void (async () => {
      try {
        if (parsedCall) {
          if (hasImage) {
            throw new Error("/call 不支持携带图片，请先发送普通消息或移除图片。");
          }
          await api.callMember(activeSessionId, {
            target_member: parsedCall.targetMember,
            content: parsedCall.content,
            mode: parsedCall.mode
          });
        } else {
          const result = await api.sendMessage(activeSessionId, {
            content: outgoingContent,
            model: selectedSessionModel || undefined,
            image_paths: outgoingImagePaths,
            sandbox_mode: selectedSessionPolicy.sandbox_mode,
            approval_policy: selectedSessionPolicy.approval_policy
          });
          if (hasSandboxSpawnRefreshSignal(result.assistant_message.content)) {
            throw new Error(
              "Codex 运行环境异常（windows sandbox: spawn setup refresh）。请重试，或新建会话后继续。"
            );
          }
          updateSessionInNodes(activeSessionId, (session) => ({
            ...session,
            status: result.session.status,
            last_activity_at: result.session.last_activity_at,
            updated_at: result.session.updated_at
          }));
        }
        await refreshHistory(activeSessionId, { force: true });
        if (selectedProjectId) {
          await ensureProjectNodes(selectedProjectId, true);
        }
        await refreshDiffFiles();
      } catch (err) {
        setUiError(err);
        setMessageInput(previousInput);
        setPendingImagePaths(outgoingImagePaths);
        updateSessionInNodes(activeSessionId, (session) => ({
          ...session,
          status: "error",
          updated_at: new Date().toISOString()
        }));
        try {
          await refreshHistory(activeSessionId, { force: true, silent: true });
        } catch {
          // keep local fallback when refresh fails
        }
        const parsed = parseError(err);
        const errorMessage: Message = {
          id: `local-system-error-${Date.now()}`,
          session_id: activeSessionId,
          sender_type: "system",
          content: `发送失败：${parsed.message}`,
          metadata_json: "{\"local_overlay\":true}",
          created_at: new Date().toISOString()
        };
        setLocalOverlayMessagesBySession((prev) => {
          const current = prev[activeSessionId] ?? [];
          return {
            ...prev,
            [activeSessionId]: [...current, errorMessage]
          };
        });
        setHistory((prev) => {
          if (selectedSessionIdRef.current !== activeSessionId) return prev;
          if (prev.some((item) => item.id === errorMessage.id)) return prev;
          return [...prev, errorMessage];
        });
      } finally {
        setSending(false);
        setSendingSince(null);
        setLoading(false);
      }
    })();
  }

  function onChatInputKeyDown(event: ReactKeyboardEvent<HTMLTextAreaElement>) {
    const composing = (event.nativeEvent as unknown as { isComposing?: boolean }).isComposing;
    if (composing) return;
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      onSendMessage();
    }
  }

  function onManualRefreshSession() {
    if (!selectedSessionId || loading) return;
    forceScrollToBottomRef.current = true;
    stickToBottomRef.current = true;
    void refreshHistory(selectedSessionId, { force: true });
  }

  function onChatHistoryScroll() {
    const el = chatHistoryRef.current;
    if (!el) return;
    const distanceToBottom = el.scrollHeight - (el.scrollTop + el.clientHeight);
    stickToBottomRef.current = distanceToBottom <= 24;
  }

  function onCreateTeam() {
    if (!selectedProjectId || !teamForm.name.trim()) return;

    void withBusy(async () => {
      await api.createTeam({
        project_id: selectedProjectId,
        name: teamForm.name.trim(),
        description: teamForm.description.trim()
      });
      setTeamForm({ name: "", description: "" });
      await ensureProjectNodes(selectedProjectId, true);
    });
  }

  function onCreateMember() {
    if (!selectedTeamId || !memberForm.name.trim()) return;

    void withBusy(async () => {
      const member = await api.createMember({
        team_id: selectedTeamId,
        name: memberForm.name.trim(),
        role_name: memberForm.role_name.trim() || "成员会话",
        role_prompt: memberForm.role_prompt,
        default_tool: memberForm.default_tool,
        permissions: memberForm.permissions
      });
      setMemberForm({
        name: "",
        role_name: "",
        role_prompt: "",
        default_tool: "codex",
        permissions: defaultMemberPermissions()
      });
      await refreshTeamMembers(selectedTeamId);
      if (selectedProjectId) {
        await ensureProjectNodes(selectedProjectId, true);
      }
      setSelectedMemberId(member.id);
      if (member.primary_session_id) {
        setSelectedSessionId(member.primary_session_id);
        setCenterTab("chat");
      }
    });
  }

  function onDeleteMember(memberId: string) {
    if (!selectedTeamId) return;

    void withBusy(async () => {
      await api.deleteMember(memberId);
      await refreshTeamMembers(selectedTeamId);
    });
  }

  function toggleToolPermissionForCreate(tool: AgentTool) {
    setMemberForm((prev) => {
      const exists = prev.permissions.allowed_tools.includes(tool);
      if (exists && tool === prev.default_tool) {
        return prev;
      }
      return {
        ...prev,
        permissions: {
          ...prev.permissions,
          allowed_tools: exists
            ? prev.permissions.allowed_tools.filter((item) => item !== tool)
            : [...prev.permissions.allowed_tools, tool]
        }
      };
    });
  }

  function toggleToolPermissionForDraft(tool: AgentTool) {
    setMemberPermissionDraft((prev) => {
      const exists = prev.allowed_tools.includes(tool);
      return {
        ...prev,
        allowed_tools: exists
          ? prev.allowed_tools.filter((item) => item !== tool)
          : [...prev.allowed_tools, tool]
      };
    });
  }

  function onSaveMemberPermissions() {
    if (!selectedMemberId || !selectedMember) return;
    void withBusy(async () => {
      const normalizedTools = memberPermissionDraft.allowed_tools.includes(selectedMember.default_tool)
        ? memberPermissionDraft.allowed_tools
        : [...memberPermissionDraft.allowed_tools, selectedMember.default_tool];
      await api.updateMember(selectedMemberId, {
        permissions: { ...memberPermissionDraft, allowed_tools: normalizedTools }
      });
      if (selectedTeamId) {
        await refreshTeamMembers(selectedTeamId);
      }
    });
  }

  function onSendRequirement() {
    if (!selectedMemberId || !requirementInput.trim()) return;

    void withBusy(async () => {
      const session = await api.sendRequirement(selectedMemberId, {
        content: requirementInput.trim(),
        title: "成员需求"
      });

      setRequirementInput("");
      setSelectedSessionId(session.id);
      setCenterTab("chat");

      if (selectedProjectId) {
        await ensureProjectNodes(selectedProjectId, true);
      }
      await refreshHistory(session.id);
      await refreshDiffFiles();
    });
  }

  function onCopyErrorDetail() {
    if (!navigator.clipboard || !errorDetail) return;
    void navigator.clipboard.writeText(errorDetail);
  }

  return (
    <div className="workspace">
      <aside className="left-pane">
        <div className="left-header">
          <h2>项目</h2>
          <button disabled={loading} onClick={() => void refreshProjects()}>
            刷新
          </button>
        </div>

        <details className="import-panel">
          <summary>导入项目（本地目录）</summary>
          <div className="import-body">
            <input
              placeholder="项目名称（可选，默认使用目录名）"
              value={importForm.name}
              onChange={(event) =>
                setImportForm((prev) => ({ ...prev, name: event.target.value }))
              }
            />
            {importFieldErrors.name ? <p className="field-error">{importFieldErrors.name}</p> : null}

            <div className="row">
              <input
                placeholder="本地目录路径，例如 E:\\code\\my-project"
                value={importForm.workspace_path}
                onChange={(event) =>
                  setImportForm((prev) => ({ ...prev, workspace_path: event.target.value }))
                }
              />
              <button className="mini-btn" type="button" disabled={importing || loading} onClick={onPickWorkspacePath}>
                选择目录
              </button>
            </div>
            {importFieldErrors.workspace_path ? (
              <p className="field-error">{importFieldErrors.workspace_path}</p>
            ) : null}
            <p className="muted">默认本地导入，自动识别该目录是否为 Git 仓库。</p>

            <details className="import-advanced">
              <summary>高级导入（Git / SSH）</summary>
              <div className="row">
                <select
                  value={importForm.source_type}
                  onChange={(event) =>
                    setImportForm((prev) => ({
                      ...prev,
                      source_type: event.target.value as "local" | "git" | "ssh",
                      source_uri: event.target.value === "local" ? "" : prev.source_uri
                    }))
                  }
                >
                  <option value="local">local</option>
                  <option value="git">git</option>
                  <option value="ssh">ssh</option>
                </select>

                <input
                  placeholder={
                    importForm.source_type === "local"
                      ? "切换到 git/ssh 后填写 source_uri"
                      : "source_uri（必填）"
                  }
                  value={importForm.source_uri}
                  onChange={(event) =>
                    setImportForm((prev) => ({ ...prev, source_uri: event.target.value }))
                  }
                  disabled={importForm.source_type === "local"}
                />
              </div>
              {importFieldErrors.source_uri ? (
                <p className="field-error">{importFieldErrors.source_uri}</p>
              ) : null}
            </details>

            <button disabled={importing || loading} onClick={onStartImport}>
              {importing ? "导入中..." : "开始导入"}
            </button>

            {importJob ? (
              <div className="import-progress">
                <div className="progress-top">
                  <span>{importJob.stage || importJob.status}</span>
                  <span>{importJob.percent}%</span>
                </div>
                <div className="progress-bar">
                  <div style={{ width: `${importJob.percent}%` }} />
                </div>
              </div>
            ) : null}
          </div>
        </details>

        <ul className="project-tree">
          {projects.map((project) => {
            const expanded = expandedProjects[project.id] ?? false;
            const sections = collapsedSection[project.id] ?? COLLAPSE_DEFAULT;
            const nodes = projectNodes[project.id] ?? { sessions: [], teams: [], loaded: false };

            return (
              <li key={project.id} className="project-block">
                <div className="project-row">
                  <button
                    className={`project-name ${project.id === selectedProjectId ? "active" : ""}`}
                    onClick={() => onSelectProject(project.id)}
                    onContextMenu={(event) => onProjectContextMenu(event, project.id)}
                    title="右键可创建会话"
                  >
                    <span className="title-cut">{project.name}</span>
                    <span className="muted project-source">{project.source_type}</span>
                  </button>

                  <button className="icon-btn" onClick={() => toggleProject(project.id)}>
                    {expanded ? "▾" : "▸"}
                  </button>
                </div>

                {expanded ? (
                  <div className="project-sections">
                    <div className="section-head">
                      <button
                        className="section-toggle"
                        onClick={() => toggleSection(project.id, "sessions")}
                      >
                        {sections.sessions ? "▸" : "▾"} 会话
                      </button>
                    </div>
                    {!sections.sessions ? (
                      <ul className="section-list">
                        {nodes.sessions.map((session) => (
                          <li key={session.id}>
                            <button
                              className={`session-item ${session.id === selectedSessionId ? "active" : ""}`}
                              onClick={() => onSelectSession(project.id, session.id)}
                              onContextMenu={(event) =>
                                onSessionContextMenu(event, project.id, session.id)
                              }
                            >
                              <span className="title-cut">{session.title}</span>
                              <span className="muted">{formatRelative(session.last_activity_at)}</span>
                            </button>
                          </li>
                        ))}
                        {nodes.sessions.length === 0 ? <li className="empty">暂无会话</li> : null}
                      </ul>
                    ) : null}

                    <div className="section-head">
                      <button className="section-toggle" onClick={() => toggleSection(project.id, "teams")}>
                        {sections.teams ? "▸" : "▾"} 团队
                      </button>
                    </div>
                    {!sections.teams ? (
                      <ul className="section-list">
                        {nodes.teams.map((team) => (
                          <li key={team.id}>
                            <button
                              className={`team-item ${team.id === selectedTeamId ? "active" : ""}`}
                              onClick={() => onSelectTeam(project.id, team.id)}
                            >
                              <span className="title-cut">{team.name}</span>
                              <span className="muted">
                                {membersByTeam[team.id] ? `${membersByTeam[team.id].length} 人` : "成员"}
                              </span>
                            </button>
                            <button
                              className="member-toggle"
                              onClick={() => {
                                toggleTeam(team.id);
                                void ensureTeamMembers(team.id);
                              }}
                            >
                              {expandedTeams[team.id] ? "▾ 成员会话" : "▸ 成员会话"}
                            </button>
                            {expandedTeams[team.id] ? (
                              <ul className="member-session-list">
                                {(membersByTeam[team.id] ?? []).map((member) => (
                                  <li key={member.id}>
                                    <button
                                      className={`member-session-item ${selectedMemberId === member.id ? "active" : ""}`}
                                      onClick={() =>
                                        onSelectTeamMemberSession(project.id, team.id, member)
                                      }
                                    >
                                      <span className="title-cut">{member.name}</span>
                                      <span className="muted">{member.role_name || "成员会话"}</span>
                                    </button>
                                  </li>
                                ))}
                              </ul>
                            ) : null}
                          </li>
                        ))}
                        {nodes.teams.length === 0 ? <li className="empty">暂无团队</li> : null}
                      </ul>
                    ) : null}
                  </div>
                ) : null}
              </li>
            );
          })}
        </ul>
      </aside>

      <section className="center-pane">
        <div className="center-header">
          <div>
            {selectedSession && editingSessionId === selectedSession.id ? (
              <div className="session-title-edit">
                <input
                  value={sessionRenameInput}
                  onChange={(event) => setSessionRenameInput(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === "Enter") {
                      event.preventDefault();
                      submitRenameSession();
                    }
                    if (event.key === "Escape") {
                      setEditingSessionId("");
                      setSessionRenameInput("");
                    }
                  }}
                />
                <button onClick={submitRenameSession}>保存</button>
                <button
                  onClick={() => {
                    setEditingSessionId("");
                    setSessionRenameInput("");
                  }}
                >
                  取消
                </button>
              </div>
            ) : (
              <h2>{selectedSession?.title ?? selectedProject?.name ?? "未选择项目"}</h2>
            )}
            <p className="muted center-subtitle">
              {selectedSession ? `当前会话：${selectedSession.title}` : "请选择会话，或右键项目创建会话"}
            </p>
          </div>
          <div className="tab-switch">
            <button className={centerTab === "chat" ? "active" : ""} onClick={() => setCenterTab("chat")}>
              对话
            </button>
            <button className={centerTab === "team" ? "active" : ""} onClick={() => setCenterTab("team")}>
              团队
            </button>
          </div>
        </div>

        {centerTab === "chat" ? (
          <div className="chat-shell">
            {selectedSession ? (
              <div className="chat-meta chat-meta-toolbar">
                <div className="chat-meta-left">
                  <span className="muted">{selectedSession.tool}</span>
                  <span className={`status-pill ${sending ? "running" : selectedSession.status}`}>
                    {sending
                      ? `运行中 ${sendingElapsedSec}s`
                      : sessionStatusLabel(selectedSession.status)}
                  </span>
                  <span className="muted">
                    {historyLastRefreshedAt
                      ? `已刷新 ${formatClock(historyLastRefreshedAt)}`
                      : "等待刷新"}
                  </span>
                  <span className="muted">
                    {sessionTokenUsage.turns > 0
                      ? `Tokens 入 ${formatTokenCount(sessionTokenUsage.inputTokens)} 出 ${formatTokenCount(sessionTokenUsage.outputTokens)} 总 ${formatTokenCount(sessionTokenUsage.totalTokens)}`
                      : "Tokens 暂无数据"}
                  </span>
                </div>
                <div className="chat-meta-actions">
                  <button className="mini-btn" onClick={onManualRefreshSession}>
                    刷新
                  </button>
                  <button
                    className="mini-btn"
                    onClick={() => startRenameSession(selectedSession.id, selectedSession.title)}
                  >
                    重命名
                  </button>
                  <button className="danger mini-btn" onClick={() => onDeleteSession(selectedSession.id)}>
                    删除会话
                  </button>
                </div>
              </div>
            ) : (
              <p className="empty chat-empty-banner">先从左侧选择会话，或右键项目名称创建会话。</p>
            )}

            <div className="chat-history" ref={chatHistoryRef} onScroll={onChatHistoryScroll}>
              {history.map((item) => (
                <div key={item.id} className={`message ${item.sender_type}`}>
                  <div className="msg-role">{item.sender_type}</div>
                  <p>{item.content}</p>
                </div>
              ))}
            </div>

            {pendingImagePaths.length > 0 ? (
              <div className="chat-attachments">
                {pendingImagePaths.map((path) => (
                  <button
                    key={path}
                    className="attachment-chip"
                    type="button"
                    onClick={() => removePendingImage(path)}
                    title={path}
                  >
                    {fileNameFromPath(path)} ×
                  </button>
                ))}
              </div>
            ) : null}

            <div className="chat-composer">
              <textarea
                placeholder={
                  selectedSessionId
                    ? "输入消息...（支持粘贴图片）或 /call @成员名 --sync 任务内容"
                    : "请先创建会话"
                }
                value={messageInput}
                onChange={(event) => setMessageInput(event.target.value)}
                onKeyDown={onChatInputKeyDown}
                onPaste={onChatInputPaste}
              />
              <button
                className="mini-btn"
                type="button"
                disabled={!selectedSessionId || loading || selectedSession?.tool !== "codex"}
                onClick={onPickFiles}
              >
                上传文件
              </button>
              <button disabled={!selectedSessionId || loading} onClick={onSendMessage}>
                发送
              </button>
            </div>

            {selectedSession ? (
              <div className="chat-runtime-controls">
                <label className="inline-control">
                  <span className="muted">模型</span>
                  <select
                    value={selectedSessionModel}
                    onChange={(event) => onChangeSelectedSessionModel(event.target.value)}
                    disabled={loading || selectedSession.tool !== "codex"}
                  >
                    {MODEL_OPTIONS.map((model) => (
                      <option key={model.value || "auto"} value={model.value}>
                        {model.label}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="inline-control">
                  <span className="muted">沙箱</span>
                  <select
                    value={selectedSessionPolicy.sandbox_mode}
                    disabled={
                      loading ||
                      selectedSession.tool !== "codex" ||
                      isSessionPolicyLockedByMember
                    }
                    onChange={(event) =>
                      onChangeSelectedSessionPolicy(
                        "sandbox_mode",
                        event.target.value as SessionRuntimePolicy["sandbox_mode"]
                      )
                    }
                  >
                    <option value="read-only">read-only</option>
                    <option value="workspace-write">workspace-write</option>
                    <option value="danger-full-access">danger-full-access</option>
                  </select>
                </label>
                <label className="inline-control">
                  <span className="muted">审批</span>
                  <select
                    value={selectedSessionPolicy.approval_policy}
                    disabled={
                      loading ||
                      selectedSession.tool !== "codex" ||
                      isSessionPolicyLockedByMember
                    }
                    onChange={(event) =>
                      onChangeSelectedSessionPolicy(
                        "approval_policy",
                        event.target.value as SessionRuntimePolicy["approval_policy"]
                      )
                    }
                  >
                    <option value="untrusted">untrusted</option>
                    <option value="on-request">on-request</option>
                    <option value="never">never</option>
                  </select>
                </label>
                {isSessionPolicyLockedByMember ? (
                  <span className="muted">权限来源：成员</span>
                ) : (
                  <button
                    className="mini-btn"
                    onClick={resetSelectedSessionPolicy}
                    disabled={loading || selectedSession.tool !== "codex"}
                  >
                    重置权限
                  </button>
                )}
                <button
                  className={`mini-btn ${planMode ? "active" : ""}`}
                  onClick={() => setPlanMode((prev) => !prev)}
                  disabled={loading || selectedSession.tool !== "codex"}
                  title="开启后本轮会先要求 Agent 输出计划，不直接执行"
                >
                  计划模式
                </button>
              </div>
            ) : null}
          </div>
        ) : (
          <div className="team-shell">
            <div className="card">
              <h3>团队操作</h3>
              <div className="row">
                <input
                  placeholder="团队名称"
                  value={teamForm.name}
                  onChange={(event) =>
                    setTeamForm((prev) => ({ ...prev, name: event.target.value }))
                  }
                />
                <input
                  placeholder="描述"
                  value={teamForm.description}
                  onChange={(event) =>
                    setTeamForm((prev) => ({ ...prev, description: event.target.value }))
                  }
                />
                <button disabled={!selectedProjectId || loading} onClick={onCreateTeam}>
                  创建团队
                </button>
              </div>
            </div>

            <div className="card">
              <h3>成员会话</h3>
              <div className="row">
                <input
                  placeholder="会话名称"
                  value={memberForm.name}
                  onChange={(event) =>
                    setMemberForm((prev) => ({ ...prev, name: event.target.value }))
                  }
                />
                <input
                  placeholder="会话描述（可选）"
                  value={memberForm.role_name}
                  onChange={(event) =>
                    setMemberForm((prev) => ({ ...prev, role_name: event.target.value }))
                  }
                />
              </div>

              <textarea
                placeholder="Agent 说明（可选）"
                value={memberForm.role_prompt}
                onChange={(event) =>
                  setMemberForm((prev) => ({ ...prev, role_prompt: event.target.value }))
                }
              />

              <div className="row">
                <select
                  value={memberForm.default_tool}
                  onChange={(event) =>
                    setMemberForm((prev) => ({
                      ...prev,
                      default_tool: event.target.value as AgentTool,
                      permissions: {
                        ...prev.permissions,
                        allowed_tools: prev.permissions.allowed_tools.includes(
                          event.target.value as AgentTool
                        )
                          ? prev.permissions.allowed_tools
                          : [...prev.permissions.allowed_tools, event.target.value as AgentTool]
                      }
                    }))
                  }
                >
                  <option value="codex">codex</option>
                  <option value="claude_code">claude_code</option>
                  <option value="opencode">opencode</option>
                </select>
                <button disabled={!selectedTeamId || loading} onClick={onCreateMember}>
                  创建成员会话
                </button>
              </div>

              <div className="permission-block">
                <p className="muted">创建成员权限</p>
                <label className="check-line">
                  <input
                    type="checkbox"
                    checked={memberForm.permissions.can_send_message}
                    onChange={(event) =>
                      setMemberForm((prev) => ({
                        ...prev,
                        permissions: {
                          ...prev.permissions,
                          can_send_message: event.target.checked
                        }
                      }))
                    }
                  />
                  <span>允许发送消息</span>
                </label>
                <label className="check-line">
                  <input
                    type="checkbox"
                    checked={memberForm.permissions.can_send_images}
                    onChange={(event) =>
                      setMemberForm((prev) => ({
                        ...prev,
                        permissions: {
                          ...prev.permissions,
                          can_send_images: event.target.checked
                        }
                      }))
                    }
                  />
                  <span>允许发送图片</span>
                </label>
                <label className="check-line">
                  <input
                    type="checkbox"
                    checked={memberForm.permissions.can_call_members}
                    onChange={(event) =>
                      setMemberForm((prev) => ({
                        ...prev,
                        permissions: {
                          ...prev.permissions,
                          can_call_members: event.target.checked
                        }
                      }))
                    }
                  />
                  <span>允许调用其他成员</span>
                </label>
                <label className="check-line">
                  <input
                    type="checkbox"
                    checked={memberForm.permissions.can_async_call}
                    onChange={(event) =>
                      setMemberForm((prev) => ({
                        ...prev,
                        permissions: {
                          ...prev.permissions,
                          can_async_call: event.target.checked
                        }
                      }))
                    }
                  />
                  <span>允许异步调用</span>
                </label>
                <div className="row">
                  <label className="inline-control">
                    <span className="muted">沙箱</span>
                    <select
                      value={memberForm.permissions.sandbox_mode}
                      onChange={(event) =>
                        setMemberForm((prev) => ({
                          ...prev,
                          permissions: {
                            ...prev.permissions,
                            sandbox_mode: event.target.value as MemberPermissions["sandbox_mode"]
                          }
                        }))
                      }
                    >
                      <option value="read-only">read-only</option>
                      <option value="workspace-write">workspace-write</option>
                      <option value="danger-full-access">danger-full-access</option>
                    </select>
                  </label>
                  <label className="inline-control">
                    <span className="muted">审批</span>
                    <select
                      value={memberForm.permissions.approval_policy}
                      onChange={(event) =>
                        setMemberForm((prev) => ({
                          ...prev,
                          permissions: {
                            ...prev.permissions,
                            approval_policy: event.target.value as MemberPermissions["approval_policy"]
                          }
                        }))
                      }
                    >
                      <option value="untrusted">untrusted</option>
                      <option value="on-request">on-request</option>
                      <option value="never">never</option>
                    </select>
                  </label>
                </div>
                <div className="permission-tools">
                  {(["codex", "claude_code", "opencode"] as AgentTool[]).map((tool) => (
                    <label key={tool} className="check-line">
                      <input
                        type="checkbox"
                        checked={memberForm.permissions.allowed_tools.includes(tool)}
                        onChange={() => toggleToolPermissionForCreate(tool)}
                      />
                      <span>{tool}</span>
                    </label>
                  ))}
                </div>
              </div>

              <ul className="member-list">
                {selectedMembers.map((member) => (
                  <li key={member.id}>
                    <button
                      className={selectedMemberId === member.id ? "active" : ""}
                      onClick={() => setSelectedMemberId(member.id)}
                    >
                      {member.name} / {member.role_name}
                    </button>
                    <button className="danger" onClick={() => onDeleteMember(member.id)}>
                      删除
                    </button>
                  </li>
                ))}
              </ul>

              {selectedMember ? (
                <div className="permission-block">
                  <p className="muted">当前成员权限：{selectedMember.name}</p>
                  <label className="check-line">
                    <input
                      type="checkbox"
                      checked={memberPermissionDraft.can_send_message}
                      onChange={(event) =>
                        setMemberPermissionDraft((prev) => ({
                          ...prev,
                          can_send_message: event.target.checked
                        }))
                      }
                    />
                    <span>允许发送消息</span>
                  </label>
                  <label className="check-line">
                    <input
                      type="checkbox"
                      checked={memberPermissionDraft.can_send_images}
                      onChange={(event) =>
                        setMemberPermissionDraft((prev) => ({
                          ...prev,
                          can_send_images: event.target.checked
                        }))
                      }
                    />
                    <span>允许发送图片</span>
                  </label>
                  <label className="check-line">
                    <input
                      type="checkbox"
                      checked={memberPermissionDraft.can_call_members}
                      onChange={(event) =>
                        setMemberPermissionDraft((prev) => ({
                          ...prev,
                          can_call_members: event.target.checked
                        }))
                      }
                    />
                    <span>允许调用其他成员</span>
                  </label>
                  <label className="check-line">
                    <input
                      type="checkbox"
                      checked={memberPermissionDraft.can_async_call}
                      onChange={(event) =>
                        setMemberPermissionDraft((prev) => ({
                          ...prev,
                          can_async_call: event.target.checked
                        }))
                      }
                    />
                    <span>允许异步调用</span>
                  </label>
                  <div className="row">
                    <label className="inline-control">
                      <span className="muted">沙箱</span>
                      <select
                        value={memberPermissionDraft.sandbox_mode}
                        onChange={(event) =>
                          setMemberPermissionDraft((prev) => ({
                            ...prev,
                            sandbox_mode: event.target.value as MemberPermissions["sandbox_mode"]
                          }))
                        }
                      >
                        <option value="read-only">read-only</option>
                        <option value="workspace-write">workspace-write</option>
                        <option value="danger-full-access">danger-full-access</option>
                      </select>
                    </label>
                    <label className="inline-control">
                      <span className="muted">审批</span>
                      <select
                        value={memberPermissionDraft.approval_policy}
                        onChange={(event) =>
                          setMemberPermissionDraft((prev) => ({
                            ...prev,
                            approval_policy: event.target.value as MemberPermissions["approval_policy"]
                          }))
                        }
                      >
                        <option value="untrusted">untrusted</option>
                        <option value="on-request">on-request</option>
                        <option value="never">never</option>
                      </select>
                    </label>
                  </div>
                  <div className="permission-tools">
                    {(["codex", "claude_code", "opencode"] as AgentTool[]).map((tool) => (
                      <label key={tool} className="check-line">
                        <input
                          type="checkbox"
                          checked={memberPermissionDraft.allowed_tools.includes(tool)}
                          onChange={() => toggleToolPermissionForDraft(tool)}
                        />
                        <span>{tool}</span>
                      </label>
                    ))}
                  </div>
                  <button className="mini-btn" disabled={loading} onClick={onSaveMemberPermissions}>
                    保存权限
                  </button>
                </div>
              ) : null}

              <textarea
                placeholder="给当前成员会话发送消息"
                value={requirementInput}
                onChange={(event) => setRequirementInput(event.target.value)}
              />
              <button disabled={!selectedMemberId || loading} onClick={onSendRequirement}>
                发送需求
              </button>
            </div>
          </div>
        )}
      </section>

      <aside className="right-pane">
        <div className="right-header">
          <h2>代码差异</h2>
          <div className="tab-switch">
            <button
              className={diffScope === "session" ? "active" : ""}
              onClick={() => setDiffScope("session")}
            >
              会话
            </button>
            <button
              className={diffScope === "project" ? "active" : ""}
              onClick={() => setDiffScope("project")}
            >
              项目
            </button>
          </div>
        </div>

        {!selectedProjectId ? <p className="empty">请先选择项目。</p> : null}
        {diffScope === "session" && !selectedSessionId ? (
          <p className="empty">会话视图需要先选择会话。</p>
        ) : null}

        <div className="diff-shell">
          <div className="diff-list-wrap">
            <div className="diff-list-head">{getDiffScopeLabel(diffScope)}改动文件</div>
            <ul className="diff-file-list">
              {diffFiles.map((file) => (
                <li key={file.path}>
                  <button
                    className={selectedDiffPath === file.path ? "active" : ""}
                    onClick={() => setSelectedDiffPath(file.path)}
                  >
                    <span className={`tag ${file.change_type}`}>{file.change_type}</span>
                    <span className="title-cut">{file.path}</span>
                    <span className="muted">{file.source}</span>
                  </button>
                </li>
              ))}
            </ul>
          </div>

          <div className="diff-detail">
            {diffDetail ? (
              <>
                <div className="diff-meta">
                  <span className="title-cut">{diffDetail.path}</span>
                  <span>
                    +{diffDetail.added_lines} -{diffDetail.removed_lines}
                  </span>
                </div>

                  {diffDetail.is_binary ? (
                    <p className="empty">二进制文件，暂不支持文本对比。</p>
                  ) : (
                    <pre className="diff-code">{renderDiffPatch(diffDetail.patch || "暂无 patch 内容")}</pre>
                  )}
                </>
              ) : (
              <p className="empty">选择左侧文件查看具体差异。</p>
            )}
          </div>
        </div>
      </aside>

      {contextMenu ? (
        <div
          className="context-menu"
          style={{ left: `${contextMenu.x}px`, top: `${contextMenu.y}px` }}
          onPointerDown={(event) => event.stopPropagation()}
        >
          <button onClick={() => createSessionByContext(contextMenu.projectId)}>创建会话</button>
          <button onClick={() => onOpenProjectDirectory(contextMenu.projectId)}>打开项目目录</button>
          <button onClick={() => onOpenProjectInVSCode(contextMenu.projectId)}>
            用 VSCode 打开
          </button>
          <button className="danger" onClick={() => onDeleteProject(contextMenu.projectId)}>
            删除项目
          </button>
          <button
            onClick={() => {
              onSelectProject(contextMenu.projectId);
              setCenterTab("chat");
              setContextMenu(null);
            }}
          >
            进入项目
          </button>
        </div>
      ) : null}

      {sessionContextMenu ? (
        <div
          className="context-menu"
          style={{ left: `${sessionContextMenu.x}px`, top: `${sessionContextMenu.y}px` }}
          onPointerDown={(event) => event.stopPropagation()}
        >
          <button
            onClick={() => {
              const targetSession =
                (projectNodes[sessionContextMenu.projectId]?.sessions ?? []).find(
                  (item) => item.id === sessionContextMenu.sessionId
                ) ?? null;
              if (targetSession) {
                startRenameSession(targetSession.id, targetSession.title);
              }
            }}
          >
            重命名会话
          </button>
          <button
            onClick={() => {
              onDeleteSession(sessionContextMenu.sessionId);
              setSessionContextMenu(null);
            }}
          >
            删除会话
          </button>
        </div>
      ) : null}

      {errorMessage ? (
        <div className="global-error">
          <div>
            <strong>错误：</strong>
            <span>{errorMessage}</span>
          </div>
          <button onClick={onCopyErrorDetail}>复制详情</button>
        </div>
      ) : null}
    </div>
  );
}

