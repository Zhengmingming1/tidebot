package plugin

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
	"sort"
	"strings"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/netproxy"

	"github.com/Zhengmingming1/tidebot/internal/id"
	"github.com/Zhengmingming1/tidebot/internal/secrets"
)

// Typed errors of the version pointer, so the RPC layer can answer 404 / 400 / 409 with
// a code instead of a raw 500 string.
var (
	ErrPluginNotFound     = errors.New("plugin not found")
	ErrVersionNotFound    = errors.New("plugin version not found")
	ErrVersionNotOfPlugin = errors.New("version does not belong to plugin")
	ErrVersionNotApproved = errors.New("permissions of this version are not approved")
	// ErrNotInstalled: the plugin row exists (a version was staged) but no version was
	// ever approved, so there is no current version to configure.
	ErrNotInstalled           = errors.New("plugin not installed")
	ErrPermissionNotRequested = errors.New("the plugin does not request this permission")
	ErrSecretNotDeclared      = errors.New("secret not declared in plugin.yaml")
)

// ConfigError is a refused configuration value (missing required field, wrong type…);
// the message names the field and is shown to the owner as is.
type ConfigError struct{ Msg string }

func (e *ConfigError) Error() string { return e.Msg }

// installed returns the plugin with its current version, or ErrPluginNotFound /
// ErrNotInstalled; a database failure is returned as is, not called "not installed".
func (s *Store) installed(ctx context.Context, pluginID string) (*Info, error) {
	in, err := s.Get(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if in.Current == nil {
		return nil, ErrNotInstalled
	}
	return in, nil
}

// Store manages installed plugins.
type Store struct {
	DB      *sql.DB
	Root    string // $APP_HOME/plugins
	Secrets secrets.Backend
	// OnUninstall lets the app pause tasks / unregister triggers that depend on a plugin.
	OnUninstall func(ctx context.Context, pluginID string)
	// OnChange reconciles host-managed capabilities after a committed plugin change.
	OnChange func(ctx context.Context, pluginID string)
}

func (s *Store) changed(ctx context.Context, pluginID string) {
	if s.OnChange != nil {
		s.OnChange(ctx, pluginID)
	}
}

// SetEnabled changes the plugin state and immediately reconciles its capabilities.
func (s *Store) SetEnabled(ctx context.Context, pluginID string, enabled bool) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE plugins SET enabled=? WHERE id=?`, enabled, pluginID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrPluginNotFound
	}
	s.changed(ctx, pluginID)
	return nil
}

// Info is a plugin with its current version.
type Info struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Enabled  bool          `json:"enabled"`
	Source   string        `json:"source"` // local | official | ai-generated
	Current  *VersionInfo  `json:"current,omitempty"`
	Versions []VersionInfo `json:"versions,omitempty"`
}

// VersionInfo is one immutable plugin version.
type VersionInfo struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	ContentHash string `json:"content_hash"`
	// Source is where this version came from; empty for versions staged before it was
	// recorded. The plugin's Source follows its current version.
	Source    string    `json:"source,omitempty"`
	Approved  []string  `json:"approved_permissions"`
	Requested []string  `json:"requested_permissions"`
	Dir       string    `json:"-"`
	Manifest  *Manifest `json:"manifest"`
	CreatedAt string    `json:"created_at"`
}

// HashDir hashes all regular files (path + content), sorted; symlinks are refused.
func HashDir(dir string) (string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not allowed in plugins: %s", p)
		}
		if d.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		rel, _ := filepath.Rel(dir, f)
		h.Write([]byte(filepath.ToSlash(rel) + "\x00"))
		fh, err := os.Open(f)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(h, fh)
		fh.Close()
		if err != nil {
			return "", err
		}
		h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(t, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm()&0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

// Stage copies a plugin directory into the store as an immutable, unapproved version.
// expectedHash (optional) must match the package hash. Approval is a separate step.
func (s *Store) Stage(ctx context.Context, srcDir, expectedHash string) (*VersionInfo, error) {
	return s.StageSource(ctx, srcDir, expectedHash, SourceLocal)
}

// Plugin sources.
const (
	SourceLocal    = "local"
	SourceOfficial = "official"
	SourceAI       = "ai-generated"
)

// OfficialVerifier reports whether (pluginID, contentHash) is an unmodified official
// catalog plugin. It is set by the official package; nil means no official plugins.
var OfficialVerifier func(pluginID, hash string) bool

// StageSource is Stage with an explicit source. Manifests that use a builtin runtime are
// refused unless they are byte-for-byte an official catalog entry.
func (s *Store) StageSource(ctx context.Context, srcDir, expectedHash, source string) (*VersionInfo, error) {
	m, err := ParseManifest(srcDir)
	if err != nil {
		return nil, err
	}
	hash, err := HashDir(srcDir)
	if err != nil {
		return nil, err
	}
	if expectedHash != "" && !strings.EqualFold(expectedHash, hash) {
		return nil, errors.New("package hash mismatch")
	}
	if m.UsesBuiltin() && (source != SourceOfficial || OfficialVerifier == nil || !OfficialVerifier(m.ID, hash)) {
		return nil, errors.New("builtin runtimes are reserved for official plugins")
	}
	if source == "" {
		source = SourceLocal
	}
	var existing string
	if err := s.DB.QueryRowContext(ctx, `SELECT id FROM plugin_versions WHERE plugin_id=? AND content_hash=?`, m.ID, hash).Scan(&existing); err == nil {
		return s.version(ctx, existing)
	}
	dst := filepath.Join(s.Root, m.ID, hash[:16])
	if err := os.RemoveAll(dst); err != nil {
		return nil, err
	}
	if err := copyDir(srcDir, dst); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	// Staging alone does not rename or re-source an installed plugin: an unapproved local
	// upload of an official plugin must not cost it its builtin runtime or update badge.
	// Only a plugin that has no current version yet (pending review) follows the latest stage.
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO plugins(id, name, installed_at, source) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name, source=excluded.source WHERE plugins.current_version_id IS NULL`, m.ID, m.Name, now, source); err != nil {
		return nil, err
	}
	mj, _ := json.Marshal(m)
	vid := id.New("plv")
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO plugin_versions(id, plugin_id, version, content_hash, manifest_json, dir, created_at, source) VALUES(?,?,?,?,?,?,?,?)`,
		vid, m.ID, m.Version, hash, string(mj), dst, now, source); err != nil {
		return nil, err
	}
	v, err := s.version(ctx, vid)
	if err == nil {
		s.changed(ctx, m.ID)
	}
	return v, err
}

func (s *Store) version(ctx context.Context, vid string) (*VersionInfo, error) {
	var v VersionInfo
	var mj, ap string
	err := s.DB.QueryRowContext(ctx, `SELECT id, version, content_hash, manifest_json, approved_permissions_json, dir, created_at, source FROM plugin_versions WHERE id=?`, vid).
		Scan(&v.ID, &v.Version, &v.ContentHash, &mj, &ap, &v.Dir, &v.CreatedAt, &v.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrVersionNotFound
	} else if err != nil {
		return nil, err
	}
	v.Manifest = &Manifest{}
	_ = json.Unmarshal([]byte(mj), v.Manifest)
	if ap != "" {
		_ = json.Unmarshal([]byte(ap), &v.Approved)
	}
	v.Requested = v.Manifest.Permissions.PermissionList()
	return &v, nil
}

// Approve records the owner's approval of exactly the requested permissions and makes the
// version current. approved must list every requested permission (item-by-item consent).
func (s *Store) Approve(ctx context.Context, versionID string, approved []string) error {
	v, err := s.version(ctx, versionID)
	if err != nil {
		return err
	}
	if missing := NewPermissions(approved, v.Requested); len(missing) > 0 {
		return fmt.Errorf("not approved: %s", strings.Join(missing, ", "))
	}
	req := v.Requested
	if req == nil {
		req = []string{}
	}
	b, _ := json.Marshal(req)
	if _, err := s.DB.ExecContext(ctx, `UPDATE plugin_versions SET approved_permissions_json=? WHERE id=?`, string(b), versionID); err != nil {
		return err
	}
	return s.SetCurrent(ctx, v.Manifest.ID, versionID)
}

// SetCurrent switches the current pointer (upgrade or rollback). A version whose
// permissions were never approved cannot become current.
func (s *Store) SetCurrent(ctx context.Context, pluginID, versionID string) error {
	var exists int
	if err := s.DB.QueryRowContext(ctx, `SELECT 1 FROM plugins WHERE id=?`, pluginID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return ErrPluginNotFound
	} else if err != nil {
		return err
	}
	v, err := s.version(ctx, versionID)
	if err != nil {
		return err
	}
	if v.Manifest.ID != pluginID {
		return ErrVersionNotOfPlugin
	}
	// A version must have been reviewed (Approve or Grant); declined/revoked items simply stay off.
	if v.Approved == nil {
		return ErrVersionNotApproved
	}
	res, err := s.makeCurrent(ctx, v)
	if err != nil {
		return err
	}
	// uninstalled between the check and the write: nothing switched, nothing to reconcile
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrPluginNotFound
	}
	s.changed(ctx, pluginID)
	return nil
}

// makeCurrent points the plugin at v and takes v's name and source with it (a version of
// unknown source keeps the plugin's), so the card, the official catalog and the builtin
// runtime check always describe the version that actually runs.
func (s *Store) makeCurrent(ctx context.Context, v *VersionInfo) (sql.Result, error) {
	return s.DB.ExecContext(ctx, `UPDATE plugins SET current_version_id=?,
		name=CASE WHEN ?<>'' THEN ? ELSE name END,
		source=CASE WHEN ?<>'' THEN ? ELSE source END WHERE id=?`,
		v.ID, v.Manifest.Name, v.Manifest.Name, v.Source, v.Source, v.Manifest.ID)
}

// RepairOfficialSources marks a plugin official again when its current version is
// byte-for-byte an official catalog entry but the plugin row says otherwise — left by
// older builds that re-sourced the plugin when an unapproved local version was staged,
// which disabled its builtin runtime. Returns the repaired plugin ids.
func (s *Store) RepairOfficialSources(ctx context.Context) ([]string, error) {
	if OfficialVerifier == nil {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT p.id, v.id, v.content_hash FROM plugins p JOIN plugin_versions v ON v.id = p.current_version_id WHERE p.source <> ?`, SourceOfficial)
	if err != nil {
		return nil, err
	}
	type cur struct{ pid, vid string }
	var fix []cur
	for rows.Next() {
		var c cur
		var hash string
		if err := rows.Scan(&c.pid, &c.vid, &hash); err != nil {
			rows.Close()
			return nil, err
		}
		if OfficialVerifier(c.pid, hash) {
			fix = append(fix, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var done []string
	for _, c := range fix {
		if _, err := s.DB.ExecContext(ctx, `UPDATE plugin_versions SET source=? WHERE id=?`, SourceOfficial, c.vid); err != nil {
			return done, err
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE plugins SET source=? WHERE id=? AND current_version_id=?`, SourceOfficial, c.pid, c.vid); err != nil {
			return done, err
		}
		done = append(done, c.pid)
	}
	return done, nil
}

// Get returns a plugin with all versions, oldest first (same-second stages in insert
// order, so the last one is the newest staged version the review dialog reopens).
func (s *Store) Get(ctx context.Context, pluginID string) (*Info, error) {
	var in Info
	var cur sql.NullString
	var en int
	if err := s.DB.QueryRowContext(ctx, `SELECT id, name, enabled, current_version_id, source FROM plugins WHERE id=?`, pluginID).Scan(&in.ID, &in.Name, &en, &cur, &in.Source); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPluginNotFound
	} else if err != nil {
		return nil, err
	}
	in.Enabled = en == 1
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM plugin_versions WHERE plugin_id=? ORDER BY created_at, rowid`, pluginID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var x string
		_ = rows.Scan(&x)
		ids = append(ids, x)
	}
	rows.Close()
	for _, x := range ids {
		v, err := s.version(ctx, x)
		if err != nil {
			continue
		}
		in.Versions = append(in.Versions, *v)
		if cur.Valid && cur.String == x {
			vv := *v
			in.Current = &vv
		}
	}
	return &in, nil
}

// List returns all plugins.
func (s *Store) List(ctx context.Context) ([]Info, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM plugins ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var x string
		_ = rows.Scan(&x)
		ids = append(ids, x)
	}
	rows.Close()
	// Empty is [] on the wire, not null: the Extensions page reads .length.
	out := []Info{}
	for _, x := range ids {
		if in, err := s.Get(ctx, x); err == nil {
			out = append(out, *in)
		}
	}
	return out, nil
}

// SetSecret stores a declared secret for the plugin.
func (s *Store) SetSecret(ctx context.Context, pluginID, name, value string) error {
	in, err := s.installed(ctx, pluginID)
	if err != nil {
		return err
	}
	ok := false
	for _, d := range in.Current.Manifest.Permissions.Secrets {
		ok = ok || d == name
	}
	if !ok {
		return ErrSecretNotDeclared
	}
	return s.Secrets.Set(secretKey(pluginID, name), value)
}

func secretKey(pluginID, name string) string { return "plugin." + pluginID + "." + name }

// ResolveEnv expands ${secret:x} references for a plugin.
func (s *Store) ResolveEnv(pluginID string, env map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		out[k] = reSecretRef.ReplaceAllStringFunc(v, func(m string) string {
			name := reSecretRef.FindStringSubmatch(m)[1]
			val, _ := s.Secrets.Get(secretKey(pluginID, name))
			return val
		})
	}
	return out
}

// Uninstall removes triggers, secrets, the AI conversation, version rows and folders, and
// (unless keepData) kv and the data folder; dependents are handled by OnUninstall.
func (s *Store) Uninstall(ctx context.Context, pluginID string, keepData bool) error {
	in, err := s.Get(ctx, pluginID)
	if err != nil {
		return err
	}
	if s.OnUninstall != nil {
		s.OnUninstall(ctx, pluginID)
	}
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM trigger_bindings WHERE plugin_id=?`, pluginID)
	for _, v := range in.Versions {
		for _, sec := range v.Manifest.Permissions.Secrets {
			_ = s.Secrets.Delete(secretKey(pluginID, sec))
		}
		if fields, err := ParseSchema(v.Manifest.ConfigSchema); err == nil {
			for _, f := range fields {
				if f.WriteOnly {
					_ = s.Secrets.Delete(secretKey(pluginID, cfgSecretName(f.Key)))
				}
			}
		}
	}
	root := filepath.Join(s.Root, pluginID)
	if !keepData {
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM plugin_kv WHERE plugin_id=?`, pluginID)
		_ = os.RemoveAll(root)
	} else {
		// Keep only the plugin's own data folder. The version folders
		// (<root>/<hash16>) belong to version rows deleted below: nothing could
		// reach or reclaim them afterwards.
		if ents, err := os.ReadDir(root); err == nil {
			for _, e := range ents {
				if e.Name() != "data" {
					_ = os.RemoveAll(filepath.Join(root, e.Name()))
				}
			}
		}
	}
	// The AI build / iterate conversation is about the versions deleted below. Left
	// behind, it reappeared in the "AI 迭代" drawer of the next plugin that reused
	// this id (a fresh AI build of the same idea, a catalog or zip install).
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM plugin_ai_messages WHERE plugin_id=?`, pluginID)
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM plugin_versions WHERE plugin_id=?`, pluginID)
	_, err = s.DB.ExecContext(ctx, `DELETE FROM plugins WHERE id=?`, pluginID)
	if err == nil {
		s.changed(ctx, pluginID)
	}
	return err
}

