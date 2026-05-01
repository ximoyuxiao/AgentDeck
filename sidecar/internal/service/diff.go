package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/domain"
	"agentdeck/sidecar/internal/util"
)

const (
	maxSnapshotTextBytes = 512 * 1024
	maxScanFileBytes     = 8 * 1024 * 1024
)

type snapshotFile struct {
	Path     string
	Hash     string
	Size     int64
	MTime    int64
	IsBinary bool
	Content  *string
}

type DiffService struct {
	DB *sql.DB
}

func (s *DiffService) CaptureSnapshot(
	ctx context.Context,
	projectID string,
	sessionID *string,
	scope domain.ChangeScope,
	stage string,
) (string, error) {
	workspacePath, err := s.workspacePath(ctx, projectID)
	if err != nil {
		return "", err
	}
	files, err := collectWorkspaceFiles(workspacePath)
	if err != nil {
		return "", err
	}

	snapshotID := uuid.NewString()
	now := util.NowISO()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO workspace_snapshots(id, project_id, session_id, scope, stage, created_at)
		VALUES(?,?,?,?,?,?)`,
		snapshotID,
		projectID,
		nullString(sessionID),
		scope,
		stage,
		now,
	)
	if err != nil {
		return "", err
	}

	for _, f := range files {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO workspace_snapshot_files(id, snapshot_id, path, hash, size, mtime_unix, is_binary, content)
			VALUES(?,?,?,?,?,?,?,?)`,
			uuid.NewString(),
			snapshotID,
			f.Path,
			f.Hash,
			f.Size,
			f.MTime,
			boolToInt(f.IsBinary),
			f.Content,
		)
		if err != nil {
			return "", err
		}
	}

	err = tx.Commit()
	if err != nil {
		return "", err
	}
	return snapshotID, nil
}

