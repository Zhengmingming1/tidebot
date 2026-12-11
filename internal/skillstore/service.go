// Package skillstore imports SKILL.md folders as content-hashed immutable skill versions.
package skillstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/id"
	"github.com/Zhengmingming1/tidebot/internal/skillpkg"
	"github.com/Zhengmingming1/tidebot/internal/tasksvc"
	"github.com/Zhengmingming1/tidebot/internal/version"
)

// Manifest stored in versions.content_json for skills.
type Manifest struct {
	Name  string            `json:"name"`
	Files map[string]string `json:"files"` // rel path -> sha256
}

// Service manages skill entities.
type Service struct {
	DB      *sql.DB
	Ver     *version.Service
	Tasks   *tasksvc.Service
	BlobDir string // optional file storage; empty = inline blobs table
	// TempRoot, if set, returns the folder for short-lived extraction folders
	// (created if missing). Empty or failing = the system temp dir.
	TempRoot func() string
}

func New(db *sql.DB, ver *version.Service, tasks *tasksvc.Service, blobDir string) *Service {
	return &Service{DB: db, Ver: ver, Tasks: tasks, BlobDir: blobDir}
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

// SkillView is skill metadata + current version.
type SkillView struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	CurrentVersion *version.Version `json:"current_version,omitempty"`
	Manifest       *Manifest        `json:"manifest,omitempty"`
}

// ImportDir imports a directory containing SKILL.md (or any files) as a new skill version.
func (s *Service) ImportDir(ctx context.Context, name, dir, actor string) (SkillView, error) {
	if name == "" {
		name = filepath.Base(dir)
	}
	if actor == "" {
		actor = "user"
	}
	files, err := readTree(dir)
	if err != nil {
		return SkillView{}, err
	}
	return s.ImportFiles(ctx, name, files, actor)
}

// CheckFiles applies the folder import rules to an in-memory file set: safe
// relative paths (skillpkg.CleanRel), at most skillpkg.MaxEntries files,
// skillpkg.MaxFileBytes per file and skillpkg.MaxTotalBytes in all. Paths
// under .git/ are dropped, as a folder import skips .git. Returns the files
// keyed by their cleaned path.
func CheckFiles(files map[string][]byte) (map[string][]byte, error) {
	out := make(map[string][]byte, len(files))
	total := 0
	for rel, b := range files {
		c, err := skillpkg.CleanRel(rel)
		if err != nil {
			return nil, err
		}
		if c == ".git" || strings.HasPrefix(c, ".git/") {
			continue
		}
		if _, dup := out[c]; dup {
			return nil, fmt.Errorf("duplicate skill file %q", c)
		}
		if len(out) >= skillpkg.MaxEntries {
			return nil, fmt.Errorf("too many skill files")
		}
		total += len(b)
		if len(b) > skillpkg.MaxFileBytes {
			return nil, fmt.Errorf("skill file %s is larger than %d MB", c, skillpkg.MaxFileBytes>>20)
		}
		if total > skillpkg.MaxTotalBytes {
			return nil, fmt.Errorf("skill import exceeds size limit")
		}
		out[c] = b
	}
	return out, nil
}

// ImportFiles imports an in-memory file set (path -> content) as a new skill
// version under the same rules as ImportDir, without a temporary folder.
func (s *Service) ImportFiles(ctx context.Context, name string, files map[string][]byte, actor string) (SkillView, error) {
	if name == "" {
		return SkillView{}, fmt.Errorf("skill name is required")
	}
	if actor == "" {
		actor = "user"
	}
	files, err := CheckFiles(files)
	if err != nil {
		return SkillView{}, err
	}
	if _, ok := files["SKILL.md"]; !ok {
		// allow lowercase
		if _, ok2 := files["skill.md"]; !ok2 {
			return SkillView{}, fmt.Errorf("directory must contain SKILL.md")
		}
	}
	skillID, err := s.ensureSkill(ctx, name)
	if err != nil {
		return SkillView{}, err
	}
	ver, man, err := s.CommitFiles(ctx, skillID, name, files, "import", actor, false)
	if err != nil {
		return SkillView{}, err
	}
	return SkillView{ID: skillID, Name: name, CurrentVersion: ver, Manifest: &man}, nil
}

