package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/Zhengmingming1/tidebot/internal/i18n"
	"github.com/Zhengmingming1/tidebot/internal/ipc"
	"github.com/Zhengmingming1/tidebot/internal/notify"
	"github.com/Zhengmingming1/tidebot/internal/plugin"
)

// pluginErr maps the plugins.* store errors (before: all 500 with an English string):
// unknown / uninstalled plugin 404 not_found, unknown version 404 version_not_found,
// another plugin's version 400 version_mismatch, a version whose permissions were never
// approved 409 not_approved, a staged-but-never-approved plugin 409 not_installed, a
// permission or secret the manifest does not declare 400 bad_permission / bad_secret,
// a refused config value 400 bad_config (message names the field). Anything else
// (a database failure) stays a 500.
func pluginErr(err error) error {
	var ce *plugin.ConfigError
	switch {
	case errors.Is(err, plugin.ErrPluginNotFound):
		return capError(404, "not_found", "plugin not found")
	case errors.Is(err, plugin.ErrVersionNotFound):
		return capError(404, "version_not_found", "plugin version not found")
	case errors.Is(err, plugin.ErrVersionNotOfPlugin):
		return capError(400, "version_mismatch", "this version belongs to another plugin")
	case errors.Is(err, plugin.ErrVersionNotApproved):
		return capError(409, "not_approved", "permissions of this version were never approved; approve it from the update review first")
	case errors.Is(err, plugin.ErrNotInstalled):
		return capError(409, "not_installed", "no version of this plugin was approved yet; finish the install review first")
	case errors.Is(err, plugin.ErrPermissionNotRequested):
		return capError(400, "bad_permission", err.Error())
	case errors.Is(err, plugin.ErrSecretNotDeclared):
		return capError(400, "bad_secret", err.Error())
	case errors.As(err, &ce):
		return capError(400, "bad_config", ce.Msg)
	}
	return err
}

// needID refuses a plugin call without an id before it reaches the store.
func needID(id string) error {
	if strings.TrimSpace(id) == "" {
		return capError(400, "bad_request", "id required")
	}
	return nil
}

type rpcFunc = func(context.Context, json.RawMessage) (any, error)