func (s *DiffService) RecordSessionChangesFromSnapshots(
	ctx context.Context,
	projectID string,
	sessionID string,
	beforeSnapshotID string,
	afterSnapshotID string,
	source domain.ChangeSource,
) error {
	beforeFiles, err := s.loadSnapshotFiles(ctx, beforeSnapshotID)
	if err != nil {
		return err
	}
	afterFiles, err := s.loadSnapshotFiles(ctx, afterSnapshotID)
	if err != nil {
		return err
	}

	changes := buildSnapshotDiff(beforeFiles, afterFiles)
	now := util.NowISO()
	for _, change := range changes {
		_, err = s.DB.ExecContext(ctx, `
			INSERT INTO file_changes(id, project_id, session_id, scope, path, change_type, source, is_binary, added_lines, removed_lines, diff_text, created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			uuid.NewString(),
			projectID,
			sessionID,
			domain.ChangeScopeSession,
			change.Path,
			change.ChangeType,
			source,
			boolToInt(change.IsBinary),
			change.AddedLines,
			change.RemovedLines,
			change.Patch,
			now,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *DiffService) ListSessionFiles(ctx context.Context, sessionID string) ([]domain.DiffFile, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT path, change_type, source, is_binary, added_lines, removed_lines, created_at
		FROM file_changes
		WHERE session_id = ?
		ORDER BY created_at DESC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byPath := make(map[string]domain.DiffFile)
	for rows.Next() {
		var file domain.DiffFile
		var isBinary int
		var createdAt string
		if err := rows.Scan(
			&file.Path,
			&file.ChangeType,
			&file.Source,
			&isBinary,
			&file.AddedLines,
			&file.RemovedLines,
			&createdAt,
		); err != nil {
			return nil, err
		}
		if _, ok := byPath[file.Path]; ok {
			continue
		}
		file.IsBinary = isBinary == 1
		byPath[file.Path] = file
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	session, err := s.sessionByID(ctx, sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sortDiffFiles(byPath), nil
		}
		return nil, err
	}

	liveChanges, liveErr := s.liveWorkspaceChanges(ctx, session.ProjectID, &sessionID)
	if liveErr == nil {
		mergeLiveDetailsIntoFiles(byPath, liveChanges)
	}

	return sortDiffFiles(byPath), nil
}

func (s *DiffService) GetSessionFileDetail(ctx context.Context, sessionID, path string) (domain.DiffDetail, error) {
	session, sessionErr := s.sessionByID(ctx, sessionID)
	if sessionErr != nil {
		if errors.Is(sessionErr, sql.ErrNoRows) {
			return domain.DiffDetail{}, ErrNotFound
		}
		return domain.DiffDetail{}, sessionErr
	}

	row := s.DB.QueryRowContext(ctx, `
		SELECT path, change_type, source, is_binary, added_lines, removed_lines, diff_text
		FROM file_changes
		WHERE session_id = ? AND path = ?
		ORDER BY created_at DESC
		LIMIT 1`, sessionID, path)

	var detail domain.DiffDetail
	var isBinary int
	if err := row.Scan(
		&detail.Path,
		&detail.ChangeType,
		&detail.Source,
		&isBinary,
		&detail.AddedLines,
		&detail.RemovedLines,
		&detail.Patch,
	); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.DiffDetail{}, err
		}

		liveChanges, liveErr := s.liveWorkspaceChanges(ctx, session.ProjectID, &sessionID)
		if liveErr == nil {
			for _, item := range liveChanges {
				if item.Path == filepath.ToSlash(path) {
					item.Hunks = parsePatchHunks(item.Patch)
					return item, nil
				}
			}
		}
		return domain.DiffDetail{}, ErrNotFound
	}
	detail.IsBinary = isBinary == 1
	detail.Hunks = parsePatchHunks(detail.Patch)
	return detail, nil
}

func (s *DiffService) ListProjectFiles(ctx context.Context, projectID string) ([]domain.DiffFile, error) {
	workspacePath, _ := s.workspacePath(ctx, projectID)
	byPath := make(map[string]domain.DiffFile)

	rows, err := s.DB.QueryContext(ctx, `
		SELECT path, change_type, source, is_binary, added_lines, removed_lines, created_at
		FROM file_changes
		WHERE project_id = ?
		ORDER BY created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var file domain.DiffFile
		var isBinary int
		var createdAt string
		if err := rows.Scan(
			&file.Path,
			&file.ChangeType,
			&file.Source,
			&isBinary,
			&file.AddedLines,
			&file.RemovedLines,
			&createdAt,
		); err != nil {
			return nil, err
		}
		if _, ok := byPath[file.Path]; ok {
			continue
		}
		file.IsBinary = isBinary == 1
		byPath[file.Path] = file
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if workspacePath != "" && isGitWorkspace(workspacePath) {
		gitChanges, err := listGitChanges(workspacePath)
		if err == nil {
			for _, change := range gitChanges {
				file, ok := byPath[change.Path]
				if !ok {
					file = domain.DiffFile{
						Path:         change.Path,
						Source:       domain.ChangeSourceUnknown,
						IsBinary:     false,
						AddedLines:   0,
						RemovedLines: 0,
					}
				}
				file.ChangeType = change.ChangeType
				if file.Source == "" {
					file.Source = domain.ChangeSourceUnknown
				}
				byPath[change.Path] = file
			}
		}
	}

	liveChanges, liveErr := s.liveWorkspaceChanges(ctx, projectID, nil)
	if liveErr == nil {
		mergeLiveDetailsIntoFiles(byPath, liveChanges)
	}

	return sortDiffFiles(byPath), nil
}

func (s *DiffService) GetProjectFileDetail(ctx context.Context, projectID, path string) (domain.DiffDetail, error) {
	workspacePath, err := s.workspacePath(ctx, projectID)
	if err == nil && workspacePath != "" && isGitWorkspace(workspacePath) {
		if patch, changeType, ok := gitPatchForPath(workspacePath, path); ok {
			added, removed := countPatchLines(patch)
			detail := domain.DiffDetail{
				Path:         path,
				ChangeType:   changeType,
				Source:       domain.ChangeSourceUnknown,
				Patch:        patch,
				AddedLines:   added,
				RemovedLines: removed,
				IsBinary:     false,
				Hunks:        parsePatchHunks(patch),
			}

			row := s.DB.QueryRowContext(ctx, `
				SELECT source
				FROM file_changes
				WHERE project_id = ? AND path = ?
				ORDER BY created_at DESC
				LIMIT 1`, projectID, path)
			var source domain.ChangeSource
			if scanErr := row.Scan(&source); scanErr == nil {
				detail.Source = source
			}
			return detail, nil
		}
	}

	row := s.DB.QueryRowContext(ctx, `
		SELECT path, change_type, source, is_binary, added_lines, removed_lines, diff_text
		FROM file_changes
		WHERE project_id = ? AND path = ?
		ORDER BY created_at DESC
		LIMIT 1`, projectID, path)

	var detail domain.DiffDetail
	var isBinary int
	if err := row.Scan(
		&detail.Path,
		&detail.ChangeType,
		&detail.Source,
		&isBinary,
		&detail.AddedLines,
		&detail.RemovedLines,
		&detail.Patch,
	); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.DiffDetail{}, err
		}

		liveChanges, liveErr := s.liveWorkspaceChanges(ctx, projectID, nil)
		if liveErr == nil {
			for _, item := range liveChanges {
				if item.Path == filepath.ToSlash(path) {
					item.Hunks = parsePatchHunks(item.Patch)
					return item, nil
				}
			}
		}
		return domain.DiffDetail{}, ErrNotFound
	}
	detail.IsBinary = isBinary == 1
	detail.Hunks = parsePatchHunks(detail.Patch)
	return detail, nil
}

