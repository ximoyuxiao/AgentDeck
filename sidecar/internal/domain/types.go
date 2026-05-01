package domain

type ProjectSourceType string

const (
	ProjectSourceLocal ProjectSourceType = "local"
	ProjectSourceGit   ProjectSourceType = "git"
	ProjectSourceSSH   ProjectSourceType = "ssh"
)

type AgentTool string

const (
	ToolCodex      AgentTool = "codex"
	ToolClaudeCode AgentTool = "claude_code"
	ToolOpenCode   AgentTool = "opencode"
)

type SessionStatus string

const (
	SessionIdle    SessionStatus = "idle"
	SessionRunning SessionStatus = "running"
	SessionError   SessionStatus = "error"
	SessionClosed  SessionStatus = "closed"
)

type SenderType string

const (
	SenderUser      SenderType = "user"
	SenderAssistant SenderType = "assistant"
	SenderSystem    SenderType = "system"
)

type Project struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	SourceType    ProjectSourceType `json:"source_type"`
	SourceURI     string            `json:"source_uri"`
	WorkspacePath string            `json:"workspace_path"`
	CreatedAt     string            `json:"created_at"`
	UpdatedAt     string            `json:"updated_at"`
}

type Team struct {
	ID               string  `json:"id"`
	ProjectID        string  `json:"project_id"`
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	ForkedFromTeamID *string `json:"forked_from_team_id"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type Member struct {
	ID               string            `json:"id"`
	TeamID           string            `json:"team_id"`
	Name             string            `json:"name"`
	RoleName         string            `json:"role_name"`
	RolePrompt       string            `json:"role_prompt"`
	DefaultTool      AgentTool         `json:"default_tool"`
	Permissions      MemberPermissions `json:"permissions"`
	PrimarySessionID *string           `json:"primary_session_id"`
	CreatedAt        string            `json:"created_at"`
	UpdatedAt        string            `json:"updated_at"`
	DeletedAt        *string           `json:"deleted_at"`
}

type Session struct {
	ID                string        `json:"id"`
	ProjectID         string        `json:"project_id"`
	TeamID            *string       `json:"team_id"`
	MemberID          *string       `json:"member_id"`
	Tool              AgentTool     `json:"tool"`
	ExternalSessionID string        `json:"external_session_id"`
	Title             string        `json:"title"`
	Status            SessionStatus `json:"status"`
	LastActivityAt    string        `json:"last_activity_at"`
	CreatedAt         string        `json:"created_at"`
	UpdatedAt         string        `json:"updated_at"`
	DeletedAt         *string       `json:"deleted_at"`
}

type Message struct {
	ID           string     `json:"id"`
	SessionID    string     `json:"session_id"`
	SenderType   SenderType `json:"sender_type"`
	Content      string     `json:"content"`
	MetadataJSON string     `json:"metadata_json"`
	CreatedAt    string     `json:"created_at"`
}

type SSHProfile struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	AuthType  string `json:"auth_type"`
	SecretRef string `json:"secret_ref"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type ImportJobStatus string

const (
	ImportJobPending   ImportJobStatus = "pending"
	ImportJobRunning   ImportJobStatus = "running"
	ImportJobSucceeded ImportJobStatus = "succeeded"
	ImportJobFailed    ImportJobStatus = "failed"
)

type ImportJob struct {
	ID              string          `json:"id"`
	Status          ImportJobStatus `json:"status"`
	Percent         int             `json:"percent"`
	Stage           string          `json:"stage"`
	ErrorCode       *string         `json:"error_code"`
	ErrorMessage    *string         `json:"error_message"`
	ResultProjectID *string         `json:"result_project_id"`
	CreatedAt       string          `json:"created_at"`
	UpdatedAt       string          `json:"updated_at"`
}

type ChangeScope string

const (
	ChangeScopeSession ChangeScope = "session"
	ChangeScopeProject ChangeScope = "project"
)

type ChangeSource string

const (
	ChangeSourceAgent   ChangeSource = "agent"
	ChangeSourceManual  ChangeSource = "manual"
	ChangeSourceUnknown ChangeSource = "unknown"
)

type DiffFile struct {
	Path         string       `json:"path"`
	ChangeType   string       `json:"change_type"`
	Source       ChangeSource `json:"source"`
	IsBinary     bool         `json:"is_binary"`
	AddedLines   int          `json:"added_lines"`
	RemovedLines int          `json:"removed_lines"`
}

type DiffHunk struct {
	Header string   `json:"header"`
	Lines  []string `json:"lines"`
}

type DiffDetail struct {
	Path         string       `json:"path"`
	ChangeType   string       `json:"change_type"`
	Source       ChangeSource `json:"source"`
	IsBinary     bool         `json:"is_binary"`
	Patch        string       `json:"patch"`
	AddedLines   int          `json:"added_lines"`
	RemovedLines int          `json:"removed_lines"`
	Hunks        []DiffHunk   `json:"hunks"`
}

type CallMode string

const (
	CallModeSync  CallMode = "sync"
	CallModeAsync CallMode = "async"
	CallModeAuto  CallMode = "auto"
)

type CallStatus string

const (
	CallStatusPending   CallStatus = "pending"
	CallStatusRunning   CallStatus = "running"
	CallStatusSucceeded CallStatus = "succeeded"
	CallStatusFailed    CallStatus = "failed"
)

type MemberCall struct {
	ID              string     `json:"id"`
	SourceSessionID string     `json:"source_session_id"`
	SourceMemberID  string     `json:"source_member_id"`
	TargetMemberID  string     `json:"target_member_id"`
	TargetSessionID string     `json:"target_session_id"`
	Mode            CallMode   `json:"mode"`
	ResolvedMode    CallMode   `json:"resolved_mode"`
	Status          CallStatus `json:"status"`
	RequestContent  string     `json:"request_content"`
	ResponseContent string     `json:"response_content"`
	ErrorMessage    *string    `json:"error_message"`
	CreatedAt       string     `json:"created_at"`
	UpdatedAt       string     `json:"updated_at"`
}

type MemberPermissions struct {
	CanSendMessage bool        `json:"can_send_message"`
	CanSendImages  bool        `json:"can_send_images"`
	CanCallMembers bool        `json:"can_call_members"`
	CanAsyncCall   bool        `json:"can_async_call"`
	SandboxMode    string      `json:"sandbox_mode"`
	ApprovalPolicy string      `json:"approval_policy"`
	AllowedTools   []AgentTool `json:"allowed_tools"`
}
