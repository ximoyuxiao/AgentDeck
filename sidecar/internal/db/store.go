package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	DB *sql.DB
}

func Open(dbPath string) (*Store, error) {
	if dbPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dataDir := filepath.Join(home, ".agentdeck")
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			return nil, err
		}
		dbPath = filepath.Join(dataDir, "agentdeck.db")
	}

	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(2 * time.Minute)

	store := &Store{DB: db}
	if err := store.Migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

func (s *Store) Migrate(ctx context.Context) error {
	if s == nil || s.DB == nil {
		return errors.New("nil db")
	}

	stmts := []string{
		`PRAGMA foreign_keys = ON;`,
		`CREATE TABLE IF NOT EXISTS projects(
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			source_type TEXT NOT NULL CHECK(source_type IN ('local','git','ssh')),
			source_uri TEXT NOT NULL DEFAULT '',
			workspace_path TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			deleted_at TEXT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS teams(
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			forked_from_team_id TEXT NULL REFERENCES teams(id),
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS members(
			id TEXT PRIMARY KEY,
			team_id TEXT NOT NULL REFERENCES teams(id),
			name TEXT NOT NULL,
			role_name TEXT NOT NULL,
			role_prompt TEXT NOT NULL,
			default_tool TEXT NOT NULL CHECK(default_tool IN ('codex','claude_code','opencode')),
			permissions_json TEXT NOT NULL DEFAULT '{}',
			primary_session_id TEXT NULL REFERENCES sessions(id),
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			deleted_at TEXT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS sessions(
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			team_id TEXT NULL REFERENCES teams(id),
			member_id TEXT NULL REFERENCES members(id),
			tool TEXT NOT NULL CHECK(tool IN ('codex','claude_code','opencode')),
			external_session_id TEXT NOT NULL,
			title TEXT NOT NULL,
			status TEXT NOT NULL CHECK(status IN ('idle','running','error','closed')),
			last_activity_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			deleted_at TEXT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS messages(
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL REFERENCES sessions(id),
			sender_type TEXT NOT NULL CHECK(sender_type IN ('user','assistant','system')),
			content TEXT NOT NULL,
			metadata_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS ssh_profiles(
			id TEXT PRIMARY KEY,
			host TEXT NOT NULL,
			port INTEGER NOT NULL,
			username TEXT NOT NULL,
			auth_type TEXT NOT NULL,
			secret_ref TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS import_jobs(
			id TEXT PRIMARY KEY,
			status TEXT NOT NULL CHECK(status IN ('pending','running','succeeded','failed')),
			percent INTEGER NOT NULL DEFAULT 0,
			stage TEXT NOT NULL DEFAULT '',
			error_code TEXT NULL,
			error_message TEXT NULL,
			input_json TEXT NOT NULL,
			result_project_id TEXT NULL REFERENCES projects(id),
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS workspace_snapshots(
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			session_id TEXT NULL REFERENCES sessions(id),
			scope TEXT NOT NULL CHECK(scope IN ('session','project')),
			stage TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS workspace_snapshot_files(
			id TEXT PRIMARY KEY,
			snapshot_id TEXT NOT NULL REFERENCES workspace_snapshots(id),
			path TEXT NOT NULL,
			hash TEXT NOT NULL,
			size INTEGER NOT NULL,
			mtime_unix INTEGER NOT NULL,
			is_binary INTEGER NOT NULL DEFAULT 0,
			content TEXT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS file_changes(
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id),
			session_id TEXT NULL REFERENCES sessions(id),
			scope TEXT NOT NULL CHECK(scope IN ('session','project')),
			path TEXT NOT NULL,
			change_type TEXT NOT NULL CHECK(change_type IN ('A','M','D')),
			source TEXT NOT NULL CHECK(source IN ('agent','manual','unknown')),
			is_binary INTEGER NOT NULL DEFAULT 0,
			added_lines INTEGER NOT NULL DEFAULT 0,
			removed_lines INTEGER NOT NULL DEFAULT 0,
			diff_text TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS member_calls(
			id TEXT PRIMARY KEY,
			source_session_id TEXT NOT NULL REFERENCES sessions(id),
			source_member_id TEXT NOT NULL REFERENCES members(id),
			target_member_id TEXT NOT NULL REFERENCES members(id),
			target_session_id TEXT NOT NULL REFERENCES sessions(id),
			mode TEXT NOT NULL CHECK(mode IN ('sync','async','auto')),
			resolved_mode TEXT NOT NULL CHECK(resolved_mode IN ('sync','async')),
			status TEXT NOT NULL CHECK(status IN ('pending','running','succeeded','failed')),
			request_content TEXT NOT NULL,
			response_content TEXT NOT NULL DEFAULT '',
			error_message TEXT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_teams_project ON teams(project_id);`,
		`CREATE INDEX IF NOT EXISTS idx_members_team_deleted ON members(team_id, deleted_at);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_project_deleted ON sessions(project_id, deleted_at);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_member_deleted ON sessions(member_id, deleted_at);`,
		`CREATE INDEX IF NOT EXISTS idx_messages_session ON messages(session_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_import_jobs_status ON import_jobs(status, updated_at);`,
		`CREATE INDEX IF NOT EXISTS idx_snapshots_project ON workspace_snapshots(project_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_snapshot_files_snapshot ON workspace_snapshot_files(snapshot_id, path);`,
		`CREATE INDEX IF NOT EXISTS idx_file_changes_project ON file_changes(project_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_file_changes_session ON file_changes(session_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_member_calls_source_session ON member_calls(source_session_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_member_calls_target_session ON member_calls(target_session_id, created_at);`,
	}

	for _, stmt := range stmts {
		if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}

	// Keep legacy databases compatible when new columns are introduced.
	if err := s.ensureColumn(ctx, "projects", "deleted_at", "TEXT"); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `
		CREATE INDEX IF NOT EXISTS idx_projects_deleted ON projects(deleted_at, updated_at);`); err != nil {
		return err
	}

	if err := s.ensureColumn(ctx, "sessions", "updated_at", "TEXT"); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `
		UPDATE sessions
		SET updated_at = COALESCE(NULLIF(updated_at, ''), created_at)
		WHERE updated_at IS NULL OR updated_at = ''`); err != nil {
		return err
	}

	if err := s.ensureColumn(ctx, "members", "primary_session_id", "TEXT"); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `
		CREATE INDEX IF NOT EXISTS idx_members_primary_session ON members(primary_session_id);`); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "members", "permissions_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `
		UPDATE members
		SET permissions_json = '{}'
		WHERE permissions_json IS NULL OR permissions_json = ''`); err != nil {
		return err
	}

	return nil
}

func (s *Store) ensureColumn(ctx context.Context, table, column, def string) error {
	has, err := s.hasColumn(ctx, table, column)
	if err != nil {
		return err
	}
	if has {
		return nil
	}

	stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, def)
	_, err = s.DB.ExecContext(ctx, stmt)
	return err
}

func (s *Store) hasColumn(ctx context.Context, table, column string) (bool, error) {
	rows, err := s.DB.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name, cType string
		var notNull int
		var defaultValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &cType, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}