func (s *DiffService) liveWorkspaceChanges(
	ctx context.Context,
	projectID string,
	sessionID *string,
) ([]domain.DiffDetail, error) {
	workspacePath, err := s.workspacePath(ctx, projectID)
	if err != nil || strings.TrimSpace(workspacePath) == "" {
		return nil, err
	}
	currentFiles, err := collectWorkspaceFiles(workspacePath)
	if err != nil {
		return nil, err
	}

	currentByPath := make(map[string]snapshotFile, len(currentFiles))
	for _, file := range currentFiles {
		currentByPath[file.Path] = file
	}

	baseSnapshotID, err := s.latestSnapshotID(ctx, projectID, sessionID)
	if err != nil {
		return nil, err
	}
	if baseSnapshotID == "" {
		if sessionID != nil && *sessionID != "" {
			// Session scope should not fall back to project/session create-time heuristics.
			// Without a session snapshot baseline, returning live project changes would leak
			// unrelated edits from other sessions.
			return []domain.DiffDetail{}, nil
		}
		cutoffUnix, cutoffErr := s.liveFallbackCutoffUnix(ctx, projectID, sessionID)
		if cutoffErr != nil || cutoffUnix <= 0 {
			return []domain.DiffDetail{}, nil
		}
		out := make([]domain.DiffDetail, 0)
		for _, file := range currentByPath {
			if file.MTime < cutoffUnix {
				continue
			}
			detail := domain.DiffDetail{
				Path:       file.Path,
				ChangeType: "M",
				Source:     domain.ChangeSourceUnknown,
				IsBinary:   file.IsBinary,
				Patch:      "",
			}
			if !file.IsBinary {
				afterText := ""
				if file.Content != nil {
					afterText = *file.Content
				}
				patch, added, removed := buildUnifiedPatch(file.Path, "", afterText, "A")
				detail.Patch = patch
				detail.AddedLines = added
				detail.RemovedLines = removed
			}
			out = append(out, detail)
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].Path < out[j].Path
		})
		return out, nil
	}
	baseFiles, err := s.loadSnapshotFiles(ctx, baseSnapshotID)
	if err != nil {
		return nil, err
	}

	out := buildSnapshotDiff(baseFiles, currentByPath)
	for i := range out {
		out[i].Source = domain.ChangeSourceUnknown
	}
	return out, nil
}

