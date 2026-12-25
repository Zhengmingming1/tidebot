package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Zhengmingming1/tidebot/internal/db"
	"github.com/Zhengmingming1/tidebot/internal/i18n"
	"github.com/Zhengmingming1/tidebot/internal/notify"
	"github.com/Zhengmingming1/tidebot/internal/webui"
)

var urgentEvents = map[string]bool{EventAgentConfigChanged: true, EventBudgetBreached: true, EventBreakerTripped: true}

// NotificationKeys are the structured message keys stored with each notification.
// The WebUI renders "ntf.<key>.t" / "ntf.<key>.b" from its own i18n files
// (scripts/check-i18n.py checks every key here has both).
var NotificationKeys = []string{"run_finished", "run_failed", "run_interrupted", "approval_needed", "budget_breached", "budget_warning",
	"breaker_tripped", "skill_paused", "confirm_needed", "agent_config_changed", "update_available", "update_rolled_back", "plugin_notify", "disk_low", "channel_down", "channel_up", "generic", "test"}

// EventToMessage renders an event in the configured language (channels, tray) and
// also carries the message key + params so the WebUI can render it in the viewer's language.
func (a *App) EventToMessage(e Event) (notify.Message, bool) {
	a.syncLang(context.Background())
	name := e.TaskName
	shown := name
	if shown == "" {
		shown = i18n.T("desktop.quick_task")
	}
	m := notify.Message{Event: e.Kind, TaskID: e.TaskID, Urgent: urgentEvents[e.Kind], Key: e.Kind,
		Params: map[string]string{"name": name, "detail": e.Detail}}
	switch e.Kind {
	case EventRunFinished:
		if e.TaskID == "" || a.Policy == nil || !a.Policy.Get(context.Background(), e.TaskID).NotifySuccess {
			return m, false // success is silent unless enabled per task
		}
		if e.Unchanged {
			return m, false // same answer as last time and the task only wants news
		}
		m.Params["cost"] = strconv.FormatFloat(e.CostUSD, 'f', 4, 64)
		m.Title, m.Body = i18n.T("desktop.n.finished", shown), i18n.T("desktop.n.finished_body", e.CostUSD)
		answerMessage(e, &m, i18n.T)
	case EventRunFailed:
		m.Params["run"] = e.RunID
		m.Title, m.Body = i18n.T("desktop.n.failed", shown), e.Detail
		if e.Retries > 0 {
			m.Params["retries"] = strconv.Itoa(e.Retries)
			m.Body = i18n.T("notify.retried", e.Retries) + "\n" + e.Detail
		}
		if strings.HasPrefix(e.Detail, db.RunInterruptedMsg) {
			// routed like a failure (same rules), shown as "didn't finish, rerun it"
			m.Key = "run_interrupted"
			m.Title, m.Body = i18n.T("desktop.n.interrupted", shown), i18n.T("desktop.n.interrupted_body")
		}
	case EventApprovalNeeded:
		m.Params["count"] = strconv.Itoa(e.Count)
		m.Title, m.Body = i18n.T("desktop.n.approval", shown), i18n.T("desktop.n.approval_body", e.Count)
	case EventBudgetBreached:
		m.Title, m.Body = i18n.T("desktop.n.budget", shown), formatBudgetDetail(e.Detail, e.TaskID, e.TaskName)
	case EventBudgetWarning:
		m.Title, m.Body = i18n.T("desktop.n.budget_warn"), formatBudgetDetail(e.Detail, e.TaskID, e.TaskName)
	case EventBreakerTripped:
		// The detail is a failure class (rate_limit, unknown…): chat channels, email and the
		// tray get its words, not the class name; the WebUI renders it from params.
		m.Title, m.Body = i18n.T("notify.breaker", shown), i18n.T("notify.breaker_body", failureClassText(e.Detail))
		if e.Detail == SkillMissingDetail {
			// paused on the first firing, not after repeated failures
			m.Key, m.Params["detail"] = "skill_paused", ""
			m.Title, m.Body = i18n.T("notify.skill_paused", shown), i18n.T("notify.skill_paused_body")
		}
	case EventAgentConfigChanged:
		m.Params["run"] = e.RunID
		m.Title, m.Body = i18n.T("notify.agent_config", shown), e.Detail
	case EventUpdateAvailable, EventUpdateRolledBack:
		ver, rest, _ := strings.Cut(e.Detail, "\n")
		m.Params["v"], m.Params["detail"] = ver, rest
		m.Title, m.Body = updateMessage(e)
	case EventDiskLow:
		var free, total uint64
		_, _ = fmt.Sscanf(e.Detail, "%d/%d", &free, &total)
		m.Params["free"], m.Params["total"] = fmtBytesShort(free), fmtBytesShort(total)
		m.Params["detail"] = ""
		m.Title, m.Body = i18n.T("desktop.n.disk_low", m.Params["free"]), i18n.T("desktop.n.disk_low_body")
	case EventPluginNotify:
		m.Title, m.Body = e.Detail, ""
	case EventChannelDown, EventChannelUp:
		channelMessage(e, &m, i18n.T)
	default:
		m.Key = "generic"
		m.Params["kind"] = e.Kind
		m.Title, m.Body = e.Kind+": "+shown, e.Detail
	}
	return m, true
}

