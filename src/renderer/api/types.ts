export type ProjectSourceType = "local" | "git" | "ssh";
export type AgentTool = "codex" | "claude_code" | "opencode";
export type SessionStatus = "idle" | "running" | "error" | "closed";
export type ImportJobStatus = "pending" | "running" | "succeeded" | "failed";
export type ChangeScope = "session" | "project";
export type ChangeSource = "agent" | "manual" | "unknown";
export type CallMode = "sync" | "async" | "auto";
export type CallStatus = "pending" | "running" | "succeeded" | "failed";

export interface MemberPermissions {
  can_send_message: boolean;
  can_send_images: boolean;
  can_call_members: boolean;
  can_async_call: boolean;
  sandbox_mode: "read-only" | "workspace-write" | "danger-full-access";
  approval_policy: "untrusted" | "on-request" | "never";
  allowed_tools: AgentTool[];
}

export interface Project {
  id: string;
  name: string;
  source_type: ProjectSourceType;
  source_uri: string;
  workspace_path: string;
  created_at: string;
  updated_at: string;
}

export interface Team {
  id: string;
  project_id: string;
  name: string;
  description: string;
  forked_from_team_id: string | null;
  created_at: string;
  updated_at: string;
}

export interface Member {
  id: string;
  team_id: string;
  name: string;
  role_name: string;
  role_prompt: string;
  default_tool: AgentTool;
  permissions: MemberPermissions;
  primary_session_id: string | null;
  created_at: string;
  updated_at: string;
  deleted_at: string | null;
}

export interface Session {
  id: string;
  project_id: string;
  team_id: string | null;
  member_id: string | null;
  tool: AgentTool;
  external_session_id: string;
  title: string;
  status: SessionStatus;
  last_activity_at: string;
  created_at: string;
  updated_at: string;
  deleted_at: string | null;
}

export interface Message {
  id: string;
  session_id: string;
  sender_type: "user" | "assistant" | "system";
  content: string;
  metadata_json: string;
  created_at: string;
}

export interface ImportJob {
  id: string;
  status: ImportJobStatus;
  percent: number;
  stage: string;
  error_code: string | null;
  error_message: string | null;
  result_project_id: string | null;
  created_at: string;
  updated_at: string;
}

export interface DiffFile {
  path: string;
  change_type: "A" | "M" | "D";
  source: ChangeSource;
  is_binary: boolean;
  added_lines: number;
  removed_lines: number;
}

export interface DiffHunk {
  header: string;
  lines: string[];
}

export interface DiffDetail {
  path: string;
  change_type: "A" | "M" | "D";
  source: ChangeSource;
  is_binary: boolean;
  patch: string;
  added_lines: number;
  removed_lines: number;
  hunks: DiffHunk[];
}

export interface MemberCall {
  id: string;
  source_session_id: string;
  source_member_id: string;
  target_member_id: string;
  target_session_id: string;
  mode: CallMode;
  resolved_mode: "sync" | "async";
  status: CallStatus;
  request_content: string;
  response_content: string;
  error_message: string | null;
  created_at: string;
  updated_at: string;
}