// KVGet / KVSet are the plugin-private store.
func (s *Store) KVGet(ctx context.Context, pluginID, key string) (string, bool) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM plugin_kv WHERE plugin_id=? AND key=?`, pluginID, key).Scan(&v)
	return v, err == nil
}

// KVSet stores a value (max 64 KiB).
func (s *Store) KVSet(ctx context.Context, pluginID, key, value string) error {
	if len(value) > 64<<10 || len(key) > 256 {
		return errors.New("kv value too large")
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO plugin_kv(plugin_id, key, value) VALUES(?,?,?) ON CONFLICT(plugin_id, key) DO UPDATE SET value=excluded.value`, pluginID, key, value)
	return err
}

// MCPConfig builds the --mcp-config document for enabled plugins' connectors.
// sandbox replaces side-effect connectors with nothing (dry runs). include, if
// set, keeps only the connectors it accepts (server is "<plugin>__<connector>"):
// a run only gets the connectors it is bound to.
func (s *Store) MCPConfig(ctx context.Context, sandbox bool, include ...func(server, connector string) bool) ([]byte, int, error) {
	list, err := s.List(ctx)
	if err != nil {
		return nil, 0, err
	}
	servers := map[string]any{}
	for _, p := range list {
		if !p.Enabled || p.Current == nil {
			continue
		}
		for _, c := range p.Current.Manifest.Contributes.Connectors {
			if sandbox && c.SideEffects {
				continue
			}
			if len(include) > 0 && include[0] != nil && !include[0](p.ID+"__"+c.ID, c.ID) {
				continue
			}
			cmd, args := filepath.Join(p.Current.Dir, c.MCP.Command), c.MCP.Args
			if c.MCP.Builtin != "" {
				if BuiltinExe == "" {
					continue
				}
				cmd, args = BuiltinExe, append([]string{BuiltinArg, c.MCP.Builtin, "mcp"}, c.MCP.Args...)
			}
			// Connector secrets obey the same grants as plugin processes. Revoking
			// a secret must not leave it accessible through --mcp-config.
			permitted := map[string]bool{}
			for _, name := range p.Current.Manifest.Restrict(p.Current.Approved).Permissions.Secrets {
				permitted[name] = true
			}
			env := map[string]string{}
			for key, value := range c.MCP.Env {
				env[key] = reSecretRef.ReplaceAllStringFunc(value, func(ref string) string {
					name := reSecretRef.FindStringSubmatch(ref)[1]
					if !permitted[name] {
						return ""
					}
					secret, _ := s.Secrets.Get(secretKey(p.ID, name))
					return secret
				})
			}
			if c.MCP.Builtin != "" {
				// Official runtimes read their settings (incl. write-only secrets) from here;
				// the file holding this document is 0600, like ${secret:} refs above.
				cj, _ := json.Marshal(s.ActivationConfig(ctx, p.ID))
				env["TIDEBOT_PLUGIN_CONFIG"] = string(cj)
				env["TIDEBOT_PLUGIN_ID"] = p.ID
				for _, kv := range netproxy.Env() {
					if k, v, ok := strings.Cut(kv, "="); ok {
						env[k] = v
					}
				}
			}
			servers[p.ID+"__"+c.ID] = map[string]any{
				"command": cmd,
				"args":    args,
				"env":     env,
			}
		}
	}
	b, err := json.Marshal(map[string]any{"mcpServers": servers})
	return b, len(servers), err
}