func (s *DiffService) latestSnapshotID(
	ctx context.Context,
	projectID string,
	sessionID *string,
) (string, error) {
	var snapshotID string
	if sessionID != nil && *sessionID != "" {
		err := s.DB.QueryRowContext(ctx, `
			SELECT id
			FROM workspace_snapshots
			WHERE project_id = ? AND session_id = ?
			ORDER BY created_at DESC
			LIMIT 1`,
			projectID,
			*sessionID,
		).Scan(&snapshotID)
		if err == nil {
			return snapshotID, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		return "", nil
	}

	err := s.DB.QueryRowContext(ctx, `
		SELECT id
		FROM workspace_snapshots
		WHERE project_id = ?
		ORDER BY created_at DESC
		LIMIT 1`,
		projectID,
	).Scan(&snapshotID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return snapshotID, nil
}

func (s *DiffService) liveFallbackCutoffUnix(
	ctx context.Context,
	projectID string,
	sessionID *string,
) (int64, error) {
	if sessionID != nil && *sessionID != "" {
		var createdAt string
		err := s.DB.QueryRowContext(ctx, `SELECT created_at FROM sessions WHERE id = ?`, *sessionID).
			Scan(&createdAt)
		if err == nil {
			if ts := parseISOUnix(createdAt); ts > 0 {
				return ts, nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}

	var createdAt string
	err := s.DB.QueryRowContext(ctx, `SELECT created_at FROM projects WHERE id = ?`, projectID).
		Scan(&createdAt)
	if err != nil {
		return 0, err
	}
	return parseISOUnix(createdAt), nil
}

func (s *DiffService) sessionByID(ctx context.Context, sessionID string) (domain.Session, error) {
	var out domain.Session
	var teamID, memberID, deletedAt sql.NullString
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, project_id, team_id, member_id, tool, external_session_id, title, status, last_activity_at, created_at, updated_at, deleted_at
		FROM sessions
		WHERE id = ?`,
		sessionID,
	).Scan(
		&out.ID,
		&out.ProjectID,
		&teamID,
		&memberID,
		&out.Tool,
		&out.ExternalSessionID,
		&out.Title,
		&out.Status,
		&out.LastActivityAt,
		&out.CreatedAt,
		&out.UpdatedAt,
		&deletedAt,
	)
	if err != nil {
		return domain.Session{}, err
	}
	if teamID.Valid {
		out.TeamID = &teamID.String
	}
	if memberID.Valid {
		out.MemberID = &memberID.String
	}
	if deletedAt.Valid {
		out.DeletedAt = &deletedAt.String
	}
	return out, nil
}

func mergeLiveDetailsIntoFiles(byPath map[string]domain.DiffFile, details []domain.DiffDetail) {
	for _, item := range details {
		file, ok := byPath[item.Path]
		if !ok {
			file = domain.DiffFile{
				Path:         item.Path,
				ChangeType:   item.ChangeType,
				Source:       item.Source,
				IsBinary:     item.IsBinary,
				AddedLines:   item.AddedLines,
				RemovedLines: item.RemovedLines,
			}
			byPath[item.Path] = file
			continue
		}
		if file.Source == "" || file.Source == domain.ChangeSourceUnknown {
			file.Source = item.Source
		}
		if file.ChangeType == "" {
			file.ChangeType = item.ChangeType
		}
		if file.AddedLines == 0 {
			file.AddedLines = item.AddedLines
		}
		if file.RemovedLines == 0 {
			file.RemovedLines = item.RemovedLines
		}
		if !file.IsBinary {
			file.IsBinary = item.IsBinary
		}
		byPath[item.Path] = file
	}
}

func parseISOUnix(value string) int64 {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return 0
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.Unix()
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.Unix()
	}
	return 0
}

func (s *DiffService) workspacePath(ctx context.Context, projectID string) (string, error) {
	var workspacePath string
	err := s.DB.QueryRowContext(ctx, `SELECT workspace_path FROM projects WHERE id = ?`, projectID).Scan(&workspacePath)
	return workspacePath, err
}

func (s *DiffService) loadSnapshotFiles(ctx context.Context, snapshotID string) (map[string]snapshotFile, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT path, hash, size, mtime_unix, is_binary, content
		FROM workspace_snapshot_files
		WHERE snapshot_id = ?`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]snapshotFile)
	for rows.Next() {
		var state snapshotFile
		var isBinary int
		var content sql.NullString
		if err := rows.Scan(
			&state.Path,
			&state.Hash,
			&state.Size,
			&state.MTime,
			&isBinary,
			&content,
		); err != nil {
			return nil, err
		}
		state.IsBinary = isBinary == 1
		if content.Valid {
			value := content.String
			state.Content = &value
		}
		out[state.Path] = state
	}
	return out, rows.Err()
}

func collectWorkspaceFiles(root string) ([]snapshotFile, error) {
	result := make([]snapshotFile, 0, 128)
	if strings.TrimSpace(root) == "" {
		return result, nil
	}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := entry.Name()
		if entry.IsDir() && (name == ".git" || name == "node_modules") {
			return filepath.SkipDir
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)

		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxScanFileBytes {
			return nil
		}

		file, err := scanFile(path, relative, info)
		if err != nil {
			return nil
		}
		result = append(result, file)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func scanFile(absPath, relative string, info os.FileInfo) (snapshotFile, error) {
	file, err := os.Open(absPath)
	if err != nil {
		return snapshotFile{}, err
	}
	defer file.Close()

	hasher := sha256.New()
	head := make([]byte, 4096)
	n, _ := file.Read(head)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return snapshotFile{}, err
	}
	if _, err := io.Copy(hasher, file); err != nil {
		return snapshotFile{}, err
	}

	hash := hex.EncodeToString(hasher.Sum(nil))
	isBinary := bytesContainZero(head[:n])
	out := snapshotFile{
		Path:     relative,
		Hash:     hash,
		Size:     info.Size(),
		MTime:    info.ModTime().Unix(),
		IsBinary: isBinary,
		Content:  nil,
	}

	if !isBinary && info.Size() <= maxSnapshotTextBytes {
		bytes, err := os.ReadFile(absPath)
		if err == nil {
			content := string(bytes)
			out.Content = &content
		}
	}
	return out, nil
}

func bytesContainZero(input []byte) bool {
	for _, b := range input {
		if b == 0 {
			return true
		}
	}
	return false
}

func buildSnapshotDiff(before, after map[string]snapshotFile) []domain.DiffDetail {
	union := make(map[string]struct{}, len(before)+len(after))
	for path := range before {
		union[path] = struct{}{}
	}
	for path := range after {
		union[path] = struct{}{}
	}

	paths := make([]string, 0, len(union))
	for path := range union {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	changes := make([]domain.DiffDetail, 0)
	for _, path := range paths {
		bf, hasBefore := before[path]
		af, hasAfter := after[path]
		if hasBefore && hasAfter && bf.Hash == af.Hash {
			continue
		}

		changeType := "M"
		switch {
		case !hasBefore && hasAfter:
			changeType = "A"
		case hasBefore && !hasAfter:
			changeType = "D"
		}

		detail := domain.DiffDetail{
			Path:       path,
			ChangeType: changeType,
			Source:     domain.ChangeSourceAgent,
			IsBinary:   (hasBefore && bf.IsBinary) || (hasAfter && af.IsBinary),
			Patch:      "",
		}

		if !detail.IsBinary {
			beforeText := ""
			afterText := ""
			if hasBefore && bf.Content != nil {
				beforeText = *bf.Content
			}
			if hasAfter && af.Content != nil {
				afterText = *af.Content
			}
			patch, added, removed := buildUnifiedPatch(path, beforeText, afterText, changeType)
			detail.Patch = patch
			detail.AddedLines = added
			detail.RemovedLines = removed
		}
		changes = append(changes, detail)
	}
	return changes
}

func buildUnifiedPatch(path, before, after, changeType string) (string, int, int) {
	beforeLines := splitLines(before)
	afterLines := splitLines(after)
	added := len(afterLines)
	removed := len(beforeLines)

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("--- a/%s\n", path))
	builder.WriteString(fmt.Sprintf("+++ b/%s\n", path))
	builder.WriteString(fmt.Sprintf("@@ -1,%d +1,%d @@\n", maxInt(len(beforeLines), 1), maxInt(len(afterLines), 1)))

	switch changeType {
	case "A":
		removed = 0
		for _, line := range afterLines {
			builder.WriteString("+" + line + "\n")
		}
	case "D":
		added = 0
		for _, line := range beforeLines {
			builder.WriteString("-" + line + "\n")
		}
	default:
		for _, line := range beforeLines {
			builder.WriteString("-" + line + "\n")
		}
		for _, line := range afterLines {
			builder.WriteString("+" + line + "\n")
		}
	}
	return builder.String(), added, removed
}

func splitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	trimmed := strings.ReplaceAll(text, "\r\n", "\n")
	parts := strings.Split(trimmed, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func parsePatchHunks(patch string) []domain.DiffHunk {
	if strings.TrimSpace(patch) == "" {
		return []domain.DiffHunk{}
	}
	lines := strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
	hunks := make([]domain.DiffHunk, 0)
	current := domain.DiffHunk{}
	for _, line := range lines {
		if strings.HasPrefix(line, "@@") {
			if current.Header != "" || len(current.Lines) > 0 {
				hunks = append(hunks, current)
			}
			current = domain.DiffHunk{Header: line, Lines: make([]string, 0)}
			continue
		}
		if current.Header != "" {
			current.Lines = append(current.Lines, line)
		}
	}
	if current.Header != "" || len(current.Lines) > 0 {
		hunks = append(hunks, current)
	}
	return hunks
}

func sortDiffFiles(byPath map[string]domain.DiffFile) []domain.DiffFile {
	out := make([]domain.DiffFile, 0, len(byPath))
	for _, file := range byPath {
		out = append(out, file)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out
}

type gitChangedFile struct {
	Path       string
	ChangeType string
}

func isGitWorkspace(workspacePath string) bool {
	cmd := exec.Command("git", "-C", workspacePath, "rev-parse", "--is-inside-work-tree")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(output)) == "true"
}

func listGitChanges(workspacePath string) ([]gitChangedFile, error) {
	cmd := exec.Command("git", "-C", workspacePath, "status", "--porcelain")
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n")
	result := make([]gitChangedFile, 0)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || len(line) < 3 {
			continue
		}
		status := line[:2]
		path := strings.TrimSpace(line[2:])
		if idx := strings.Index(path, "->"); idx >= 0 {
			path = strings.TrimSpace(path[idx+2:])
		}
		changeType := "M"
		switch {
		case strings.Contains(status, "?"), strings.Contains(status, "A"):
			changeType = "A"
		case strings.Contains(status, "D"):
			changeType = "D"
		}
		result = append(result, gitChangedFile{
			Path:       filepath.ToSlash(path),
			ChangeType: changeType,
		})
	}
	return result, nil
}

func gitPatchForPath(workspacePath, path string) (string, string, bool) {
	normalizedPath := filepath.ToSlash(path)
	changes, err := listGitChanges(workspacePath)
	if err != nil {
		return "", "", false
	}
	changeType := ""
	for _, change := range changes {
		if change.Path == normalizedPath {
			changeType = change.ChangeType
			break
		}
	}
	if changeType == "" {
		return "", "", false
	}

	patch := runGitDiff(workspacePath, normalizedPath)
	if strings.TrimSpace(patch) == "" && changeType == "A" {
		absPath := filepath.Join(workspacePath, filepath.FromSlash(normalizedPath))
		data, err := os.ReadFile(absPath)
		if err == nil {
			patch, _, _ = buildUnifiedPatch(normalizedPath, "", string(data), "A")
		}
	}
	return patch, changeType, true
}

func runGitDiff(workspacePath, path string) string {
	candidates := [][]string{
		{"-C", workspacePath, "diff", "--no-color", "--", path},
		{"-C", workspacePath, "diff", "--cached", "--no-color", "--", path},
		{"-C", workspacePath, "diff", "HEAD", "--no-color", "--", path},
	}
	for _, args := range candidates {
		cmd := exec.Command("git", args...)
		output, err := cmd.CombinedOutput()
		if err == nil && strings.TrimSpace(string(output)) != "" {
			return string(output)
		}
	}
	return ""
}

func countPatchLines(patch string) (added int, removed int) {
	lines := strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			added++
		}
		if strings.HasPrefix(line, "-") {
			removed++
		}
	}
	return added, removed
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