// CommitFiles stores files as a skill version. noMove leaves `current` alone (proposals).
func (s *Service) CommitFiles(ctx context.Context, skillID, name string, files map[string][]byte, source, actor string, noMove bool) (*version.Version, Manifest, error) {
	hashes := map[string]string{}
	for path, data := range files {
		sum := sha256.Sum256(data)
		h := hex.EncodeToString(sum[:])
		hashes[path] = h
		if err := s.putBlob(ctx, h, data); err != nil {
			return nil, Manifest{}, err
		}
	}
	man := Manifest{Name: name, Files: hashes}
	res, err := s.Ver.Commit(ctx, version.CommitInput{
		EntityType: version.EntitySkill, EntityID: skillID, NoMove: noMove,
		Content: man, Source: source, Actor: actor, Reason: source + " skill", Message: source + " " + name,
		// The file list goes in with the version: a version (possibly made
		// current) whose files failed to record would stage an empty skill.
		// Also run for an existing version with the same content, which fills in
		// files an older, half-written commit missed.
		Then: func(ctx context.Context, tx *sql.Tx, res version.CommitResult) error {
			for path, h := range hashes {
				if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO version_files(version_id, path, sha256, mode) VALUES(?,?,?,420)`,
					res.Version.ID, path, h); err != nil {
					return err
				}
			}
			return nil
		},
	})
	if err != nil {
		return nil, Manifest{}, err
	}
	return res.Version, man, nil
}

// Files returns the files of a skill version.
func (s *Service) Files(ctx context.Context, versionID string) (map[string][]byte, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT path, sha256 FROM version_files WHERE version_id=?`, versionID)
	if err != nil {
		return nil, err
	}
	type vf struct{ p, h string }
	var list []vf
	for rows.Next() {
		var f vf
		if err := rows.Scan(&f.p, &f.h); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, f)
	}
	rows.Close()
	out := map[string][]byte{}
	for _, f := range list {
		b, err := s.getBlob(ctx, f.h)
		if err != nil {
			return nil, err
		}
		out[f.p] = b
	}
	return out, nil
}

func (s *Service) ensureSkill(ctx context.Context, name string) (string, error) {
	var id0 string
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM skills WHERE name=?`, name).Scan(&id0)
	if err == nil {
		return id0, nil
	}
	if err != sql.ErrNoRows {
		return "", err
	}
	sid := id.New("skill")
	_, err = s.DB.ExecContext(ctx, `
INSERT INTO skills(id, user_id, name, optimize_mode, canary_ratio, canary_runs, trust_level, created_at)
VALUES(?,?,?,?,0.2,10,'local',?)`, sid, "owner", name, "off", nowUTC())
	return sid, err
}

func (s *Service) putBlob(ctx context.Context, sha string, data []byte) error {
	_, err := s.DB.ExecContext(ctx, `
INSERT INTO blobs(sha256, size, storage, data, refcount) VALUES(?,?, 'inline', ?, 1)
ON CONFLICT(sha256) DO UPDATE SET refcount=refcount+1`, sha, len(data), data)
	return err
}

// ReadTree reads a skill folder (regular files only, safe relative paths,
// within the package size limits; .git is skipped).
func ReadTree(root string) (map[string][]byte, error) { return readTree(root) }

func readTree(root string) (map[string][]byte, error) {
	out := map[string][]byte{}
	var total int
	confined, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer confined.Close()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("skill imports require regular files: %s", d.Name())
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if _, err := skillpkg.CleanRel(rel); err != nil {
			return err
		}
		if len(out) >= skillpkg.MaxEntries {
			return fmt.Errorf("too many skill files")
		}
		if strings.HasPrefix(rel, ".git/") {
			return nil
		}
		f, err := confined.Open(filepath.FromSlash(rel))
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(f, skillpkg.MaxFileBytes+1))
		f.Close()
		if err != nil {
			return err
		}
		total += len(b)
		if len(b) > skillpkg.MaxFileBytes || total > skillpkg.MaxTotalBytes {
			return fmt.Errorf("skill import exceeds size limit")
		}
		out[rel] = b
		return nil
	})
	return out, err
}

// List returns all skills.
func (s *Service) List(ctx context.Context) ([]SkillView, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name FROM skills ORDER BY name`)
	if err != nil {
		return nil, err
	}
	type pair struct{ ID, Name string }
	var base []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			rows.Close()
			return nil, err
		}
		base = append(base, p)
	}
	rows.Close()
	var out []SkillView
	for _, p := range base {
		v := SkillView{ID: p.ID, Name: p.Name}
		if ver, err := s.Ver.CurrentVersion(ctx, version.EntitySkill, v.ID); err == nil {
			v.CurrentVersion = ver
			var m Manifest
			if json.Unmarshal([]byte(ver.ContentJSON), &m) == nil {
				v.Manifest = &m
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// ErrSkillVersionNotFound: the skill, or the version picked for it, does not exist
// (or the version is another skill's, for a binding).
var ErrSkillVersionNotFound = errors.New("skill version not found")

// ErrVersionNotOfSkill: the version exists but belongs to another skill or entity.
var ErrVersionNotOfSkill = errors.New("version does not belong to skill")

// Rollback moves skill current pointer. An unknown version is ErrSkillVersionNotFound,
// another skill's (or a task's) version ErrVersionNotOfSkill.
func (s *Service) Rollback(ctx context.Context, skillID, versionID, actor string) error {
	ver, err := s.Ver.GetVersion(ctx, versionID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSkillVersionNotFound
	}
	if err != nil {
		return err
	}
	if ver.EntityType != version.EntitySkill || ver.EntityID != skillID {
		return ErrVersionNotOfSkill
	}
	return s.Ver.MovePointer(ctx, version.EntitySkill, skillID, version.PointerCurrent, versionID, actor, "rollback", "")
}

// PinOnTask sets a pinned skill binding on the task's current spec (creates new task version).
func (s *Service) PinOnTask(ctx context.Context, taskID, skillID, skillVersionID, actor string) error {
	mode := "pinned"
	if skillVersionID == "" {
		mode = "follow"
	}
	resolved, err := s.ResolveBindings(ctx, []tasksvc.SkillBinding{{SkillID: skillID, Mode: mode, VersionID: skillVersionID}})
	if err != nil {
		return err
	}
	skillVersionID = resolved[0].VersionID
	view, err := s.Tasks.Get(ctx, taskID)
	if err != nil {
		return err
	}
	spec := tasksvc.Spec{Prompt: view.Task.Prompt}
	if view.Spec != nil {
		spec = *view.Spec
	}
	name := skillID
	_ = s.DB.QueryRowContext(ctx, `SELECT name FROM skills WHERE id=?`, skillID).Scan(&name)
	found := false
	for i := range spec.SkillBindings {
		if spec.SkillBindings[i].SkillID == skillID {
			spec.SkillBindings[i].Mode = "pinned"
			spec.SkillBindings[i].VersionID = skillVersionID
			spec.SkillBindings[i].SkillName = name
			found = true
			break
		}
	}
	if !found {
		spec.SkillBindings = append(spec.SkillBindings, tasksvc.SkillBinding{
			SkillID: skillID, SkillName: name, Mode: "pinned", VersionID: skillVersionID,
		})
	}
	_, err = s.Tasks.UpdateSpec(ctx, taskID, spec, actor, "pin skill "+skillID)
	return err
}

func (s *Service) getBlob(ctx context.Context, sha string) ([]byte, error) {
	var data []byte
	err := s.DB.QueryRowContext(ctx, `SELECT data FROM blobs WHERE sha256=?`, sha).Scan(&data)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Copy for tests / completeness
var _ = io.EOF