// extRPC returns the plugin/trigger/pack/system methods. They are served over IPC and,
// for the owner's WebUI session, through /api/rpc/<method>.
func (a *App) extRPC() map[string]rpcFunc {
	m := map[string]rpcFunc{
		"free_pool.status": func(ctx context.Context, _ json.RawMessage) (any, error) {
			return a.freePoolStatus(ctx), nil
		},
		"free_pool.models": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, err := decode[struct {
				Refresh bool `json:"refresh"`
			}](raw)
			if err != nil {
				return nil, err
			}
			return a.freePoolModels(ctx, p.Refresh)
		},
		// Settings page: channels without URLs or secrets (robot URLs carry the access token).
		"notify.overview": func(ctx context.Context, _ json.RawMessage) (any, error) {
			list, err := a.Notify.Summaries(ctx)
			if err != nil {
				return nil, err
			}
			groups := []string{}
			for _, g := range notify.EventGroups {
				groups = append(groups, g.ID)
			}
			q, _ := a.settingString(ctx, "notify.quiet")
			q, bad := notifyQuietShown(q)
			out := map[string]any{"channels": list, "quiet": q, "digest_hour": strconv.Itoa(a.digestHour(ctx)), "groups": groups, "defaults": notify.DefaultGroups}
			if bad != "" {
				out["quiet_error"] = bad
			}
			return out, nil
		},
		// Add / edit a channel from the WebUI; URL and secret are write-only (blank keeps).
		"notify.channel_save": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, err := decode[struct {
				ID string `json:"id"`
				notify.Input
			}](raw)
			if err != nil {
				return nil, err
			}
			c, err := a.Notify.Save(ctx, p.ID, p.Input)
			if err != nil {
				return nil, err
			}
			return map[string]string{"id": c.ID}, nil
		},
		"notify.channel_enable": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID      string `json:"id"`
				Enabled bool   `json:"enabled"`
			}](raw)
			return map[string]bool{"ok": true}, a.Notify.SetEnabled(ctx, p.ID, p.Enabled)
		},
		// Test what is in the form (saved or not); blank URL / secret use the stored ones.
		"notify.channel_test": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, err := decode[struct {
				ID string `json:"id"`
				notify.Input
			}](raw)
			if err != nil {
				return nil, err
			}
			a.syncLang(ctx)
			m := notify.Message{Event: "test", Key: "test", Title: i18n.T("notify.test"), Body: i18n.T("notify.test_body")}
			if err := a.Notify.Test(ctx, p.ID, p.Input, m); err != nil {
				return nil, err
			}
			return map[string]bool{"ok": true}, nil
		},
		"notify.channel_remove": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID string `json:"id"`
			}](raw)
			if p.ID == "" {
				return nil, errors.New("id required")
			}
			return map[string]bool{"ok": true}, a.Notify.RemoveChannel(ctx, p.ID)
		},
		"notify.settings": a.rpcNotifySettings,
		"backups.list":    func(ctx context.Context, _ json.RawMessage) (any, error) { return a.ListBackups(ctx) },
		// WebUI backups never include secrets (no passphrase over the wire).
		"backups.create": func(ctx context.Context, _ json.RawMessage) (any, error) {
			p, err := a.CreateBackup(ctx, BackupOptions{Kind: "manual"})
			if err != nil {
				return nil, err
			}
			return map[string]string{"path": p}, nil
		},
		// Deletes the file only for archives in the backups folder; see DeleteBackup.
		"backups.delete": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID string `json:"id"`
			}](raw)
			return a.DeleteBackup(ctx, p.ID)
		},
		"plugins.list": func(ctx context.Context, _ json.RawMessage) (any, error) { return a.Plugins.List(ctx) },
		"plugins.get": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct{ ID string }](raw)
			if err := needID(p.ID); err != nil {
				return nil, err
			}
			in, err := a.Plugins.Get(ctx, p.ID)
			if err != nil {
				return nil, pluginErr(err)
			}
			return map[string]any{"plugin": in, "running": a.PluginHost.Running(p.ID), "breaker_open": a.PluginHost.BreakerOpen(p.ID)}, nil
		},
		// stage = install or upgrade step 1; the response lists permissions (and new ones vs current)
		"plugins.stage": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				Dir  string `json:"dir"`
				Hash string `json:"hash"`
			}](raw)
			if p.Dir == "" {
				return nil, errors.New("dir required")
			}
			v, err := a.Plugins.Stage(ctx, p.Dir, p.Hash)
			if err != nil {
				return nil, err
			}
			var newPerms []string
			if in, err := a.Plugins.Get(ctx, v.Manifest.ID); err == nil && in.Current != nil {
				newPerms = newPermsOf(in.Current.Approved, v.Requested)
			} else {
				newPerms = v.Requested
			}
			return map[string]any{"version": v, "new_permissions": newPerms}, nil
		},
		"plugins.approve": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				VersionID   string   `json:"version_id"`
				Permissions []string `json:"permissions"`
			}](raw)
			if strings.TrimSpace(p.VersionID) == "" {
				return nil, capError(400, "bad_request", "version_id required")
			}
			// Consent is per item: anything not listed is declined and stays off.
			if err := a.Plugins.Grant(ctx, p.VersionID, p.Permissions); err != nil {
				return nil, pluginErr(err)
			}
			return map[string]bool{"ok": true}, nil
		},
		"plugins.permission": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID         string `json:"id"`
				Permission string `json:"permission"`
				Granted    bool   `json:"granted"`
			}](raw)
			if err := needID(p.ID); err != nil {
				return nil, err
			}
			if err := a.Plugins.SetPermission(ctx, p.ID, p.Permission, p.Granted); err != nil {
				return nil, pluginErr(err)
			}
			a.PluginHost.Stop(p.ID) // restart with the new grant set on next use
			return map[string]bool{"ok": true}, nil
		},
		"plugins.config_get": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct{ ID string }](raw)
			if err := needID(p.ID); err != nil {
				return nil, err
			}
			cv, err := a.Plugins.GetConfig(ctx, p.ID)
			if err != nil {
				return nil, pluginErr(err)
			}
			return cv, nil
		},
		"plugins.config_set": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID     string         `json:"id"`
				Values map[string]any `json:"values"`
			}](raw)
			if err := needID(p.ID); err != nil {
				return nil, err
			}
			if err := a.Plugins.SetConfig(ctx, p.ID, p.Values); err != nil {
				return nil, pluginErr(err)
			}
			a.PluginHost.Stop(p.ID)
			return map[string]bool{"ok": true}, nil
		},
		"plugins.rollback": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID        string `json:"id"`
				VersionID string `json:"version_id"`
			}](raw)
			if p.ID == "" || p.VersionID == "" {
				return nil, capError(400, "bad_request", "id and version_id required")
			}
			// stop the running process only once the switch went in: a refused rollback
			// (another plugin's or an unapproved version) leaves the plugin running
			if err := a.Plugins.SetCurrent(ctx, p.ID, p.VersionID); err != nil {
				return nil, pluginErr(err)
			}
			a.PluginHost.Stop(p.ID)
			return nil, nil
		},
		"plugins.enable": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID      string `json:"id"`
				Enabled bool   `json:"enabled"`
			}](raw)
			if err := needID(p.ID); err != nil {
				return nil, err
			}
			if !p.Enabled {
				a.PluginHost.Stop(p.ID)
			}
			return nil, pluginErr(a.Plugins.SetEnabled(ctx, p.ID, p.Enabled))
		},
		"plugins.uninstall": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID       string `json:"id"`
				KeepData bool   `json:"keep_data"`
			}](raw)
			if err := needID(p.ID); err != nil {
				return nil, err
			}
			return nil, pluginErr(a.Plugins.Uninstall(ctx, p.ID, p.KeepData))
		},
		"plugins.set_secret": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID    string `json:"id"`
				Name  string `json:"name"`
				Value string `json:"value"`
			}](raw)
			if err := needID(p.ID); err != nil {
				return nil, err
			}
			return nil, pluginErr(a.Plugins.SetSecret(ctx, p.ID, p.Name, p.Value))
		},
		"plugins.reset_breaker": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct{ ID string }](raw)
			a.PluginHost.ResetBreaker(p.ID)
			return nil, nil
		},
		"triggers.list": func(ctx context.Context, _ json.RawMessage) (any, error) { return a.listTriggers(ctx) },
		"triggers.create": func(ctx context.Context, raw json.RawMessage) (any, error) {
			in, err := decode[TriggerBinding](raw)
			if err != nil {
				return nil, err
			}
			return a.createTrigger(ctx, in)
		},
		"triggers.enable": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				ID      string `json:"id"`
				Enabled bool   `json:"enabled"`
			}](raw)
			v := 0
			if p.Enabled {
				v = 1
			}
			res, err := a.DB.ExecContext(ctx, `UPDATE trigger_bindings SET enabled=? WHERE id=?`, v, p.ID)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, errors.New("trigger not found")
			}
			return map[string]bool{"ok": true}, nil
		},
		// triggers.test fires the binding with a sample payload (marked as a test) so the run
		// shows up in run history. Same rate limit and "task must be active" rule as real events.
		"triggers.test": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct{ ID string }](raw)
			b, err := a.getTrigger(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			if !b.Enabled {
				return nil, errors.New("trigger is disabled")
			}
			payload := `{"test":true,"note":"test event sent from tidebot"}`
			if err := a.fireTask(b.ID, b.TaskID, b.Kind, b.Kind+"-test:"+b.ID, payload); err != nil {
				return nil, err
			}
			return map[string]bool{"ok": true}, nil
		},
		"triggers.delete": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct{ ID string }](raw)
			return nil, a.deleteTrigger(ctx, p.ID)
		},
		"packs.export": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct {
				Name    string   `json:"name"`
				TaskIDs []string `json:"task_ids"`
				Out     string   `json:"out"`
			}](raw)
			if p.Out == "" || len(p.TaskIDs) == 0 {
				return nil, errors.New("out and task_ids required")
			}
			h, err := a.ExportPack(ctx, p.Name, p.TaskIDs, p.Out)
			return map[string]string{"path": p.Out, "sha256": h}, err
		},
		"packs.import": func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, _ := decode[struct{ File string }](raw)
			return a.ImportPack(ctx, p.File)
		},
	}
	for k, v := range a.officialRPC() {
		m[k] = v
	}
	for k, v := range a.priceCatalogRPC() {
		m[k] = v
	}
	for k, v := range a.pricingRPC() {
		m[k] = v
	}
	for k, v := range a.networkRPC() {
		m[k] = v
	}
	for k, v := range a.pluginAIRPC() {
		m[k] = v
	}
	for k, v := range a.systemRPC() {
		m[k] = v
	}
	for k, v := range a.storageRPC() {
		m[k] = v
	}
	for k, v := range a.powerRPC() {
		m[k] = v
	}
	for k, v := range a.timezoneRPC() {
		m[k] = v
	}
	for k, v := range a.schedPauseRPC() {
		m[k] = v
	}
	for k, v := range a.quietRPC() {
		m[k] = v
	}
	// Skill optimizer (review / canary) is reachable from the WebUI too.
	a.registerSkillRPC(func(n string, h func(context.Context, json.RawMessage) (any, error)) { m[n] = h })
	return m
}

func newPermsOf(prev, next []string) []string {
	have := map[string]bool{}
	for _, p := range prev {
		have[p] = true
	}
	out := []string{}
	for _, p := range next {
		if !have[p] {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) registerRPC3(srv *ipc.Server) {
	for k, v := range a.extRPC() {
		srv.Register(k, v)
	}
}

// CallExt runs one ext method (WebUI bridge).
func (a *App) CallExt(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	f, ok := a.extRPC()[method]
	if !ok {
		return nil, errors.New("unknown method")
	}
	out, err := f(ctx, raw)
	if err != nil {
		return nil, err
	}
	return ipc.EmptyList(out), nil
}