// failureClassText is the words for a policy.Classify class in the configured language;
// a class without its own words reads as "other error".
func failureClassText(class string) string {
	if k := "notify.cls." + class; i18n.T(k) != k {
		return i18n.T(k)
	}
	return i18n.T("notify.cls.unknown")
}

// answerMessage adds the start of the final answer to a success notice: chat robots and the
// bell get a plain-text excerpt, email the whole answer (as healthchecks puts the last ping
// body in its messages: clipped for chats, complete in email). The run id lets the bell open
// the run page.
func answerMessage(e Event, m *notify.Message, t func(string, ...any) string) {
	m.Params["run"] = e.RunID
	if strings.TrimSpace(e.Answer) == "" {
		return
	}
	ex, cut := notify.AnswerExcerpt(e.Answer)
	if ex == "" {
		return
	}
	m.Params["excerpt"] = ex
	head := m.Body
	m.Body = head + "\n\n" + ex
	if cut || e.AnswerCut {
		m.Params["cut"] = "1"
		m.Body += "\n\n" + t("notify.answer_more")
	}
	full := strings.TrimSpace(e.Answer)
	if e.AnswerCut {
		full += "\n\n" + t("notify.answer_capped")
	}
	m.LongBody = head + "\n\n" + full
}

// markAnswerSame records whether a succeeded run answered the same as the task's previous
// succeeded run (shown on the run page) and whether its success notice is skipped for it.
// Always compared, so turning the option on later already knows the last answer.
func (a *App) markAnswerSame(ctx context.Context, ev *Event) {
	if ev.RunID == "" || ev.TaskID == "" || a.Store == nil {
		return
	}
	rctx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	prev, err := a.Store.MarkAnswerSame(rctx, ev.RunID)
	if err != nil {
		a.Log.Warn("answer compare", "run", ev.RunID, "error", err)
		return
	}
	ev.AnswerSameAs = prev
	ev.Unchanged = prev != "" && a.Policy != nil && a.Policy.Get(rctx, ev.TaskID).NotifyChanged
}

// attachAnswer puts the stored (masked, capped) final answer on a success event when the
// task's success notice may carry it.
func (a *App) attachAnswer(ctx context.Context, ev *Event) {
	if ev.RunID == "" || ev.TaskID == "" || a.Policy == nil || a.Store == nil {
		return
	}
	if !a.Policy.Get(ctx, ev.TaskID).NotifyAnswer {
		return
	}
	rctx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	if txt, cut, err := a.Store.RunResult(rctx, ev.RunID); err == nil {
		ev.Answer, ev.AnswerCut = txt, cut
	}
}

// syncLang applies the "language" setting to server-rendered text (channels,
// tray). The desktop app also sets it; agentd had no other place that did.
func (a *App) syncLang(ctx context.Context) {
	if a.Auth == nil {
		return
	}
	lang, _ := a.settingString(ctx, "language")
	if lang == "auto" {
		lang = ""
	}
	if lang != "" {
		i18n.SetLang(lang)
	}
}

// runNotifier forwards bus events to channels and flushes the digest daily.
func (a *App) runNotifier(ctx context.Context) {
	ch := a.Events.Subscribe(128)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	lastDigest := ""
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			if m, ok := a.EventToMessage(e); ok {
				quiet, _ := a.settingString(ctx, "notify.quiet")
				if _, err := a.Notify.Dispatch(ctx, m, quiet); err != nil {
					a.Log.Warn("notify", "error", err)
				}
			}
		case now := <-tick.C:
			a.flushHeld(ctx)
			h := a.digestHour(ctx)
			local := now.In(a.Loc())
			day := local.Format("2006-01-02")
			if local.Hour() == h && lastDigest != day {
				lastDigest = day
				if _, err := a.Notify.FlushDigest(ctx); err != nil {
					a.Log.Warn("digest", "error", err)
				}
			}
		}
	}
}

// settingString reads a JSON-string setting (falls back to the raw value).
func (a *App) settingString(ctx context.Context, key string) (string, error) {
	raw, err := a.Auth.GetSetting(ctx, key)
	if err != nil || raw == "" {
		return "", err
	}
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		return s, nil
	}
	return raw, nil
}

func (a *App) rpcNotifyChannels(ctx context.Context, _ json.RawMessage) (any, error) {
	return a.Notify.Channels(ctx)
}

func (a *App) rpcNotifyAddChannel(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decode[struct {
		Kind   string            `json:"kind"`
		Name   string            `json:"name"`
		Config map[string]string `json:"config"`
		Secret string            `json:"secret"`
	}](raw)
	if err != nil {
		return nil, err
	}
	return a.Notify.AddChannel(ctx, p.Kind, p.Name, p.Config, p.Secret)
}

func (a *App) rpcNotifyRemoveChannel(ctx context.Context, raw json.RawMessage) (any, error) {
	p, _ := decode[struct {
		ID string `json:"id"`
	}](raw)
	if p.ID == "" {
		return nil, errors.New("id required")
	}
	return map[string]bool{"ok": true}, a.Notify.RemoveChannel(ctx, p.ID)
}

func (a *App) rpcNotifyAddRule(ctx context.Context, raw json.RawMessage) (any, error) {
	p, _ := decode[struct {
		Event     string `json:"event"`
		TaskID    string `json:"task_id"`
		ChannelID string `json:"channel_id"`
	}](raw)
	if p.Event == "" || p.ChannelID == "" {
		return nil, errors.New("event and channel_id required")
	}
	rid, err := a.Notify.AddRule(ctx, p.Event, p.TaskID, p.ChannelID)
	return map[string]string{"id": rid}, err
}

func (a *App) rpcNotifyTest(ctx context.Context, raw json.RawMessage) (any, error) {
	p, _ := decode[struct {
		ChannelID string `json:"channel_id"`
	}](raw)
	chs, err := a.Notify.Channels(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range chs {
		if c.ID == p.ChannelID {
			return map[string]bool{"ok": true}, a.Notify.SendTest(ctx, c, notify.Message{Event: "test", Key: "test", Title: i18n.T("notify.test")})
		}
	}
	return nil, errors.New("channel not found")
}

func (a *App) rpcNotifySettings(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := decode[struct {
		Quiet      *string `json:"quiet"`
		DigestHour *int    `json:"digest_hour"`
	}](raw)
	if err != nil {
		return nil, err
	}
	// Check everything before saving anything, so a bad hour doesn't leave the quiet
	// hours half-applied. An invalid window used to be stored as typed and then silently
	// ignored (quiet hours never applied while the page showed them set).
	var quiet string
	if p.Quiet != nil {
		if quiet, err = notify.NormalizeQuiet(*p.Quiet); err != nil {
			code := "quiet_format"
			if errors.Is(err, notify.ErrQuietSame) {
				code = "quiet_same"
			}
			return nil, &webui.CapabilityError{Status: http.StatusBadRequest, Code: code, Message: err.Error()}
		}
	}
	if p.DigestHour != nil && (*p.DigestHour < 0 || *p.DigestHour > 23) {
		return nil, &webui.CapabilityError{Status: http.StatusBadRequest, Code: "digest_hour_range", Message: "digest_hour 0..23"}
	}
	if p.Quiet != nil {
		b, _ := json.Marshal(quiet)
		if err := a.Auth.SetSetting(ctx, "notify.quiet", string(b)); err != nil {
			return nil, err
		}
	}
	if p.DigestHour != nil {
		b, _ := json.Marshal(strconv.Itoa(*p.DigestHour))
		if err := a.Auth.SetSetting(ctx, "notify.digest_hour", string(b)); err != nil {
			return nil, err
		}
	}
	q, _ := a.settingString(ctx, "notify.quiet")
	return map[string]string{"quiet": q, "digest_hour": strconv.Itoa(a.digestHour(ctx))}, nil
}

// notifyQuietShown is the stored quiet-hours setting as the settings page shows it:
// tidied ("9:00-17:00" → "09:00-17:00") when it applies, else as stored with the
// reason it never applied ("quiet_format" / "quiet_same"). Windows like "24:00-08:00"
// or "22:00-22:00" saved before the server checked them still showed as set while
// quiet hours were off every day; now the box is marked and says so.
func notifyQuietShown(stored string) (shown, bad string) {
	n, err := notify.NormalizeQuiet(stored)
	switch {
	case err == nil:
		return n, ""
	case errors.Is(err, notify.ErrQuietSame):
		return stored, "quiet_same"
	default:
		return stored, "quiet_format"
	}
}

// DefaultDigestHour is when the daily digest goes out before the owner picks an hour.
const DefaultDigestHour = 20

// digestHour is the hour the daily digest is sent. An unset setting is the default
// hour, reported as such so the settings page shows 20:00 (it showed "Off" while the
// digest still went out at 20:00).
func (a *App) digestHour(ctx context.Context) int {
	if v, _ := a.settingString(ctx, "notify.digest_hour"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < 24 {
			return n
		}
	}
	return DefaultDigestHour
}

// flushHeld sends what quiet hours held back, once the window is over (checked every
// minute by runNotifier, so also after a restart that missed the window's end).
func (a *App) flushHeld(ctx context.Context) {
	if a.Notify == nil {
		return
	}
	quiet, _ := a.settingString(ctx, "notify.quiet")
	a.syncLang(ctx)
	if _, err := a.Notify.FlushHeld(ctx, quiet, func(n int) string { return i18n.T("notify.held_title", n) }); err != nil {
		a.Log.Warn("notify held", "error", err)
	}
}
