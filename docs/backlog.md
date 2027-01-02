# tidebot backlog

One small round a day: what shipped, what we learned (and from which project),
and ideas for later. Releases are cut weekly; these entries feed the notes.

## 2026-10-20

**Done**

- **Quitting no longer abandons running runs.** Desktop Quit, Ctrl+C and SIGTERM
  (systemd, Docker, logout) used to end the process with runs still going. Each run
  stayed "running" until the next start closed it as interrupted, with $0 spend, and
  Claude Code's process group could outlive the core. Now quitting stops the
  scheduler, refuses new runs (retries, webhooks, buttons) and releases runs still
  waiting for a slot. Running runs get `shutdown_grace` (default 5s,
  `TIDEBOT_SHUTDOWN_GRACE`) to finish on their own. Anything still going after that is
  stopped: its process tree is killed, the row is closed as `canceled` with the
  tokens used so far, and the run log ends with "tidebot is quitting — run stopped".
  The final write gets at most 3s, so quitting always takes under ~8s, which stays
  inside Docker's 10s stop timeout. Run detail shows the reason in your language:
  「已停止：tidebot 退出时这次运行还没结束…」 (`Runner.Drain`, `App.drainRuns`).
- A run stopped this way is not a failure. There's no "run failed" notice, no retry,
  and it doesn't count toward the circuit breaker (before, three quits in a row could
  pause a task).
- **agentd:** a second Ctrl+C / SIGTERM quits right away, and the log says so.
  A blocking `agentctl tasks run` is no longer canceled the moment the signal arrives.
  IPC stays up while runs drain, so a second core can't start and "recover" runs that
  are still writing.
- **Desktop on macOS:** Wails ends the process inside `[NSApp terminate:]`, so
  nothing after `app.Run()` ever ran on Mac: no core shutdown and no relaunch after a
  self-update. Core shutdown (and the relaunch) now runs from `PostShutdown`, which
  fires on all three platforms after the window, tray and single-instance lock are
  gone. It's guarded so it only runs once.
- WebUI shutdown is bounded at 2s. An open live-log stream (SSE) never goes idle, and
  before this `http.Server.Shutdown` waited on it with no deadline.

**Learned**

- n8n `packages/cli/src/active-executions.ts`: `shutdown()` first disables
  concurrency control "so that throttled executions cannot resume during shutdown",
  then waits for active executions. `cancelRunningExecutions()` /
  `recordAsCancelled()` record the cancel under a write deadline "so a stalling
  database cannot hold up shutdown". `Runner.Drain` follows the same shape: release
  the queue → grace → cancel → bounded write.
- n8n `packages/cli/src/commands/base-command.ts` `onTerminationSignal()`: a
  force-shutdown timer (`gracefulShutdownTimeoutInS`) and "Already shutting down" on a
  repeat signal. `start.ts` `stopProcess()` stops triggers before
  `ActiveExecutions.shutdown()`. We use Go's `signal.NotifyContext` stop func, which
  restores the default handler so a second signal kills the process.
- Uptime Kuma `server/server.js` `shutdownFunction()`: stop the server, stop each
  monitor, then close the database. It runs under `http-graceful-shutdown` with a 30s
  timeout and `forceExit`. Same order as ours: scheduler → runs → WebUI → IPC → DB.
- Wails v3 beta.30 `pkg/application/application_darwin_delegate.m`
  (`applicationShouldTerminate` returns `NSTerminateNow` after `cleanup()`) and
  `application_options.go` (`PostShutdown`: "on platforms where the Run() method does
  not return"). That's why the Mac path never reached the code after `Run()`.
- Reproduce: `scripts/demo-webui.sh`, restart agentd with
  `TIDEBOT_MOCK_STEPS=60 TIDEBOT_SHUTDOWN_GRACE=2s`, start a task, open its live log,
  `kill -TERM`. It exits in ~2.6s with the row `canceled` and no orphaned children.

**Ideas for later**

1. Tray Quit while runs are going: show "退出并停止 2 个运行？" via Wails `ShouldQuit`,
   or put the count in the menu item label.
2. Save partial token usage during a run, every N requests (still open). Quit now
   records usage, but a crash or power loss still records $0.
3. Optional "rerun runs stopped by quit/crash on next start" per task, off by default.
4. Docker/compose docs: `stop_grace_period` when raising `shutdown_grace` above 5s.
5. Favicon badge; refresh README screenshots at the Friday release (carried over).

### 2026-10-20 (third pass): export spend as CSV

**Done**

- **Spend → 花在哪了 has a download button** (next to 7 天 / 30 天 / 全部). It saves
  `tidebot-spend_<first day>_to_<today>.csv` with one row per run in the selected range:
  date, time (server zone), task (快速运行 for ad-hoc runs), run id, bucket, provider,
  model, status, requests, input / output / cache read / cache write tokens, amount
  in the display currency, currency, pricing source (按单价计算 / 估算 / 订阅套餐 …).
  The header and labels follow the UI language. A UTF-8 BOM is added so Excel shows Chinese
  task names correctly. Details are in the button's tooltip.
- **Safety:** same session auth as the rest of `/api/` (GET only). Free-text cells
  (task names, provider/model ids) that start with `= + - @`, tab or CR get a leading `'`
  so a spreadsheet won't run them as formulas (OWASP CSV injection). Every value comes from
  parameterized SQL. The response is `no-store`. The file is capped at 100k rows.
- **Resource use:** the CSV is built in memory and written after the query finishes. The
  store has a single connection, so streaming to a slow client would block the scheduler.
  The all-time first-day lookup also runs before the cursor opens. The first version
  deadlocked on exactly this, and the test caught it.
- Tooltips on the last control of a card header now open leftwards instead of being cut off
  at the window edge.

**Learned**

- LiteLLM `ui/litellm-dashboard/src/app/(dashboard)/usage/_components/components/EntityUsage/teamUserSpend.ts`:
  `Papa.unparse(…, { escapeFormulae: true })`, and the file name carries the range
  (`team_user_spend_<start>_to_<end>.csv`). `TeamUserSpendCard.tsx` puts a small
  "Download CSV" button on the usage card. `src/components/TeamsPage/teamsCsvExport.ts`
  does the same for the teams table. We borrowed formula escaping, the range in the filename
  and the button on the card itself.
- `fetch().text()` drops a UTF-8 BOM. Download through `res.blob()` to keep the
  bytes as the server sent them.

**Ideas for later**

1. Export the current breakdown (grouped rows) as well as per-run rows.
2. Report the silent warning when a task duplicate couldn't copy budgets/policy (from the second pass).

### 2026-10-20 (second pass): duplicate a task

**Done**

- **Duplicate task.** There's a copy icon next to delete on task detail; hovering it explains
  what's copied. It makes "Daily Report 副本" (or "Daily Report (copy)" in English) and opens it.
  Undo in the toast archives the copy again. The copy keeps the full current spec
  (prompt, goal, amended constraints, skill binding, allowed tools, budget cap,
  timeout), the schedule, task budgets and the run policy. It **starts paused**, so a
  scheduled task never fires twice by accident. It gets a fresh v1. Runs, version
  history, triggers/webhooks (their tokens must stay unique) and per-task notification
  rules are not copied. The name is made unique on the server ("副本 2", "副本 3", …,
  cut to 80 characters with the number kept), and archived tasks don't block a name.
- API: `POST /api/tasks/{id}/duplicate {name?}` (session + CSRF like the rest of
  `/api/tasks/`), `tasksvc.Duplicate`, `tasksvc.UniqueName`.

**Learned**

- n8n `packages/frontend/editor-ui/src/features/workflows/components/DuplicateWorkflowDialog.vue`
  strips `active`/`activeVersion`/ids before `saveAsNewWorkflow`, so a copy is never
  live. The name comes from `getDuplicateCurrentWorkflowName` in
  `packages/frontend/editor-ui/src/app/stores/workflows.store.ts`: it asks the server
  for a free name. We do the same: paused copy, server-side unique name.
- Uptime Kuma `src/pages/EditMonitor.vue` (`isClone`) clears the push token and
  other per-instance fields and names the clone `$t("cloneOf", [name])`. That's
  why we don't copy webhook triggers.

**Ideas for later**

1. "Duplicate" in the task list row menu and the command palette (`d` on task detail).
2. Optionally copy triggers too, with new webhook tokens.

## 2026-10-19

**Done**

- **Runs left over by a crash are closed on the next start.** If the core died mid-run
  (crash, force quit, laptop out of battery, OS restart), the run stayed "running"
  forever: Home showed it as live, the tray counted it, and with the default overlap
  policy `skip` the task never fired again. Now the core closes those rows as
  `canceled` with a stable `interrupted:` message before the scheduler starts, and sends
  one "运行中断 / Run interrupted" notice per run (at most 5). These go through the same
  rules as failures, so a "run failed" email rule covers them too. Run detail shows the
  reason in the viewer's language (`internal/app/recover.go`,
  `Store.RecoverInterruptedRuns`).
- **One core per IPC path on macOS/Linux.** `ipc.Listen` used to delete the socket
  file without checking it, so starting agentd while the desktop app was running
  quietly took over the socket and two schedulers shared one database. Now it dials
  first: a socket that answers is refused with `ipc.ErrInUse`, and a stale one is
  replaced. Windows already got this from the first-instance named pipe. Hitting
  `ErrInUse` no longer counts as a failed start for the self-update rollback.
- **Relative times stay true.** "5 分钟前" used to freeze when you left a page open.
  Now there's one shared 30s ticker (paused while the window is hidden), and hovering a
  relative time shows the full local date and time zone. This covers task detail,
  triggers, the amendment thread, optimizer proposals and the version tree.
- **Tab title shows the page and live state:** `▶ 2 个运行中 · 任务 – tidebot`, `⚠` when
  Claude Code or the provider needs a look, and the item name on detail pages.
- Wording: task status "active" is now **已启用** instead of 运行中, which looked the
  same as the run status "running" in the same table.

**Learned**

- n8n handles the same failure at startup: `packages/cli/src/eventbus/message-event-bus/message-event-bus.ts`
  (`performStartupRecovery`) collects unfinished executions and calls
  `ExecutionCrashService.markAsCrashed(ids, 'startup-recovery')`
  (`packages/cli/src/executions/execution-crash.service.ts`). The repository
  (`packages/@n8n/db/src/repositories/execution.repository.ts`) guards the transition
  on status and announces each crashed execution. tidebot does the same with a status
  guard in the UPDATE and a per-run notice. It reuses `canceled` rather than adding a
  new status, so stats, filters and the rerun button work unchanged.
- n8n `packages/frontend/@n8n/composables/src/useDocumentTitle.ts`: status prefix
  (🔄 / ⚠️ / ▶️) + name + product. That's the shape we used for the tab title.
- Open WebUI `src/lib/components/workspace/Skills.svelte`: `dayjs().fromNow()` inside a
  `Tooltip` whose content is the full `LLLL` date. Open WebUI doesn't refresh the text
  afterwards; we added the shared ticker.
- Restarting the demo with `scripts/demo-webui.sh` + kill reproduces the orphaned run.
  A rerun of the audit is a quick way to catch this class of bug.

**Ideas for later**

1. Save partial token usage during a run (every N requests) so interrupted runs still
   count toward spend and budgets. Right now they record $0.
2. Optional "rerun interrupted scheduled runs on start" per task (Cronicle/n8n-style
   recovery), off by default because runs aren't guaranteed idempotent.
3. Graceful quit: on desktop Quit / SIGTERM, wait a few seconds for running runs to
   write their final state before closing the database.
4. Favicon badge (dot) for failures/needs-confirmation, alongside the title prefix.
5. Refresh README screenshots (the task status pill now reads 已启用) at the Friday
   release.

## 2026-10-20 (UI pass): five visible fixes, two of them auto-fill

I audited every page at 1024×655 and 1440×900 in zh-CN. I picked the five weak spots
that showed up most, plus two smaller fixes I made along the way. Before/after shots
are kept outside the repo.

| # | Kind | What changed | Borrowed idea from |
|---|------|--------------|--------------------|
| 1 | visual | **Buttons page cards**: left-aligned on a fixed rhythm. Each card has a tinted icon tile, a title with a 2-line description, and a footer naming the target. Edit, delete and run show on hover (always on touch). | Open WebUI `src/lib/components/workspace/Models.svelte` (`group-hover` actions, `line-clamp`/`truncate`) |
| 2 | visual | **Spend chart**: every day of the range is on the axis, zero days show as grey stubs and today is highlighted. The scale is rounded to $top/$mid/$0 with gridlines. Each bar has a tooltip with date + amount, and an all-zero range shows an empty state. | Uptime Kuma `src/components/HeartbeatBar.vue` (fixed slots with empty placeholders, per-beat tooltip) |
| 3 | visual | **Log viewer**: a one-row icon toolbar with tooltips. Rows read like a transcript: repeated timestamps are muted, and `assistant:` is dropped. Tool calls show as a chip with a one-line input preview (command / file / pattern) and expand on click. | opcode `src/components/ToolWidgets.tsx` (`BashWidget`, `ReadWidget`) and `src/components/StreamMessage.tsx` |
| 4 | auto-fill | **New task**: the instruction comes first. Writing "每个工作日早上 9 点半汇总…" or "every Monday at 9:30am…" fills the name and the schedule (`POST /api/tasks/infer`, zh+en rules). A schedule is only filled when a frequency word is there. Fields the user has edited are never overwritten, and an 自动 pill plus a note say what was filled. The default provider falls back to one with a key, and choosing a skill names the task. | Open WebUI `backend/open_webui/utils/task.py` (`title_generation_template`: name a chat from its first message). Here it's done with deterministic rules, no model call. |
| 5 | auto-fill | **Add provider**: paste a Base URL, an `export ANTHROPIC_…` block, or a Claude Code `settings.json` env object. That picks the preset and completes a bare host to the official endpoint (also stripping `/v1/messages`). It fills a free name (`deepseek-2` if taken), the auth header, models and extra env. A URL pasted into the key box moves to Base URL. Only the first 7 key characters go to the server, which is enough to spot `sk-ant-`. | Cherry Studio `src/shared/utils/api/format.ts` (`formatApiHost`: normalize what users paste as the API host) |
| + | visual | Runs table: one line per row, with a provider/model column instead of repeating the task name. | — |
| + | usability | Dialogs: sticky header with a close button (Esc in its tooltip), sticky action bar, and edge shadows while scrolled, so long forms fit 1024×655. | shadcn/ui `apps/v4/registry/new-york-v4/ui/dialog.tsx` (`showCloseButton`, `DialogHeader`/`DialogFooter`) |

Ideas only, no code copied. Every new string is escaped, nothing is inline (CSP), and
the infer endpoints are POST + CSRF so prompts stay out of URLs and logs.

**Ideas for later**

1. Task auto-fill could also suggest a budget from the provider's recent per-run cost
   (the spend data is already there) and a timeout from the skill's past durations.
2. Plugin config forms: prefill from the manifest's examples and remember the last
   values per plugin.
3. Button form: suggest an icon from the label and target ("备份" → database, "报告" → doc).
4. Provider auto-fill: offer "check models" right after a paste once the key is saved.

## 2026-10-21 (10:00): storage settings — see what the data folder takes and clean it from the WebUI

Category: **resource usage** (disk). The last two rounds were reliability (graceful quit)
and UI/auto-fill, so this one goes to resources.

**Done**

- **Settings › Data › Storage card.** A stacked bar plus legend shows how much space run
  logs, artifacts, the database (incl. WAL) and backups take. File counts are in the
  hover tooltips, and the total sits in the card header. Hovering the ⓘ next to the
  total shows what lives there and the last cleanup (automatic or manual, time + amount
  freed), so none of that meta info sits inline.
- **Retention is now a setting instead of a hard-coded constant.** You can set how long
  to keep run logs and artifacts (7 days up to 365, or forever), how many of each task's
  latest runs to always keep, and a size cap (1–50 GB or no cap). All four are dropdowns
  with no typing, and they autosave with 已保存 ✓. The 6-hourly background job and
  `retention.run` use the stored policy. A corrupt or out-of-range stored value falls back
  to the defaults (30 d / 90 d / 20 / 10 GB) rather than deleting more than expected.
- **立即清理 / Clean up now with a preview.** The row says what the current rules would
  delete ("可删除 31 个文件，释放 28.3 MB"), and the preview follows any dropdown change
  immediately. The button is disabled when there's nothing to delete. The confirm dialog
  repeats the numbers and what's kept (important runs, the latest N per task, run history
  and spend).
- **压缩数据库 / Shrink database.** `VACUUM` + `wal_checkpoint(TRUNCATE)`. The button only
  enables when at least 1 MB of SQLite free pages (`freelist_count × page_size`) can be
  returned to the disk. Otherwise the row says the database is already compact.
- **Fix:** the size cap could delete the log of a run that was **still running**. Queued
  and running runs are now protected like important ones. Also `LogDays/ArtifactDays = 0`
  now means "forever" (before, 0 would have deleted everything on the next tick).
- The command palette has "设置 › 存储空间", which jumps to `#/settings/data/storage`.
- New RPCs (WebUI via `/api/rpc/`, CSRF + session like the rest): `storage.get`,
  `storage.settings` (partial update, range-checked), `storage.cleanup`, `storage.vacuum`.
  Responses carry sizes and counts only, never paths or file names.
- Tests: `internal/app/storage_test.go` covers the preview not touching files, running
  runs being protected, forever=0, partial updates and validation, the corrupt-setting
  fallback, the auto tick using the stored policy and recording only when it freed
  something, and VACUUM returning space.

**Inspiration**

- Uptime Kuma `src/components/settings/MonitorHistory.vue`: "keep data for N days, 0 =
  infinite", with the SQLite size shown right on the "Shrink Database" (VACUUM) button.
  `server/jobs/clear-old-data.js` re-reads the setting on every run, falls back to the
  default when it can't be parsed, and treats < 1 as "don't delete". tidebot uses the
  same semantics. What tidebot adds: per-kind usage, a dry-run preview before deleting,
  and the cleanup record in a tooltip.

**Learned**

- In WAL mode a `VACUUM` alone doesn't shrink the files on disk until a checkpoint runs.
  `PRAGMA wal_checkpoint(TRUNCATE)` right after makes the saving visible immediately.
- Splitting retention into plan + apply made the preview free. The same plan drives
  the button state, the confirm text and the actual delete, so they can't disagree.

**Ideas for later**

1. Per-task retention override (e.g. keep a noisy "every 5 min" task's logs for 3 days only).
2. Show the biggest tasks by log size in the storage tooltip/drawer so users know which task
   to tune.
3. Warn (notification) when free disk space on the data volume drops under ~1 GB, with a
   link to this card.
4. Let backups have their own "keep last N manual backups" setting next to the auto ones.

## 2026-10-21 (16:00): low disk space warning (macOS / Linux / Windows)

Category: **cross-platform + resource usage**. Today's other changes were WebUI forms
(budget suggestion) and storage settings, so this one is about the OS side: knowing when the
disk under the data folder is about to fill up, on all three platforms.

**Done**

- **`internal/diskspace`**: free/total for the volume holding a path. macOS/Linux use
  `statfs` (`Bavail`, so blocks reserved for root don't count as free). Windows uses
  `GetDiskFreeSpaceEx` ("free to caller", which respects quotas). A file path is measured
  through its folder, since Windows only accepts directories. Other platforms return
  `ErrUnsupported` and the check is skipped. Unicode/space paths are tested.
- **Watcher in agentd** (`internal/app/diskwatch.go`), every 15 min: it checks the data
  folder and, if the database lives elsewhere, that folder too, and uses the tighter one.
  The threshold is 5% of the volume, clamped to 1–5 GB (a 20 GB VPS warns at 1 GB, a
  256 GB Mac at 5 GB).
  - Crossing it sends one `disk_low` notification (bell, configured channels, desktop).
  - While still low, it sends at most one reminder a day.
  - It re-arms only after free space is back above threshold + 50%, so a disk hovering
    at the line stays quiet.
  - The last alert time is stored in settings, so a restart doesn't repeat the warning.
- **Tray**: "磁盘空间不足（剩 812 MB）" in the Problems section, and the icon turns red.
  It reads the cached measurement, so the 2-second tray poll never touches the disk.
- **Settings › Data › Storage**: the disk's free/total goes in the tooltip next to the
  total. A sand-coloured warning notice appears above the usage bar **only when low**, with
  the threshold rule in its ⓘ. In the bell, the `disk_low` item links straight to that card
  so cleaning up is one click away.
- zh-CN/en strings for the notification, tray, card and tooltip. The check-i18n
  notification-key list now includes `disk_low`.
- Tests: threshold clamping, warn once → throttle → daily reminder → hysteresis → re-arm,
  no repeat after a restart, the message params, the tray problem appearing and clearing,
  the storage view, and an unsupported platform (omitted, cache cleared). Also a smoke test
  on the real volume.

**Inspiration**

- Coolify `app/Jobs/ServerStorageCheckJob.php` + `app/Notifications/Server/HighDiskUsage.php`:
  a per-server usage threshold, a notification throttle
  (`server_disk_usage_notification_interval_hours`, default 24 h) and
  `RECOVERY_MARGIN = 5` points. The throttle is only released once usage has clearly
  recovered, "so usage that moves around the threshold does not send an alert on every
  change". tidebot borrows the same three ideas (threshold, daily throttle, recovery margin).
  It uses absolute free bytes rather than a percentage, because a laptop at 95% full can
  still have 25 GB left. No code copied.

**Learned**

- `statfs` `Bsize` is `int64` on Linux and `uint32` on macOS. Converting both to `uint64`
  keeps one Unix file for darwin/linux/BSD without separate per-OS files.
- `//go:build unix` (Go 1.19+) covers darwin/linux/BSDs in one tag. `!unix && !windows`
  keeps wasm/plan9 compiling.
- For the screenshot, the `storage.get` response was intercepted in Playwright to fake a
  nearly full disk. That's simpler than adding a test-only knob to the product.

**Ideas for later**

1. When the disk is low, run the retention cleanup once right away (with the normal policy)
   and include "freed X" in the notification.
2. Refuse to start new scheduled runs below a hard floor (e.g. 200 MB) and record them as
   skipped with a clear reason, so they don't fail half-way and corrupt artifacts.
3. A desktop-only "open data folder" button on the storage card (Finder/Explorer/xdg-open).
4. Show the biggest tasks by log size in the storage tooltip (from the 10:00 run's list).

## 2026-10-21: deferred ideas from the 10-20 UI round

All four "ideas for later" from the 10-20 round are done, plus a desktop download check.

**Done**

- **Budget suggestion.** The new-task form fills a *daily* budget with the "自动" tag. Basis,
  in order: similar past runs on that provider (P90 × 1.5), any runs on that provider
  (P75 × 1.5), or the catalog price of a typical run (×3, ×6 for heavy work like refactors).
  Then × runs per day from the schedule. Subscription/free providers get "no cap". The
  tooltip says which basis was used. Typing your own number stops the updates.
- **Button icon and text.** A zh+en keyword map picks the icon from the label, then from the
  target (日报/report → doc, 同步/sync → refresh, 部署/deploy → rocket, 邮件 → mail…). Picking a
  task or skill fills the label and the first sentence of its prompt/description. Each stays
  automatic until you touch it.
- **Plugin prefill** (`internal/prefill`, `POST /api/plugins/prefill`). Email: SMTP/IMAP
  from the address domain, then from MX for company domains (exmail, Feishu, Aliyun,
  M365, Google Workspace…). WeCom/DingTalk: paste a webhook URL or just the key/token; the
  type is detected and the token shown masked. RSS: a site URL is turned into its feed
  (`<link rel=alternate>`, then common paths). Web monitor: a content selector guess.
  Daily digest: timezone, a configured connector, site URLs → feeds. Fetches go through an
  SSRF guard: private/loopback/link-local refused unless you click "仍要检测", proxy-aware,
  redirects re-checked, 1 MB / 15 s caps.
- **Provider paste.** After saving a new provider the drawer offers "检测全部模型". This also
  fixed a crash: the drawer reopened through a stale closure and hit `preset.id` of null.
- Trigger forms remember the last numbers/switches/choices per trigger kind (never URLs,
  text or secrets). Inferred English names no longer end on "…into a".
- **Desktop downloads.** Wails v3 installs no download handler. Under Xvfb, WebKitGTK saved
  `<a download>` blobs silently into the download folder. WKWebView on macOS ignores them
  without a delegate (not verified here). Exports, run logs and recovery codes now go through
  the native Save dialog (`/api/desktop/save`, desktop only). Verified on Linux (WebKitGTK
  2.54, Xvfb): the dialog, the bytes (with BOM), cancel. The new task, button and plugin
  dialogs also worked in the webview.

**Inspiration**

- Thunderbird ISPDB (`thunderbird/autoconfig` `ispdb/qq.com.xml`, `163.com.xml`,
  `googlemail.com.xml`): the domain → host/port/socketType table and the MX fallback idea.
  Values re-checked against provider docs; no XML copied.
- Miniflux `internal/reader/subscription/finder.go`: `<link>` types
  (rss/atom/feed+json) first, then well-known paths (`atom.xml`, `rss.xml`, `feed.xml`…).
- n8n `packages/nodes-base/credentials/Imap.credentials.ts` / `Smtp.credentials.ts`: the
  host/port/secure/user field set the email form maps onto.

**Learned**

- The box resolves every host to 198.18.0.1 (fake-IP proxy), so the SSRF guard must not
  treat 198.18.0.0/15 as private. When going through a proxy, check the *target* host.
- Store budgets are daily, so a per-run estimate needs × runs/day from the cron.
- Under Xvfb the Wails window takes about 10 s to paint; clicks before that are lost.

**Ideas for later**

1. Remember the plugin trigger memory server-side, so it works across browsers and the app.
2. For company domains with no MX match, try Thunderbird's own autoconfig URL
   (`autoconfig.<domain>/mail/config-v1.1.xml`) through the same SSRF guard.
3. "Open folder" after a desktop save (reveal in Finder/Explorer/xdg-open).
4. Verify the macOS/Windows save paths on real machines (CI only builds them).

## 2026-10-22 (10:00): favicon badge for background and pinned tabs

**Done**

- **The tab icon now carries status**, like the title already did (`▶ 2 running`, `⚠`).
  A pinned tab hides the title, so the icon has to carry it on its own. Red count = unread
  failures (run failed / over budget; "9+" above nine). Amber dot = Claude Code or the
  provider needs a look. Green dot = runs going. No badge when all is quiet. "Mark all read"
  and "Reset UI" clear the count.
- Drawn on a 64px canvas from `favicon.svg` and written to both `<link rel=icon>` tags. The
  originals come back when the badge clears. Redraws are debounced 1 s and only happen when
  the badge actually changes.
- **Resource use:** the bell dot used to refresh only on navigation. It now refreshes once a
  minute while the page is visible. In a hidden tab the poll only runs while something was
  running last time we looked, so an idle background tab still makes zero requests. Status
  is fetched first, then notifications, so a run that just failed shows up in that same tick.
- Test: `TestFaviconBadge` (priority failed > alert > running, the "9+" cap, the poll guard).
  It runs `favBadge` under node when node is installed and falls back to static checks
  otherwise.

**Inspiration**

- Uptime Kuma `src/mixins/socket.js`: a `stats.down` watcher calls `favicon.badge(down)`
  through a 1 s debounce with `animation: "none"`. `src/pages/StatusPage.vue` does the same
  with the down-monitor count. We borrowed the count badge, the debounce and "no animation".
  We dropped the favico.js dependency (a plain canvas is enough) and added the running/alert
  states. No code copied.

**Learned**

- Draw from the SVG rather than the 32px PNG. Scaling the PNG up to 64px is visibly blurry
  on Retina tab strips.
- A same-origin SVG drawn into a canvas doesn't taint it, so `toDataURL` works in Chrome,
  Firefox and WebKit.

**Ideas for later**

1. In the desktop app, show the same count on the Dock/taskbar icon (Wails badge API on
   macOS/Windows) instead of the favicon.
2. A setting to turn the badge off, if someone finds the count noisy.
3. Push notification-center changes over the existing SSE connection instead of polling.

## 2026-10-22 (10:13): five extra polish items

**Done**

- **Open folder (desktop app, all three OSes).** The Storage card has a folder button that
  opens tidebot's data folder. After a desktop save, the toast has a "Show in folder"
  action that selects the file. macOS uses `open -R`, Windows `explorer /select,`, and Linux
  the FileManager1 D-Bus call with a fallback to `xdg-open` of the folder
  (`internal/osopen`). The browser never sends a path. `/api/desktop/open` only accepts
  `data` or a random id the save endpoint handed out (the last 20 are kept), and missing
  paths are refused. The button stays hidden in a plain browser. Tests: `TestCommands`,
  `TestOpen`, `TestDesktopOpen`.
- **Meta info moves into tooltips.** Task, skill and run IDs are now a small `ID` chip
  (hover shows the ID, click copies it) instead of a row of their own. The schedule row
  reads "Every day 9:00 · next tomorrow 9:00". The raw cron, the time zone and the next
  runs are in the info tooltip. The skills list shows the description again. Test:
  `TestIDChip` (escaping under node).
- **The log filter bar stays on one row at 1024px.** Copy, download and full screen moved
  into the log card header next to the live/finished state. Their tooltips open downward,
  so the top of the viewport doesn't clip them. Test: `TestLogToolsInHeader`.
- **Quick run remembers.** Up to four recent quick-run prompts appear as chips and filter as
  you type. Click one to fill the prompt. The last provider is preselected (only its name
  is stored, in `localStorage`). Ctrl/⌘+Enter runs, and the hint is in the Run button's
  tooltip. New `GET /api/runs/recent-prompts` uses `Store.RecentQuickPrompts`: distinct
  prompts of runs with no task, parameterized SQL. Tests: `TestRecentQuickPrompts`,
  `TestRecentPromptsAPI`, `TestQuickRunMemory`.
- **Fewer clicks on a run page.** The details card has "Rerun", which starts the task again
  (or the same prompt/provider for a quick run) and opens the new run. A quick run also
  has "Save as task", which opens New task with the prompt and provider filled in.
  Autofill then proposes the name, schedule and budget. Test: `TestRunDetailActions`.

**Inspiration**

- cc-switch `src-tauri/src/commands/config.rs`: `open_config_folder` (creates the folder,
  then opens it) and `reveal_app_log_file` (reveals the file, or the folder if it's gone).
  cherry-studio `src/main/services/file/internal/system/openGuard.ts`:
  `assertOpenableTarget`, which only opens paths that exist. We added the "ids, not paths"
  rule on top.
- Cronicle `htdocs/js/pages/Schedule.class.js` `summarize_event_timing`: a plain-language
  timing summary up front. Healthchecks `static/js/details.js` `.click-to-copy`: an ID you
  click to copy, with a "Click to copy" tooltip.
- opcode `src/components/SessionOutputViewer.tsx`: the output card header holds copy and
  fullscreen next to the title and status.
- Open WebUI `src/lib/components/chat/Suggestions.svelte` (suggested prompts filtered as you
  type) and `ModelSelector.svelte` (remembers the selected model). Also the
  `ctrlEnterToSend` option in `MessageInput.svelte`.
- n8n `packages/frontend/editor-ui/src/features/execution/executions/components/workflow/WorkflowExecutionsPreview.vue`:
  the execution preview header has a Retry dropdown and "Copy to editor". You act on a
  past run right where you're looking at it.

No code copied from any of them.

**Learned**

- A tooltip drawn with `::after` is clipped by `overflow: hidden` on its own element.
  Truncate long chip labels in JS, not with CSS ellipsis.
- Tooltips in a card header near the top of the viewport need to open downward.
- On Linux, `xdg-open` on a file opens the file. Selecting it needs the FileManager1 D-Bus
  call, and the folder is the honest fallback.
- Tests that match app.js text must normalise CRLF (Windows checkouts).

**Ideas for later**

1. "Open workspace folder" on the task page (desktop app), behind the same id-only rule.
2. Pin a recent quick-run prompt so it stays at the front.
3. "Rerun with changes": open the quick-run dialog prefilled instead of starting at once.
4. Verify the FileManager1 reveal on KDE/GNOME and the `explorer /select,` path on a real
   Windows machine (CI only runs the unit tests).

## 2026-10-22 (12:00): usage saved while a run is going

Category: **logic/correctness + resource usage**. The last rounds were UI (favicon badge,
tooltips, quick-run memory), so this one goes back to the core.

**Done**

- **A run's usage is saved every 5 s while it runs**, not only at the end. Before, a crash,
  force quit or power loss left the run at $0 / 0 tokens: the spend page under-counted and
  daily/task budgets let the next run through as if nothing had been spent. Now the runner
  writes the priced cost and tokens so far to the run row (`UpdateRunCost`) and the app
  upserts the `cost_ledger` row (`Options.OnUsage`), so budgets and the spend page see a long
  run's cost *before* it ends. A run closed by startup recovery keeps what it used.
- **Throttle with leading and trailing edge** (`internal/runner/usagesave.go`): the first
  priced request is saved at once, later ones at most once per `Runner.UsageSaveEvery`
  (default 5 s, < 0 = off), the last one of a burst when the interval ends, and nothing when
  the totals didn't change. Saves run on their own goroutine with a 2 s deadline, so a busy
  database never stalls reading Claude Code's output (the store has a single connection).
  `stop` waits for an in-flight save, so a mid-run write can never land after the final one.
- **The final ledger write no longer uses the caller's context.** On quit or user stop that
  context is already canceled, and the write silently failed. It now gets its own 3 s deadline.
- **Memory:** the runner kept every stream-json event (raw JSON, including large tool output)
  in `Result.Events` for the whole run, and nothing ever read it. A long run held megabytes
  per run until it finished. Events are now dropped after parsing.
- **Run detail of a live run** shows "已用花费 / 已用 Tokens" and refreshes those two cards and
  the cost breakdown every 5 s in place (no remount, no flicker; paused in a hidden tab, stops
  when the run ends). The tooltip explains the refresh and that spend counts even if tidebot
  quits. The interrupted-run message now says the usage up to then is kept. zh-CN + en.
- Mock Claude: `TIDEBOT_MOCK_STEP_USAGE=1` makes each demo step a priced request.
- Tests: `TestUsageSaverThrottle`, `TestUsageSaverStopWaitsForSave`, `TestUsageSaverNil`,
  `TestRunUsageSaveOff` (all platforms), `TestRunUsageSavedMidRun` and
  `TestLedgerUpdatedMidRun` (unix, mock script), `TestLiveRunUsage` (escaping under node).

**Inspiration**

- Roo Code `src/core/task/Task.ts`: `debouncedEmitTokenUsage` uses `debounce` with
  `leading: true, trailing: true, maxWait` (2 s), only emits when `hasTokenUsageChanged`
  against the last snapshot, and `emitFinalTokenUsageUpdate()` flushes before abort/finish.
  Its `abortStream` / `updateApiReqMsg` save the partial stream's tokens and cost with the
  cancel reason. We borrowed leading+trailing throttling, change detection and "final write
  wins", and applied it to the database rather than UI events. No code copied.

**Learned**

- A run's usage has two homes (run row for the UI, ledger for budgets); both need the mid-run
  save, or budgets and the spend page disagree after a crash.
- `context.WithoutCancel` (Go 1.21+) plus a short timeout is the right shape for "record this
  even though the run was canceled".
- The ledger row keeps the `created_at`/`day` of its first save, so a run crossing midnight now
  counts toward the day it started on (before: the day it ended).

**Ideas for later**

1. Enforce daily/task budgets *across* concurrent runs mid-run (the ledger is now live, so a
   run could stop once the day's total crosses the cap, not only its own per-run cap).
2. Push the live usage over the existing log SSE stream instead of polling the run every 5 s.
3. `Meter.Now()` re-prices every request on each event; keep running totals for very long runs.
4. Show live cost in the Home "running" row and the tray tooltip.

## 2026-10-22 (14:20): live pages only refetch when something changed

Category: **resource usage**. The last rounds were UI polish and run-usage correctness.

**Done**

- **New `GET /api/rev`** (session auth like the rest of `/api/`): returns
  `"<changes>.<minute>"`. `changes` is SQLite's `total_changes()` on the store's single
  connection, so it moves on every insert/update/delete anywhere in tidebot (runs, mid-run
  usage saves, tasks, settings, notifications) and costs no table scan. `minute` is the
  server's Unix minute, so time-based views (next 24 h, "today") still refresh once a minute
  with no writes.
- **Home** used to re-run `/api/overview` + `/api/dashboard` (schedule preview, heartbeats,
  two cost summaries, ~9 KB JSON) every 5 s while idle and **every second** while a run was
  going, as long as the window was visible. The desktop window often sits open all day. Now
  the elapsed counters still tick locally every second, but the page only asks `/api/rev`
  (23 B, ~0.5 ms) and refetches when the token moved. Change checks run every 2 s while
  something runs, 5 s while you're using the page, and 15 s after 2 minutes without input
  (coming back to the tab counts as input). The **runs list** live poll (2 s while a run is
  queued/running) goes through the same gate. A failed reload is retried on the next check.
- **Session writes:** every authed request (polls included) rewrote `sessions.last_seen_at`,
  which meant a WAL commit and fsync every few seconds just for having the page open. It is
  now written at most once a minute per session (`auth.SeenWriteEvery`). Nothing reads it at
  finer precision. This also keeps `/api/rev` stable while you only read.
- Measured on the demo data (`scripts/demo-webui.sh`), headless Chrome at 1024×655: 31 s on
  an idle home page made 6 `/api/rev` calls and 1 data refresh (the first one). Before it was
  12 heavy calls plus 12 session writes. A button run still shows in "running" within ~0.8 s
  and clears as soon as it ends.
- Also: `gofmt` on `internal/claudebin/resolve.go` (it had drifted).
- Tests: `TestRevAPI` (reads leave the token alone, a write moves it, POST 405, anonymous
  401), `TestRevGate` (node: unchanged token doesn't reload, failed reload retried, minute
  turnover, cadence 2/5/15 s; tolerates CRLF), `TestSessionSeenThrottled`.

**Inspiration**

- healthchecks `hc/front/views.py` `status_single`: the details page polls with `?u=<last
  updated>` and the server only renders and sends the event log when that value changed.
  `static/js/adaptive-setinterval.js`: polls every 3 s for a "quota" of 20 runs after a mouse
  move or the tab becoming visible, otherwise once a minute. We borrowed "cheap version
  check, heavy payload only on change" and "poll slower when nobody is looking", and used
  SQLite's own change counter as the version. No code copied.

**Learned**

- With `SetMaxOpenConns(1)` and no connection lifetime, `total_changes()` is a free,
  process-wide "something was written" counter. It only resets if the connection is
  reopened, and the minute part makes a reset harmless.
- Look for writes on the read path before using a write counter as a version. The session
  touch on every request would have made the token move on every poll.

**Ideas for later**

1. Gate the run-detail live stats (5 s) and the 60 s notification-center poll the same way.
2. Return `rev` in a response header of the heavy endpoints, so the first check after a page
   load can skip the redundant refresh.
3. Long-poll `/api/rev?after=` (wake on the app's event bus), once the per-origin connection
   limit with several open tabs and the run-log SSE has been checked.

## 2026-10-22 (16:00): edit & rerun a quick run

Category: **UX / interaction**. The last rounds were the favicon badge, polish, mid-run usage
saves and change-gated polling, so this one is a user-facing flow.

**Done**

- **Edit & rerun.** A quick (ad-hoc) run's details card has a pencil button next to "重跑"
  (tooltip says what it does, plus the key). It opens the quick-run dialog titled "改后重跑"
  with the run's prompt and provider already filled in, cursor at the end. Run it and the
  edited prompt becomes a new quick run; the original run stays as it was (the hint says so).
  Before, changing one word meant opening quick run and retyping or hunting for the chip.
- **"还原"** shows at the right end of the prompt label only once the prompt or provider
  differs from the original run, and puts both back. CRLF vs LF and trailing whitespace don't
  count as a change (pasting on Windows adds `\r\n`).
- The prompt box grows with its content up to 40% of the window, then scrolls, so a long
  prompt is readable at 1024×655 without dragging the corner. The dialog footer stays visible.
  This applies to the normal quick-run dialog too.
- **Keys:** on a run page `r` reruns and `e` opens edit & rerun (same letters as run/edit on
  a task page). A disabled button (live run) is never clicked by the shortcut. The shortcut
  help line and the button tooltips mention it. zh-CN + en.
- Task runs don't get the pencil: their stored prompt is the composed spec and they run in
  the task workspace with skills, so an ad-hoc copy would quietly behave differently. Editing
  the task is the honest path there.
- Verified in headless Chrome at 1024×655 on the demo data: prefill, provider preselected,
  "还原" hidden → shown → restored, Ctrl+Enter starts a new run with the edited prompt and
  opens it, the original run's prompt is unchanged, no pencil on task runs.
- Test: `TestEditAndRerun` (wiring, the `r`/`e` keys, and `qrEdited` under node: CRLF and
  trailing spaces aren't changes, prompt/provider changes are, leading spaces are).

**Inspiration**

- Open WebUI `src/lib/components/chat/Messages/UserMessage.svelte`: `editMessageHandler`
  copies the sent message into an edit box, autosizes the textarea to `scrollHeight` and
  focuses it; Cmd/Ctrl+Enter confirms, Escape cancels, and the edit is sent as a new branch
  while the old message stays. We borrowed "prefill from what was sent, send as new, keep
  the original" and the autosize. No code copied.

**Learned**

- `:has()` would have been the shortest CSS for the label row, but older WebKitGTK builds on
  Linux desktops don't all support it; a plain class works everywhere.
- Tooltips on controls at the right edge of a dialog have to anchor right, or they get cut off
  by the dialog's own scroll container.

**Ideas for later**

1. Edit & rerun for task runs as a one-off: run the edited prompt in the task workspace with
   the same skills, without creating a task version (needs a backend "override prompt" path).
2. Show a small diff (old → new prompt) in the new run's details when it came from
   edit & rerun, with a link back to the original run.
3. Return the new run id from `/api/runs/quick` and `/rerun` so the UI opens that exact run
   instead of "newest run" after 500 ms.
4. Refresh `run-live.png` in the README at Friday's release (the rerun/save-as-task buttons
   from earlier rounds aren't in it yet).

## 2026-10-22 (18:00): start requests return the new run's id

Category: **logic / correctness (backend)**. The last rounds were all run-page UI, so this
one fixes what sits under them.

**Done**

- **The UI opens the run it started.** Quick run, rerun (run page) and edit & rerun used to
  wait 500 ms and then open "the newest run". With a scheduled run, a webhook or a second tab
  starting at the same moment, that opened somebody else's run; on a slow disk the new row
  wasn't there yet and it opened the previous one. Now `/api/runs/quick`,
  `/api/runs/<id>/rerun`, `/api/tasks/<id>/run` and `/api/buttons/<id>/run` answer with
  `run_id` once the run's row exists, and the UI goes to `#/runs/<run_id>` directly.
- **Start failures are no longer silent.** The start hooks returned before the run had even
  passed its budget check, so "budget blocked", a guard refusal or a broken task spec got a
  cheerful "started" toast and then nothing. The server now waits (up to 3 s) for the run
  row: if the run fails before creating one, that error goes back to the request and shows
  as an error toast.
- **Queued runs are honest.** A run waiting behind the concurrency limit has no row yet; after
  3 s the request answers without an id, the toast says "已排队，有空闲名额时开始运行" and the
  runs list opens. The run keeps going in the background either way.
- The fixed 600–800 ms "refresh a bit later" timers after Run now / rerun on the tasks and
  runs lists and after a home button are gone: the answer comes after the row exists, so
  refreshing right away already shows it.
- `launch()` in `internal/app/app.go` is the one place for this (task runs, quick runs, skill
  button runs); the run's final error is still logged as before. `RunButton` (tray menu)
  keeps its signature. Nothing OS-specific: run ids are plain strings, no paths involved.
- Tests: `TestLaunch` (id on start, early error returned, fast failure still returns the id,
  queued → no id, every failure logged), `TestStartReturnsRunID` (task and quick run ids match
  the stored rows, unix mock claude), `TestStartAnswersWithRunID` (API answers incl. queued and
  budget-blocked) and `TestStartOpensExactRun` (no `api("/api/runs?limit=1")` guess left,
  zh-CN/en key present).

**Inspiration**

- n8n `packages/cli/src/workflow-runner.ts` `WorkflowRunner.run()`: it registers the
  execution (`activeExecutions.add`) and returns the `executionId` straight away, before the
  workflow finishes; a failure before execution start is thrown to the caller
  (`PreExecuteBlockedError`). `packages/frontend/editor-ui/src/app/composables/useRunWorkflow.ts`
  then uses `runWorkflowApiResponse.executionId` to attach to exactly that execution, and its
  stop handler waits (`until(...activeExecutionId)`) when the id isn't known yet. We borrowed
  "answer with the id as soon as the record exists, surface pre-start failures, accept that
  the id can be late". No code copied.

**Learned**

- `runner.Options.OnStart` already fired right after the row insert (it was added for the AI
  plugin builder); reusing it meant no change in the runner at all.
- When a run is created and fails within the wait, both the id and the error arrive. The id
  must win: the run page shows the failure with its log, while an error toast would hide it.

**Ideas for later**

1. Show the queue position in the "queued" toast (and on the runs list) using the runner
   semaphore's waiters.
2. Return 409/402-style codes for budget blocks so the UI can offer "open budget settings"
   in the error toast instead of plain text.
3. Let the tray menu's preset buttons open the new run's page in the desktop window.

## 2026-10-22 (20:30): download a skill as .zip

Category: **missing feature (Skills page)**. The last rounds were all about runs, so this one
is on another page.

**Done**

- **Skills can go back out.** Import took .zip/.skill/.tar.gz/folders, but there was no way
  to get a skill out of tidebot again: to move it to another computer, share it or keep a copy
  you had to dig through the blob store. Now there's a download icon on each row of the skills
  list (current version), a "下载 .zip" button in the skill's header, and a download icon on
  every version in the version tree. Tooltip: "下载 v3（.zip），可在其他电脑直接导入".
- `GET /api/skills/<id>/export[?v=<version>]` builds `<name>-v<n>.zip` with the files under
  one top folder, so Import takes it back as is (tested as a round trip: same name, same file
  count, offered as a new version of the existing skill). Versions of other skills and bogus
  ids get 400, unknown skills 404, signed out 401, POST 405.
- **Same on every OS.** Bytes are stored as imported, no line-ending conversion (a SKILL.md
  written on Windows comes back with its CRLF). Entry names are forward-slash, sorted, with the
  version's creation time, so the same version always gives the same bytes. The folder/file
  name keeps letters and digits of any script and turns everything else (`/\:*?"<>|`, spaces,
  dots) into `-`; Windows device names (`CON`, `COM1`…) get a `-skill` suffix.
- Non-ASCII names: the header sends an ASCII `filename=` plus UTF-8 `filename*=`, and the
  page's `downloadFile` now prefers `filename*` (CSV export unchanged). In the desktop app the
  zip goes through the native Save dialog like the other exports.
- Small one on the way: the skill page showed its raw ID as a mono line under the name; it's
  now the same `ID` chip with a tooltip as on tasks, and the description shows there instead.
- Verified in headless Chrome at 1024×655 (zh-CN, demo data): the list icon downloads
  `changelog-writer-v2.zip`, a version-tree icon downloads `pdf-tools-v1.zip`, tooltips stay
  inside the window.
- Tests: `TestSkillExport` (zip content incl. CRLF, deterministic bytes, Content-Disposition,
  re-import round trip, error codes), `TestExportSlug`, `TestSkillExportUI` (buttons wired;
  `dispName` under node: `filename*` wins, broken escape falls back; tolerates CRLF).

**Inspiration**

- Open WebUI `src/lib/components/workspace/Tools.svelte`: every tool has an "Export" item
  (`exportHandler` saves `tool-<id>-export-<time>.json`), and the page menu has "Export JSON"
  next to "Import JSON" for all tools; the exported file is exactly what Import reads. We
  borrowed "per-item export next to import, in the import format" and made it per version.
  No code copied.

**Learned**

- tidebot's skill name rule (letters, digits, spaces, `. _ -`) already rules out most
  Windows-hostile characters, but not device names or trailing dots; the slug has to handle
  those itself.
- `version_files.mode` is always 420 (0644), so the zip can't carry exec bits; a script that
  needs `+x` loses it in both directions. Worth fixing in the store, not in the export.

**Ideas for later**

1. "Export all skills" as one zip (one folder per skill), next to Import on the skills page.
2. Keep exec bits in `version_files.mode` on import (tar/zip modes) and write them back.
3. Download a task as a bundle (spec + pinned skill versions) to move a whole task.
4. Show the files of a version (`/api/skills/<id>/files`) in a small tree before downloading.

## 2026-10-22 (22:20): static files cached by content hash and sent gzipped

Category: **resource usage / performance (server + browser)**. The last rounds were run and
skill features, so this one is underneath every page.

**Done**

- **Opening the WebUI again no longer downloads everything again.** The embedded files went
  through `http.FileServer` on an `embed.FS`, which has no modification times: no
  `Last-Modified`, no `ETag`, no `Cache-Control`. Browsers couldn't cache or revalidate, so
  every open/reload fetched app.js (378 KB), styles.css (122 KB) and the i18n JSON (68 KB)
  again, uncompressed.
- Now `internal/webui/assets.go` reads the embedded files once, keeps a gzip copy of the text
  ones (js/css/json/svg/html; PNG goes as is) and a strong ETag from the content hash. A build
  version (hash over all files) is put into `index.html` as `?v=<build>` on every `/static/`
  URL; requests with the current `?v=` get `max-age=31536000, immutable`, anything else
  `no-cache` + ETag, so it's a 304. `index.html` itself stays `no-store`, so a new build is
  picked up on the next open, never a stale mix.
- app.js reads `?v=` from its own `<script src>` and adds it to the i18n fetches and the
  favicon-badge image, so those are cached the same way.
- Numbers (demo server, Chrome): first open 378 → 101 KB (app.js), 122 → 23 KB (css),
  68 → 24 KB (zh-CN.json), about 570 → 150 KB in total; opening again in a new tab or a later
  navigation: 0 bytes of static, checked with a counting proxy in front of agentd (only the
  first load reached the server).
- **Same on every OS.** Content types come from a fixed table instead of
  `mime.TypeByExtension`, which reads the Windows registry and can say `text/plain` for `.js`
  there. The desktop window's in-process handler drops `Accept-Encoding`: the webview scheme
  handlers (WKURLSchemeHandler, WebView2, WebKitGTK) don't all decode `Content-Encoding`, and
  there's no network to save, so all three get identity bytes. The loopback bridge and server
  mode are real HTTP and get gzip.
- `HEAD` works, other methods get 405, unknown files and directories 404; `X-Content-Type-
  Options: nosniff` as before. If building the asset table ever failed, it falls back to the
  old file server.
- Tests: `TestAssetsVersionedIndex` (every `/static/` URL in index.html versioned, nothing
  else changed), `TestBuildAssetsVersionFollowsContent` (CRLF vs LF → different build),
  `TestStaticCachingAndGzip` (gzip round trip equals the file, `gzip;q=0` → identity, 304 for
  either ETag variant / weak / list / `*`, immutable only for the current `?v=`, PNG not
  compressed, HEAD/405/404), `TestDesktopStaticIdentity`, `TestAppJSUsesAssetVersion`.

**Inspiration**

- Uptime Kuma `server/server.js`: the built `dist/` is served with `expressStaticGzip("dist",
  { enableBrotli: true })`, and `vite.config.mjs` pre-compresses `js|mjs|json|css|html|svg`
  with gzip and brotli at build time (`vite-plugin-compression`), Vite giving the files
  hashed names. We borrowed "compress the static text once up front, not per request, and
  give the URLs a content version so they can be cached for good", doing it at first request
  from the embedded bytes since we have no frontend build step. No code copied.

**Learned**

- In Chrome over CDP (`Network.enable`), same-tab navigations re-fetched the static files
  even though they were cacheable; without CDP they came from the cache. Measure caching with a
  proxy, not with DevTools attached.
- A `?v=` on index.html's URLs is enough; app.js doesn't need to know any hash at build time,
  it can read its own script URL.

**Ideas for later**

1. Brotli as well (smaller than gzip for app.js), once a pure-Go encoder is worth the
   dependency.
2. Gzip larger JSON API answers (runs list, spend export) when the client accepts it.
3. Split app.js per page (lazy-load the plugin builder and spend charts) to cut the first
   parse time on slow machines.

## 2026-10-23 (00:20): dialogs ask before dropping unsaved edits

Category: **UX / logic correctness (every dialog)**. The last rounds were performance and
run/skill features; this one protects what the user typed.

**Done**

- **A stray Esc or click no longer throws away a long prompt.** Every dialog (new/edit task,
  quick run, provider, button, trigger, plugin settings…) closed on Esc, on a click outside,
  on × / Cancel, and when the browser went Back (the router clears `#modal-root`), with no
  question asked. Now, if the user changed something, the footer turns in place into a warm
  strip "放弃未保存的修改？ [继续编辑] [放弃]" (focus on "继续编辑", a short nudge, none under
  reduced motion). Esc again or "继续编辑" goes back to the field the user was in; "放弃"
  closes. Untouched dialogs close at once as before.
- **What counts as an edit.** A field is tracked only after a trusted `input`/`change` from the
  user, and compared with what it held when the user first touched the dialog (pointer, key or
  focus). So async prefills and our own auto-fill (task name from the prompt, provider from the
  Base URL) never trip it, and typing then deleting makes the dialog clean again. CRLF vs LF is
  not a change. Search boxes and `[data-noguard]` (the "type the name to delete" box) are
  ignored. The `close()` handed to a dialog's code (used after a successful save) never asks.
- **Back / forward:** with edits open, the hash is put back (`replaceState`, no extra history
  entry) and the strip shows; "放弃" then continues to where the user was going.
- **Tab close / reload** in a browser (server mode) gets the browser's own "leave site?"
  prompt via `beforeunload`. Not in the desktop window: WKWebView (macOS) never shows that
  prompt while WebView2 (Windows) does, so it is skipped there to behave the same on all
  three; the desktop window's close goes through the native quit path anyway.
- Fits 1024×655: the strip takes the sticky footer's place, so it is always visible
  (checked in headless Chrome, zh-CN, demo data: quick run and the long new-task form).
- Tests: `TestModalDiscardGuard` (wiring for Esc/backdrop/×/Back/beforeunload, i18n keys in
  both languages; under node: prefill and auto-fill not dirty, CRLF-only not dirty, typed text
  dirty, undone edit clean, search / data-noguard ignored, checkbox and late-added fields
  tracked; tolerates CRLF checkouts).

**Inspiration**

- n8n `packages/frontend/editor-ui/src/app/components/Modal.vue`: `closeDialog()` awaits an
  optional `beforeClose()` and only closes unless it returns exactly `false`; Esc and the
  header × go through the same path. `features/credentials/components/CredentialEdit/
  CredentialEdit.vue` sets `hasUnsavedChanges` only from user data changes, clears it after
  save, and its `beforeClose()` asks "close without saving?" with a "keep editing" choice. We
  borrowed "one guarded close path for every non-save close, dirty = real user edits" and put
  it into our single `modal()` helper so all dialogs get it at once. No code copied.

**Learned**

- Safari/WKWebView doesn't focus checkboxes or buttons on click, so "baseline on focus" alone
  would miss them; taking the baseline on pointerdown/keydown/focusin covers all three engines.
- Only one dialog lives in `#modal-root`; dialogs that open another dialog (e.g. a picker)
  replace the first one, so those flows still drop the outer form. Worth a stacked modal later.

**Ideas for later**

1. Keep a draft of the new-task / quick-run prompt in `sessionStorage` and offer "restore
   draft" when the dialog is opened again after discarding or a crash.
2. Stacked dialogs (picker on top of a form) so a nested choice never replaces the form.
3. Apply the same guard to inline page editors (settings fields, task prompt editing in place).

README screenshots are unaffected (the strip only appears after an attempted close).

## 2026-10-23 (02:20): live log pushed on write instead of polled

Category: **resource usage / CPU (core + browser)**. The last rounds were UX (dialog guard),
static caching and run/skill features; this one is the core's work while a log is open.

**Done**

- **The live log no longer wakes the core twice a second.** While a run detail page was open,
  `/api/runs/<id>/events` reopened the log file *and* asked the database for the run status
  every 500 ms, even when the run printed nothing for minutes (thinking, waiting on a tool).
  The store has a single connection, so those status reads queued with the scheduler and the
  usage saver. New output also showed up 0–500 ms late (≈ 360 ms on average in a test).
- Now the runner rings a per-run "bell" after each write to the log (`runner/logbell.go`,
  `Runner.LogWriter` / `LogWait`), and the SSE handler sleeps on it. Output reaches the page
  in ≈ 17 ms (same test). A burst is read at most every 100 ms and flushed once per batch
  instead of once per line. A 2 s fallback tick still checks the status (a run that ends
  without its final line), the idle cut-off and output written by another process.
- Idle stream, per minute: before 120 file opens + 120 status queries; now 30 `stat`s +
  30 status queries and no opens (the file is only opened when `stat` says it grew, as
  Cronicle does). Nothing changes for runs nobody watches: the bell is one map lookup per
  write and keeps no state without a watcher.
- No leaks: a stream that ends, or a page that is closed mid-run, drops its bell (refcounted;
  checked with `LogWatchers()`); the run's last write wakes anyone left.
- Same on every OS: no file watcher (fsnotify/inotify/FSEvents/ReadDirectoryChangesW behave
  differently and Windows holds the file), only an in-process channel; the reader still
  opens the file briefly per batch so Windows can delete old logs. A trailing `\r` is
  trimmed, so `[[end]]\r\n` ends the stream too.
- Tests: `TestLogBell` (wake, per-run isolation, idempotent done, refcount, release),
  `TestLiveLogPushedOnWrite` (lines arrive with a 1 h fallback, partial line waits for its
  newline, CRLF end marker, no bell left), `TestLiveLogDisconnectReleases`,
  `TestLiveLogFallbackPoll` (no LogWait: file growth and status change still picked up).

**Inspiration**

- Cronicle `lib/job.js` `watchJobLog()`: keeps the log descriptor and on each tick
  `fs.fstat`s it, reads only `if (stats.size > log_pos)`, holds back a partial last line and
  emits all new lines in one `socket.emit('log_data', lines)`. We borrowed "size check before
  read" and "one send per batch".
- Uptime Kuma `server/model/monitor.js`: each heartbeat is pushed to the browser right where
  it is produced (`io.to(this.user_id).emit("heartbeat", …)`), with no reader polling. We
  borrowed "the producer wakes the reader", in-process with a channel. No code copied.

**Learned**

- Go's `os.Open` on Windows doesn't share delete access, so holding a log open for the
  whole stream (Cronicle keeps its fd) would block cleanup of that file; reopen per batch.
- The single-connection SQLite store makes any per-viewer timer a scheduler cost; worth
  auditing the other live polls (home, runs list) for the same pattern.

**Ideas for later**

1. Push run status changes the same way (one SSE "events" stream for home/runs instead of
   the 2–15 s list polls).
2. Ring the bell for plugin/AI-builder logs (`plugin_ai.go` reads the run log too).
3. Expose `LogWatchers()` on `/metrics` (open live views).

## 2026-10-23 (04:30): stop a run, and queued runs you can see

Category: **feature + logic correctness (runner, WebUI, agentctl)**. The last rounds were
resource usage (live log push), UX (dialog guard) and performance; this one closes a gap in
what the user can control.

**Done**

- **Runs can be stopped.** There was no way to stop a run from the WebUI (or agentctl):
  `Runner.Cancel` existed but nothing called it. Now a running or queued run has a Stop
  button on its page (next to the live state, so it's above the fold at 1024×655) and a
  stop icon in its row on the runs list (shown on hover, like rerun). Running → a short
  confirm ("Claude Code is ended right away; tokens used so far still count"), then killed
  through the existing process-group / job-object path. Queued → taken out of the line at
  once, no question (nothing to lose). `POST /api/runs/<id>/stop` (session + CSRF; 202 with
  `was`, 409 once finished, 404 unknown) and `agentctl runs stop --id <run>`.
- **A user stop is quiet.** It has its own cancel cause (`runner.ErrStoppedByUser`, stored
  as `stopped: by user`, shown as "已手动停止。"/"Stopped by you."): no "run failed" notice,
  no retry, no circuit-breaker strike, no skill-outcome record — same treatment as a quit.
- **Queued runs are real rows now.** Before, a run waiting for a free slot had no row until
  it started: invisible on the runs list and home, not stoppable, and not counted by
  `HasActiveRun`, so a frequent task with overlap "skip" could pile up several waiting runs
  while the slots were busy. The row (status `queued`) is now written before waiting; the
  start answer carries its id (and `queue_pos`), so "Run now" opens the queued run directly.
- **Place in line.** The concurrency limit is a small FIFO (`runner/queue.go`) instead of a
  buffered channel, so it knows who waits and in which order: pill "排队中 · 第 2 位" /
  "Queued · #2" (tooltip: starts on its own, timeout counts from the start), the start toast
  says "已排队（第 2 位）", the run page shows "等待中…" and redraws once when the run gets
  its slot. The log gets a first line `queued: waiting for a free slot (N ahead)`.
- **Timeout starts with the run**, not with the wait (it did before too; kept and tested).
  A queued run stopped by the user, the quit, or its caller ends `canceled` with no start
  time, no duration ("未开始") and no cost, and its log ends with `[[end]]`.
- Small: the "running" filter on the runs list includes queued runs; runs created in the
  same second sort by id (ms-ordered), so queued runs list in their real order.
- Same on every OS: no new OS calls; the stop reuses the existing kill path (process group on
  macOS/Linux, job object on Windows). The slot queue tests are pure Go and run on Windows CI.
- Tests: `TestSlotsFIFOAndLeave`, `TestSlotsGrantedWhileLeaving` (slot handed over while the
  waiter gives up is passed on, 200 rounds), `TestQueuedRunVisibleStoppableAndTimedFromStart`,
  updated `TestDrainRefusesNewAndQueuedRuns` (queued row closed by the quit) and
  `TestUserCancelIsNotQuit`; `TestUserStopQueuedAndRunning` (app: queue pos, stop both, no
  failed event, no retry with RetryMax 3, no breaker count); `TestStopRunAndQueuePos`
  (API codes, CSRF, filter, start answer), `TestStopRunUI` (wiring + i18n keys).

**Inspiration**

- n8n `packages/cli/src/executions/execution.service.ts` `stopInRegularMode()`: if the
  execution is still in the concurrency queue (`concurrencyControl.has(id)`) it is removed
  from the queue and closed with `stopBeforeRun()`, otherwise the active execution is
  cancelled with a `ManualExecutionCancelledError`; the final write is guarded by the
  expected status. `packages/cli/src/concurrency/concurrency-queue.ts`: the queue is an
  ordered array of `{ executionId, resolve }`, with `remove(id)` and `has(id)`, and the
  execution row exists before it is throttled. We borrowed "persist first, then wait in a
  named FIFO; stop = leave the line or cancel, with a distinct manual-cancel cause". No code
  copied.

**Learned**

- A buffered channel as a semaphore is FIFO in practice but can't say who is waiting or let
  one leave by id; a 60-line mutex + slice queue does both and is easy to test without
  processes.
- The scheduler's overlap check reads the database, so anything that waits must have a row,
  or the policy is silently weaker than it looks.

**Ideas for later**

1. Re-check budgets when a queued run gets its slot (today they're checked when it is
   queued; a long queue could pass the daily cap).
2. "Stop all" / "clear queue" on the runs page header when several are queued.
3. Stop from the home "running now" list and the tray menu (needs a small confirm there).
4. Let the user move a queued run to the front.

README screenshots: the runs list looks the same unless runs are queued; the run page of a
live run now has a Stop button in the log header (the README shows a finished run).

## 2026-10-23 (06:20): queued runs are checked again when they get their slot

Category: **logic correctness (budget, scheduler, runner)**. The last rounds were a feature
(stop / queue), resource usage (live log push) and UX (dialog guard); this one closes a gap
the queue opened, listed as idea 1 of the 04:30 round.

**Done**

- **Budgets are re-checked at the slot, not only at the door.** The daily caps (global,
  bucket, task) and the provider quota were checked once, when a run was asked for. A run
  that then waited in line kept that answer: three queued runs could each start after the
  runs ahead of them had used up the day's budget, and each one's per-run cap was "what was
  left when I queued", so together they could spend several times what was left.
- Now a run that had to wait gets a second check right before Claude Code starts
  (`runner.Options.BeforeStart`, called only if the run waited, so a run that got a slot at
  once costs nothing extra). The check is the same code as the first one, moved into
  `App.admitRun` (caps, quota, breach log, notice, pause per the budget's action). If it says
  no, the run ends as **skipped** — never started, no start time, no cost — and the slot goes
  straight to the next in line. If it says yes, the run starts with the fresh per-run cap
  (cost control and `--max-budget-usd`), so a smaller remainder is respected.
- **A scheduled run of a task paused while it waited is skipped too** (`skipped: task paused`).
  Runs started by hand (Run now, buttons, quick runs) still go, as before on paused tasks.
  This skip is quiet: no retry, no circuit-breaker strike, no notice.
- A budget skip sends one budget notice (the breach), not an extra "run failed" one, and it
  isn't retried (budget errors never are). Skill canary metrics ignore skipped runs.
- WebUI: the reason is shown in the viewer's language ("未启动：排队期间预算或额度已用完。
  全局：已达每日 token 上限（61572 / 1000）……"), reusing the spend page's `be.*` texts via a
  small `budgetWhy()`; and the status pill of a skipped or stopped-before-start run carries
  the reason as its tooltip, on the run page and in the runs list, so it's readable without
  scrolling at 1024×655 (the details block is below the log).
- Same on every OS: no new OS calls; pure Go hook + strings. Runner test runs on unix (mock
  is a shell script, like the other queue tests); the slot logic itself is already covered on
  Windows by the pure-Go queue tests.
- Tests: `TestBeforeStartRecheckOnSlot` (no check without a wait; "no" → skipped row, log
  `[[end]]`, slot passed on; "yes" can tighten options — a shorter timeout takes effect),
  `TestQueuedRunSkippedWhenBudgetRanOut` (cron + quick run skipped after spend landed, task
  paused per `pause_notify`, 2 budget notices, no `run_failed`, no retry),
  `TestQueuedCronRunSkippedWhenTaskPaused` (cron skipped, breaker 0, manual run on the same
  paused task still starts), `TestSkippedRunUI` (wiring + i18n keys).

**Inspiration**

- n8n `packages/cli/src/active-executions.ts` `add()`: after
  `capacityReservation.reserve()` (the concurrency wait) it claims the execution only
  `{ requireStatus: existingExecution.expectedStatus }` — i.e. it re-validates what may have
  changed during the wait — and on any throw releases the reserved capacity
  (`capacityReservation.release()`), see also `concurrency/concurrency-capacity-reservation.ts`.
  We borrowed "re-check after the wait, and hand the slot back if the re-check fails".
  No code copied.

**Learned**

- Checking a limit before a wait and acting after it is a classic TOCTOU; the queue made the
  gap minutes long. Anything else decided at queue time (provider choice, skill version,
  amendments marked "next run") is worth a look with the same eye.
- Two runs that start together can still both get "what's left" (spend lands only as they
  go, every 5 s). Exact enforcement would need a reservation (hold the per-run cap against
  the day's remainder while a run is live).

**Ideas for later**

1. Budget reservations: subtract live runs' caps from the remainder at check time, so two
   concurrent runs can't each be allowed the whole remainder.
2. Re-resolve the task's provider / prompt version at the slot (a task edited while queued
   still runs the version compiled at queue time).
3. Runs list filter chip for "skipped", and a home-page line "N runs skipped by budget today".

README screenshots are unaffected (runs list and run page look the same unless a run was
skipped). Screenshots of the new state: `/workspace/shots/run-skipped-budget-1024x655.png`,
`runs-list-skipped-tip-1024x655.png` (+ `-en`).

## 2026-10-23 (08:20): prompt drafts survive a closed dialog or a reload

Category: **UX / frontend interaction (quick run, new task)**. The last rounds were runner and
backend work (queue budget re-check, stop/queue, live log push); this one is in the dialogs,
idea 1 of the 00:20 round.

**Done**

- **A half-written prompt is no longer lost.** In a fresh quick run or new task, the prompt is
  kept in `sessionStorage` (`tb_draft_qr`, `tb_draft_task`) 400 ms after you stop typing, and
  right away when the dialog closes (any way: Discard, Back, route change) or the page hides.
  Opening the dialog again — or after a reload, a crash of the tab, or an expired session and
  a new sign-in — puts it back, with a small pill "已恢复草稿 / Draft restored" and a "清空 /
  Clear" link at the right end of the prompt label row. When and where it was saved is in the
  pill's tooltip (secondary meta info stays out of the layout). The row has a fixed 24 px
  height, so the pill appearing or going doesn't move anything.
- New task: the restored prompt goes through the usual auto-fill (name, schedule, budget are
  inferred again), so nothing else has to be kept.
- A successful run / create removes the draft; emptying the field removes it; "Clear" empties
  the field, drops the draft and puts the cursor back. A restored draft doesn't count as an
  edit for the discard guard (closing without touching it closes at once — the draft stays).
- Not used where it would get in the way: edit & rerun, edit task and "save as task" (they
  start from a given prompt) neither restore nor save drafts.
- Privacy: `sessionStorage` only — the draft lives in this window and is gone when it closes;
  sign-out and Settings → "reset UI preferences" remove all `tb_draft_*` keys. Drafts older than
  7 days, blank, over 32 000 chars or malformed are ignored. Nothing goes to the server.
- Same on every OS: `sessionStorage`, `pagehide` and `visibilitychange` behave the same in
  WKWebView (macOS), WebView2 (Windows), WebKitGTK (Linux) and browsers; text is restored
  byte for byte (CRLF from a Windows paste included).
- Verified in headless Chrome at 1024×655 on the demo data (zh-CN and en): type → Esc →
  Discard → reopen restores; reload restores; Esc right after typing still saves (flush on
  close); Ctrl+Enter run clears; new task restores and re-infers the name; footer stays
  visible. Shots: `/workspace/shots/prompt-draft-restored-1024x655.png`,
  `prompt-draft-task-1024x655.png` (+ `-en-` versions).
- Tests: `TestPromptDrafts` (wiring: quick run / new task only, cleared on submit, sign-out,
  flush on close and route change, sessionStorage not localStorage, i18n keys in both
  languages, CSS; under node: CRLF round trip, TTL, blank / over-long / corrupt drafts
  ignored, flush runs once, clear cancels a pending save, clear-all keeps other keys).

**Inspiration**

- Open WebUI `src/lib/components/chat/Chat.svelte`: `saveDraft()` writes the input to
  `sessionStorage` under `chat-input[-<chatId>]` with a 500 ms debounce (or at once before an
  OAuth redirect), skips it above `MAX_DRAFT_LENGTH`, removes it when the text is empty;
  `restoreChatInput()` parses it back when the chat opens and falls back to defaults on a parse
  error; `clearDraft()` runs after sending. `MessageInput.svelte` feeds every change through
  `onChange(chatInputDraft)`. We borrowed "debounced per-window draft, restored on open,
  cleared on send", and added a visible "restored · clear" pill and a flush on close.
  No code copied.

**Learned**

- Chrome doesn't fire `blur` when a focused textarea is removed with its dialog, so a debounce
  alone loses the last 400 ms of typing on Esc; the save has to be flushed by the code that
  removes the dialog (modal close and the router).
- `sessionStorage` survives reload and a session-expiry re-login but not a closed window,
  which is the right lifetime for unsent prompts on a shared machine.

**Ideas for later**

1. Drafts for the AI plugin builder description and amendment input.
2. Keep the provider / schedule the user picked with the draft (today only the prompt).
3. Stacked dialogs (picker on top of a form), carried over from 00:20.

README screenshots are unaffected (the pill only shows when a draft exists).

## 2026-10-23 (10:20): runs list — counts on the filters, "failed" with timeouts, load more

Category: **logic correctness + UX (runs list, API)**. The last rounds were prompt drafts
(UX), the queue budget re-check and the stop/queue work (runner); this one fixes what the
runs list silently hid.

**Done**

- **The list no longer stops at 200.** It loads 100 runs at a time; below the table a 48 px
  footer says "已显示 100 / 523 · 加载更多" ("Showing 100 of 523 · Load more") and goes away
  when everything is shown. For the time sorts the next page starts after the last run shown
  (`/api/runs?before=<run id>`, a keyset cursor on `(created_at, id)`), so a run that starts
  while you read doesn't shift the pages or repeat a row; cost / tokens / duration sorts page
  by `offset` (rows deduped by id). Pages already loaded stay when the list refreshes live or
  re-renders from cache (up to 1000 rows).
- **Filters say how many.** Each chip carries its count for the same task and search text
  (`GET /api/runs/counts`, one grouped query, refreshed with the list when `/api/rev` moves).
- **"Failed" includes timeouts** — before, a timed-out run showed under no filter except All.
  New chip **"已停止 / Stopped"** for runs stopped by hand or skipped (budget / paused task):
  on purpose, not a fault, so they stay out of Failed. Each grouped chip explains itself in
  its tooltip. `?status=<exact status>` still works for links and scripts.
- **Bug: switching the status chip dropped the task filter** ("View all" from a task page,
  then "Failed", showed every task's failures). The task stays now. The task name moved from
  the toolbar's right end to the page subtitle, so search, five chips and sort fit one row at
  1024×655 in both languages (search shrinks 280 → 140 px before anything wraps).
- Same on every OS: plain SQL + DOM; numbers through `Intl.NumberFormat`, no new OS calls.
  All parameters bound (`IN (?,?)`, LIKE escape unchanged).
- Verified in headless Chrome at 1024×655 (zh-CN, en) on 249 demo runs: 100 → 200 → 249,
  no duplicates, footer hides at the end, toolbar 57 px (one row), no page errors.
  Shots: `/workspace/shots/runs-filter-counts-1024x655.png`, `runs-load-more-1024x655.png`
  (+ `-en-`).
- Tests: `TestRunsFilterGroupsAndCounts` (groups, exact status, counts with search / task,
  injection text counted as text, POST 405, long search 400), `TestRunsPaging` (keyset pages
  across same-second runs and a run inserted between pages, `sort=old`, offset for cost,
  `before` refused with cost sort / unknown id, cursor + filter), `TestRunsPageUI` (wiring,
  CSS, i18n keys + placeholders).

**Inspiration**

- n8n `packages/cli/src/executions/execution.service.ts` `findManyAndCount()`: pages with a
  `lastId` cursor and returns the matching `count` alongside, so the list can show "x of y"
  and a load-more. n8n `packages/@n8n/db/src/repositories/execution.repository.ts`: `error`
  and `crashed` are both failures, while `canceled` is "somebody stopping a run on purpose,
  which is not a fault" — the same split as our Failed vs Stopped. No code copied.

**Learned**

- A status filter that maps 1:1 to DB values hides whole states the moment a new status is
  added (timeout, skipped). Filters should be user-facing groups.
- The SWR re-render reruns the route, so per-page state (pages loaded) has to live in the
  view object keyed by the filter, or a background refresh throws "Load more" away.

**Ideas for later**

1. Date range on the runs list ("today / 7 days / custom"), reusing the keyset cursor.
2. Select several runs → rerun / export / mark important.
3. Home page line "N runs skipped by budget today" linking to `#/runs?status=stopped`.

## 2026-10-23 (16:00): macOS desktop "Update" button did nothing

Category: **bug fix (desktop, macOS)**. Committed as `597e1d6`; this entry was missing and is
added by the next run.

**Done**

- The update confirmation used `window.confirm()`, which WKWebView answers with `false`
  without showing anything, so "Update" silently did nothing on macOS. It is an in-page dialog
  now, and a test forbids native `confirm/alert/prompt` in app.js.
- Checking and updating run as a background job the UI polls: checking → up to date (check
  time in the tooltip) → new version → download progress → installing → restart, with retry on
  error. Each source times out after 15 s, the whole check after 45 s; a download with no data
  for 30 s is aborted; a proxy timeout says to check the proxy node.
- Tests: `internal/app/updatejob_test.go`, `internal/updater/stall_test.go`,
  `internal/webui/nativedialog_test.go`.

**Ideas for later**

1. Show the update job in the tray menu ("Downloading 42 %").

## 2026-10-23 (18:20): JSON API answers gzipped

Category: **resource usage (network, server + browser)**. The last rounds were the runs list
and an update bug; this one is underneath every page that polls.

**Done**

- `writeJSON` now encodes into a pooled buffer and, when the client accepts gzip and the body
  is at least 1 KB, sends it gzipped (pooled `gzip.Writer`, default level). Smaller answers,
  `gzip;q=0`, `Cache-Control: no-transform` and 204/304 go out as before, now with an exact
  `Content-Length`. Every `/api/` answer carries `Vary: Accept-Encoding`.
- Only JSON is compressed: the live log (SSE) stays identity and still flushes per batch,
  downloads (skill .zip, spend CSV) and the auth layer's 401/403 are untouched. The marker
  wrapper passes `Flush` and `Unwrap` through.
- **Same on every OS.** The desktop window's in-process handler already drops
  `Accept-Encoding` (WKWebView / WebView2 / WebKitGTK don't all decode it), so the desktop app
  gets identity bytes on macOS, Windows and Linux; the loopback bridge and server/browser mode
  get gzip. Pure Go `compress/gzip`, no new dependency.
- Numbers (demo agentd, 249 runs with varied prompts, curl): `/api/runs` 100 rows
  69.9 → 11.9 KB, 200 rows 140.4 → 23.0 KB; `/api/overview` 6.4 → 1.2 KB, `/api/providers`
  9.5 → 1.6 KB, `/api/settings` 2.9 → 0.7 KB; `/api/me` (323 B) and `/api/rev` unchanged.
  Response time on loopback the same (≈4 ms). Buffers above 256 KB are not kept in the pool.
- Verified in headless Chrome at 1024×655: runs page renders 100 rows, `overview`,
  `dashboard`, `runs` arrive gzipped, no page errors. Shot: `/workspace/shots/api-gzip-runs-1024x655.png`.
- Tests: `TestAPIJSONGzip` (gzip body decodes to the identity body, ≥3× smaller, identity has
  exact Content-Length, Vary on both, q=0, small answer, 400 error, index and 401 untouched),
  `TestDesktopAPIIdentity`, `TestSSENotGzipped` (real listener, gzip client, event arrives
  uncompressed), `TestWriteJSONStatusAndPool` (204, >256 KB answer, pool bound, no-transform).

**Inspiration**

- n8n `packages/cli/src/abstract-server.ts` `setupCommonMiddlewares()`: one `compression()`
  middleware in front of the whole REST API; expressjs/compression `index.js` only compresses
  above a 1 KB `threshold`, for compressible types, and honours `Cache-Control: no-transform`.
- Open WebUI `backend/open_webui/main.py`: `CompressMiddleware` (starlette-compress) added
  outermost, behind the `ENABLE_COMPRESSION_MIDDLEWARE` switch.
- We borrowed "threshold + no-transform + Vary", but compress only in our single JSON writer
  instead of a generic middleware, so streaming and downloads can't be buffered by mistake.
  No code copied.

**Learned**

- Go's `http.Client` adds `Accept-Encoding: gzip` and decodes on its own, so the existing SSE
  tests already ran through the gzip path; a test that wants to see the raw encoding has to
  set the header itself.
- Identical seeded rows compress 20×+ and flatter the result; measure with varied text.

**Ideas for later**

1. Gzip the spend CSV export and skill file listings the same way (needs the download path
   to keep `Content-Disposition` and size hints right).
2. `ETag` on the heavier GET answers (overview, providers) so an unchanged poll is a 304.
3. Brotli for static files, carried over from 22:20.

## 2026-10-23 (20:20): task page shows the real working folder — copy it, open it in Finder / Explorer

Category: **feature + cross-platform (task detail, desktop app)**. The last rounds were API gzip
(resource), the macOS update bug and the runs list; this one picks up idea 1 from 10:13.

**Done**

- **Bug: a task without its own folder showed "—"** under Workspace, although its runs work in
  `<home>/workspaces/<task id>`. The detail answer (`GET /api/tasks/{id}`) now returns the folder
  runs really use — the task's own, or the per-task default (also when the spec names the data
  folder, same rule as `app.prepareGuard`) — plus `workspace_default`. The list answer is unchanged.
- The path sits in a code chip that wraps a long path; a **"默认 / Default"** tag explains in its
  tooltip that tidebot keeps this folder for the task. **Copy path** button everywhere.
- **Desktop app: open the folder** (button, or `o` on the task page). It is named after the OS
  file manager, like VS Code: "在访达中打开 / Open in Finder" (macOS), "在资源管理器中打开 /
  Open in File Explorer" (Windows), "在文件管理器中打开 / Open in file manager" (Linux) —
  `GET /api/desktop/open` now also returns `os`. Hidden in the browser / server mode (no file
  manager there), and `o` does nothing when the button is hidden.
- `POST /api/desktop/open {"target":"workspace","id":<task id>}`: the server looks the folder up
  from the task, never from the page. The default folder is created first (it would be on the
  next run anyway); a task's own folder is never created by the UI — missing → 404 → "文件夹还
  不存在，任务第一次运行时会创建". Unknown / empty / path-looking ids are 404 and never reach
  the file manager.
- **macOS safety**: `open X.app` launches a bundle instead of showing it. `osopen` now shows any
  folder whose name has an extension (`.app`, `.bundle`, …) selected in its parent (`open -R`).
- Layout at 1024×655 (zh-CN, en): one 28 px row on the 8 px grid, path text level with the
  label, tag and buttons centred on the first line, tooltips anchored right so nothing overflows
  (scrollWidth stays 1024). Shots: `/workspace/tidebot-shots/task-workspace-open-1024x655.png`,
  `task-workspace-default-tip-1024x655.png` (+ `-en-`).
- Tests: `TestTaskWorkspaceShownAndOpened` (default path + flag, list untouched, `os` in GET,
  501 in browser, default created on open, own folder shown/opened but not created, data dir
  counts as default, bad ids never open), `TestTaskWorkspaceUI` (wiring, CSS, i18n keys,
  shortcut help), `TestCommands` (bundle folders revealed on macOS, plain folders opened).

**Inspiration**

- farion1231/cc-switch `src-tauri/src/commands/config.rs` `open_config_folder()`: the page names
  *which* folder (an app type), the backend resolves the path, creates it if missing, then opens it.
- microsoft/vscode `src/vs/workbench/contrib/files/electron-browser/fileActions.contribution.ts`:
  `REVEAL_IN_OS_LABEL` picks "Reveal in File Explorer / Finder / Open Containing Folder" by OS.
  No code copied.

**Learned**

- `[data-tip]` tooltips are centred by default; near the right edge of a 1024 px window a 280 px
  tooltip widens the page by ~36 px. Rows that end at the card's right edge need the right-anchored
  variant.
- The WebUI form can't set a task's folder (only `agentctl tasks create --workspace`), so the
  tooltip must not send people to "Edit" for it.

**Ideas for later**

1. Let the task form pick / type a working folder (desktop: native folder picker), with the default
   shown as placeholder.
2. "Open folder" on a run's detail page (runs keep their `workspace_dir`).
3. Show the folder's size and file count in the tooltip (reuse the storage scanner).

## 2026-10-23 (22:20): task form sets the working folder — type it, or pick it in the desktop app

Category: **feature + cross-platform (task form, desktop app)**. Idea 1 from 20:20: until now only
`agentctl tasks create --workspace` could give a task its own folder.

**Done**

- New **"工作文件夹 / Working folder"** field in the new / edit task dialog. Empty = the folder
  tidebot keeps for the task, shown as the placeholder ("默认：…/workspaces/<task id>"; a new task
  shows `…/workspaces/…`, its id doesn't exist yet). The field's ⓘ explains the rest.
- **Desktop app: "选择文件夹… / Choose folder…"** opens the native folder dialog (Wails
  `CanChooseDirectories`: NSOpenPanel / IFileOpenDialog pick-folders / GTK select-folder), starting
  at the current folder. Windows reports Cancel as an error; it is treated as cancel. Hidden in the
  browser / server mode (`GET /api/desktop/pick-folder` → `available:false`, POST is 501).
- **"改回默认 / Use the default folder"** icon clears the field (only shown when it has a value).
- The server cleans what was typed: surrounding quotes (Explorer's "Copy as path"), `~` / `~/x` /
  `~\x`, trailing separators, OS separators. Refused: relative paths, a drive / file system root,
  anything inside tidebot's home (keys, database), an existing file, > 1024 bytes. The data folder
  or the task's own default folder count as "default". Same check backs a live
  `GET /api/tasks/workspace-check`, so the form shows a small pill in the label row while typing —
  "将新建 / New" (created on first run) or "不可用 / Can't use" with the reason in its tooltip — and
  Save is blocked with that reason. The pill sits in the label row, so nothing below moves.
- `PUT /api/tasks/{id}` without `workspace` (an older open page) keeps the folder; `""` clears it.
  `tasksvc.UpdateSpec` now always syncs `tasks.workspace_dir` from the spec (like `Rollback`), so
  clearing really sends runs back to the default folder.
- Layout at 1024×655 (zh-CN, en): 36 px input with 28 px icon buttons centred on it (8 px gaps),
  tooltips in the label row anchored left so the modal doesn't clip them, `scrollWidth` 1024.
  Shots: `/workspace/tidebot-shots/task-form-workspace-picked-1024x655.png`,
  `task-form-workspace-default-1024x655.png`, `task-form-workspace-bad-1024x655.png` (+ `-en-`).
- Tests: `TestTaskFormWorkspace` (create with a quoted path, form round trip, edit without the
  field keeps it, bad paths refused and nothing changed, clear → default, default / data folder →
  default, `~`), `TestWorkspaceCheck`, `TestPickFolder` (browser 501, start only when an existing
  folder, cancel), `TestTaskFormWorkspaceUI` (wiring, CSS, i18n keys).

**Inspiration**

- farion1231/cc-switch `src/components/settings/DirectorySettings.tsx` and
  `src/hooks/useDirectorySettings.ts`: one row per folder — input with the resolved default,
  a browse icon (`selectConfigDirectory(currentValue)` opens at the current folder) and a
  reset-to-default icon, both with hover tips; picked / typed values are trimmed and empty means
  default (`sanitizeDir`). No code copied.

**Learned**

- `[data-tip]` tooltips are centred; in a modal's left column they are clipped by the modal's
  overflow. Label-row tips there need the left-anchored variant.
- Wails v3 beta.30 returns `cancelled by user` as an error on Windows only; macOS / Linux return "".
- The modal's unsaved-changes guard only counts trusted input events, so values set from the folder
  dialog or the reset icon must mark the field touched by hand.

**Ideas for later**

1. Remember recently used folders and offer them as suggestions (`<datalist>`), like VS Code's
   "Open Recent".
2. Drag a folder from Finder / Explorer onto the field to fill it (desktop app gets the path).
3. Warn (not refuse) when the folder is the whole home folder, since the agent may write anywhere in it.

## 2026-10-24 (00:20): change the password in the WebUI, sign out other sessions

Category: **security + "everything in the WebUI"** (Settings → Security). The last two rounds were
features for the task folder; before that resource usage. Until now the password could only be
changed with `agentctl auth set-password`, and there was no way to end a login left open on
another computer.

**Done**

- Security → Password row: "已设置 / Set" pill plus a **"修改密码 / Change password"** button
  ("设置密码 / Set password" and a "未设置" pill when a desktop window runs without one). The row
  text keeps the CLI as the forgot-it path; the command chip no longer breaks mid-word.
- Dialog: current password, new password (with "显示 / Show" for both new fields), repeat. Live
  "至少 8 位 / At least 8 characters" hint that turns green, "两次输入不一样" once the repeat is as
  long as the new one, "和当前密码一样" on submit. Enter submits. Inputs carry
  `current-password` / `new-password` plus a hidden `username` so password managers fill / save
  them. Fits 1024×655 (modal 520×474, footer visible, scrollWidth 1024).
- `POST /api/auth/password {current,new}` (session + CSRF, 4 KB body cap): `auth.ChangePassword`
  checks the current password (not needed only when none is set yet), 8–1024 bytes, not the same;
  writes the argon2id hash and **deletes every other session in the same transaction** — this
  window stays. Answer: `{signed_out:n}` → toast "密码已更新，已退出其他 n 处登录". Errors carry a
  `code` (`bad_current` 403, `length` / `same` 400). Nothing echoes or logs a password.
- **Wrong current passwords count as failed logins** for that IP (`login_attempts`), so a stolen
  session can't brute-force the password: after 5 the endpoint answers 429 + `Retry-After` and the
  dialog counts down on its submit button.
- Session row: **"退出其他登录（n）/ Sign out others (n)"** when other live sessions exist
  (`/api/settings` now returns `password_set`, `other_sessions`; `POST /api/auth/sessions/others`).
  What "others" means is in the button's tooltip.
- Same on macOS / Windows / Linux: plain WebUI + Go, no OS paths; the desktop window's local
  session counts as "this window" and is kept.
- Shots: `/workspace/tidebot-shots/password-change-zh-CN-1024x655.png`,
  `security-row-zh-CN-1024x655.png` (+ `-en-`).
- Tests: `TestPasswordChange` (CSRF needed, bad current / short / too long / same, success keeps
  this session and ends the other, old password refused, new one works, GET 405),
  `TestPasswordChangeRateLimited` (5 wrong guesses → 429 even with the right one, nothing
  changed), `TestPasswordFirstSetAndSignOutOthers`, `TestPasswordUI` (wiring, CSS, i18n keys).

**Inspiration**

- louislam/uptime-kuma `src/components/settings/Security.vue`: current / new / repeat fields with
  `autocomplete` hints, mismatch shown on the repeat field, fields cleared after success.
- open-webui/open-webui `backend/open_webui/routers/auths.py` `update_password()` (re-verify the
  current password, validate, hash, then `disconnect_user_sessions`) and
  `src/lib/components/chat/Settings/Account/UpdatePassword.svelte`. We keep the current window
  signed in instead of signing everyone out. No code copied.

**Learned**

- `.modal form` sets a 16 px flex gap, which beats a single-class rule on the form; reserved error
  lines then doubled the spacing. Scope dialog layout rules as `.modal .x`.
- A re-check of the password inside a signed-in session is a second login form and needs the same
  rate limit; `DisableTOTPChecked` (2FA off) still has none.

**Ideas for later**

1. Rate-limit the "turn off 2FA" password check the same way (share `checkRateLimit`).
2. List sessions (created, last seen, IP, "this window") with a per-row sign-out, like GitHub's
   sessions page.
3. Have `agentctl auth set-password` (the forgot-password reset) sign out all browser sessions too,
   once the desktop window re-creates its local session on 401.

## 2026-10-24 (02:20): task list shows the last 10 runs, not just the last status

Category: **UI polish + small logic fix** (task list). The last rounds were security (password),
the task form and the task folder; this one is the list people look at most.

**Done**

- The "上次运行 / Last run" column is now **"最近运行 / Recent runs"**: a strip of the task's last
  10 runs (6×16 px cells on a 2 px gap, oldest left, empty slots in sand for newer tasks; green
  succeeded, red failed / timeout, amber skipped, blue running — pulsing, paused while the tab is
  hidden and off with reduced motion). Each cell links to its run; hover shows time · status ·
  duration · cost, anchored right so it stays inside the window. Under it: when the newest run
  started (live "x 分钟前", full time in the tooltip) and **"成功 8/10 / 8/10 OK"**, red when any
  failed. Stopped and budget-skipped runs don't count as failures (said in the tooltip). No runs:
  "从未 / Never". Sorting by the column sorts by the newest run's time instead of the status word.
- The task name column now takes the space that's left and ellipsizes (`width:100%; max-width:0`),
  so the wider cell never pushes the table past the card at 1024×655 (scrollWidth 1024 in zh-CN and
  en; it was 1033 before the fix while building this).
- **Bug: "今日运行 / Runs today" counted the UTC date.** In Asia/Shanghai a run at 07:00 counted for
  "yesterday". It now counts from local midnight in the display zone, like the home page KPIs.
- **Fewer queries:** `GET /api/tasks` filled last status and runs today with two queries per task;
  it now uses two queries for the whole list (one `ROW_NUMBER() … PARTITION BY task_id` window on
  `idx_runs_task_created`, one `GROUP BY task_id`). New list fields `last_run_at` and `beats`
  (omitted when empty); the task detail answer is unchanged.
- Same on macOS / Windows / Linux, desktop window and browser: plain HTML/CSS cells, no fonts or
  paths involved, `Ctrl`/`⌘` not used.
- Shots: `/workspace/tidebot-shots/task-list-recent-runs-1024x655.png`,
  `task-list-recent-runs-tip-1024x655.png`, `task-list-recent-runs-en-1024x655.png`.
- Tests: `TestTaskListRecentRuns` (newest 10 oldest first, last status/time, local-day runs today
  across midnight in UTC+14, archived task left out, idle task empty, detail answer untouched),
  `TestTaskListRecentRunsUI` (wiring, CSS, i18n keys).

**Inspiration**

- louislam/uptime-kuma `src/components/MonitorListItem.vue`: every monitor row in the list carries
  `<HeartbeatBar size="small">` next to an uptime pill, so a glance at the list shows which one is
  flaky. `src/components/HeartbeatBar.vue`: fixed number of slots with empty placeholders, narrower
  beats for `size !== "big"`, a title per beat. We use a fixed 10 slots (no resize logic) and put
  the success count under the strip. No code copied.

**Learned**

- A `small.clamp1 { max-width: 240px }` in the name column made the table's minimum width rigid;
  any wider column elsewhere overflowed the card. Letting the flexible column have `max-width: 0`
  is the usual table trick and keeps the ellipsis.
- A "today" built with `time.Now().UTC().Format("2006-01-02")` is wrong for 8 hours a day in the
  user's zone. This was the last one in non-test code; day boundaries go through `s.loc()`.

**Ideas for later**

1. Same small strip on the skills list (runs that used each skill) and the task detail header.
2. Filter the task list by "failing" (last run failed / timed out), with a count like the runs list.
3. Click the "成功 8/10" text to open the runs list filtered to that task.

## 2026-10-24 (04:20): 2FA codes work once, turning 2FA off is rate-limited

Category: **security / correctness** (sign-in and Settings → Security). The last rounds were UI and
features; this closes two gaps in two-factor sign-in, one of them idea 1 from the 00:20 entry.

**Done**

- **A 6-digit code is accepted once.** Before, any code was valid for its whole ±30 s window, so a
  code seen over a shoulder or in a proxy log could sign in again within about 90 s. Now
  `users.totp_last_step` (new column, added idempotently) keeps the time step of the last accepted
  code; sign-in only accepts a code from a **later** step (RFC 6238 §5.2). The check is one
  conditional `UPDATE … WHERE totp_last_step < ?`, so two sign-ins racing with one code can't both
  get in. A refused reuse is logged in `login_attempts` as `totp_reused` and counts toward the
  lockout. Recovery codes were already single-use.
- **The code that turns 2FA on is spent too** (WebUI confirm and `agentctl auth totp-setup`, now
  via `EnableTOTPWithCode`), so it can't be replayed for a sign-in. Code comparison is constant-time.
- **Turning 2FA off is rate-limited like sign-in:** wrong passwords count as failed logins for that
  IP; after 5 the endpoint answers 429 + `Retry-After` even with the right one. Errors carry
  `code: bad_password`; other failures are a 500 instead of a 403 that looked like a wrong password.
  With no password set (desktop window) no password is asked.
- `agentctl auth totp-disable` now also clears the recovery codes, so a later setup doesn't carry
  old ones.
- Dialog: a real `<form>` (Enter submits, hidden `username` + `current-password` for password
  managers), "请输入密码确认" when empty, "密码不对" only for a wrong password, a countdown on the
  disabled button while locked out, no password field when none is set. Sign-in's wrong-code
  message now says a code works only once. zh-CN and en.
- Same on macOS / Windows / Linux, desktop window and browser: Go + plain HTML, no paths or keys
  involved. Modal 520×291 at 1024×655, scrollWidth 1024.
- Shots: `/workspace/tidebot-shots/2fa-off-wrong-zh-CN-1024x655.png`,
  `2fa-off-locked-zh-CN-1024x655.png`, `2fa-off-wrong-en-1024x655.png`.
- Tests: `TestTOTPCodeUsedOnce` (setup code refused for sign-in, next code once, older code refused
  after a newer one, `totp_reused` logged, disable clears marker and recovery codes),
  `TestTOTPConcurrentReuse` (6 parallel sign-ins with one code → exactly 1), `TestTOTPStepWindow`,
  `TestDisableTOTPCheckedRateLimit` (lockout shared with sign-in, per IP),
  `TestTwoFADisableRateLimited` (HTTP 429 + Retry-After, 2FA stays on), `TestTwoFADisableUI`;
  `TestTwoFAThreeStepFlow` updated for one-time codes.

**Inspiration**

- dani-garcia/vaultwarden `src/api/core/two_factor/authenticator.rs` `validate_totp_code()`: loops
  over the ±1 step window and accepts a match only when `time_step > twofactor.last_used`, then
  saves that step; a match at or below it is logged as "already been used". Storing the step (not
  the code, as go-gitea/gitea `models/auth/twofactor.go` `LastUsedPasscode` does) also refuses older
  codes still inside the window. No code copied.

**Learned**

- Tests that built TOTP codes with `time.Now()` at each call could straddle a 30 s boundary; with
  one-time codes that turns into a flaky "replay accepted". Take one `t0` and derive every code from it.
- A 2FA-off check that answers 403 for every error made a database error look like a wrong password.

**Ideas for later**

1. Ask for a current 2FA code (or a recovery code) when turning 2FA off, not only the password.
2. Show the lockout wait as "14:57" instead of "897 秒" in the password and 2FA dialogs.
3. Rate-limit the 2FA setup confirm step and show "codes left" with a regenerate button.

## 2026-10-24 (06:20): SQLite syncs at checkpoints, not on every write

Category: **resource usage (disk I/O, core)**. The last rounds were security (2FA, password) and
the task list UI; this one is invisible but touches every write tidebot makes.

**Done**

- `db.Open` now sets `synchronous(NORMAL)` on every connection. In WAL mode the default (`FULL`)
  fsyncs on each commit; tidebot commits a lot of small rows (usage every 5 s per run, log offsets,
  session last-seen, scheduler state). Measured on the box with 1000 one-row commits: 0.19 ms →
  0.02 ms per commit, and the 1000+ `fsync` calls drop to the few done at checkpoints. Less SSD
  wear and fewer wake-ups on laptops. The trade-off: after an OS crash or power cut the last
  commits before it may roll back; the file never corrupts and an app crash loses nothing.
- `journal_size_limit(8 MiB)`: after a checkpoint the `-wal` file is cut back instead of keeping
  its peak size (it grows past 4 MiB when a long read blocks checkpoints, e.g. a backup).
- Query-planner stats: `PRAGMA optimize=0x10002` (with `analysis_limit=400`) once at open, plain
  `PRAGMA optimize` every 6 h with the retention tick and before the app closes, as the SQLite
  docs suggest for long-lived connections. No-op when tables didn't change much.
- Same on macOS / Windows / Linux, desktop and server: pure-Go SQLite (modernc), DSN pragmas only,
  no paths. No UI change, so no screenshot.
- Tests: `TestOpenConnectionPragmas` (WAL, synchronous=1, foreign keys, busy timeout, size limit —
  also on a connection opened later by the pool), `TestWALTrimmedAndDurable` (a held reader grows
  the WAL past 12 MiB; after the checkpoint it's ≤ 8 MiB; rows survive close + reopen). The size
  test fails without the new pragma.

**Inspiration**

- louislam/uptime-kuma `server/database.js` `initSQLite()`: WAL + `synchronous = NORMAL` with the
  comment that FULL is safer but slower; `close()` checkpoints before closing.
- pocketbase/pocketbase `core/db_connect.go` `DefaultDBConnect()`: per-connection `_pragma=` DSN
  with `busy_timeout` first, `journal_size_limit`, `synchronous(NORMAL)` on modernc.org/sqlite.
  No code copied.

**Learned**

- `journal_size_limit` only bites when the WAL is reset, i.e. on the first write after a complete
  checkpoint; a checkpoint alone leaves the file at full size.
- With `SetMaxOpenConns(1)` a pragma set by `db.Exec` after open would be lost if the pool ever
  reopened the connection; DSN `_pragma=` is the safe place.

**Ideas for later**

1. Show WAL size next to the database size in Storage (tooltip), and checkpoint(TRUNCATE) on
   "Shrink" (already done) — also after a backup finishes.
2. `cache_size`: measure RSS with the default 2 MiB vs 8 MiB on a 100 MB database before changing.
3. Batch the per-run 5 s usage writes of concurrent runs into one transaction.

## 2026-10-24 (08:20): task list — "failing" filter, counts on every chip, rate opens the runs

Category: **UX / navigation** (task list). The last rounds were disk I/O, 2FA and the task list's
run strip; this builds on the strip (ideas 2 and 3 from 02:20) so a broken task is one click away.

**Done**

- New chip **"失败中 / Failing"**: tasks whose newest run *with a result* failed or timed out.
  Running, queued, stopped and budget-skipped runs are passed over, so a task that is just running
  again, or was stopped by hand, keeps the verdict of its last real result. Worked out on the
  server (`failStreak` over the 10 runs the list already loads, no new query): list fields
  `failing` and `fail_streak` (omitted when false / 0).
- **Counts on every chip** ("全部 5 · 已启用 5 · 已暂停 0 · 失败中 2"); like the runs list they follow
  the search box and skill filter, not the chip itself. The failing count is red when above 0.
- The filter is **in the address** (`#/tasks?status=failing`): reload, back/forward and links open
  the same view. Changing the chip uses `history.replaceState`, so no hashchange, refetch or
  repaint. Unknown values fall back to "all". Plain `#/tasks` keeps the last chip (as before).
- **"成功 0/2 / 0/2 OK" is now a link** to that task's runs (`#/runs?task=…`); its tooltip adds
  "已连续失败 2 次 / Failed 2 times in a row" when failing.
- Empty failing view says so in a good way ("没有失败中的任务 · 每个任务最近一次有结果的运行都成功了").
- Command palette: "失败中的任务 / Failing tasks".
- Same on macOS / Windows / Linux, desktop window and browser: plain HTML/CSS, hash routes, no
  paths or modifier keys. 1024×655: chips + skill select + count fit one row in zh-CN and en,
  scrollWidth 1024.
- Shots: `/workspace/tidebot-shots/task-list-failing-1024x655.png`, `task-list-failing-tip-1024x655.png`,
  `task-list-failing-en-1024x655.png`, `task-list-failing-tip-en-1024x655.png`.
- Tests: `TestFailStreak` (table: passes over running/queued/canceled/skipped, stops at the first
  success), `TestTaskListRecentRuns` extended (`failing` + streak on the list answer, idle task has
  neither), `TestTaskListFailingFilterUI` (wiring, CSS, i18n keys).

**Inspiration**

- louislam/uptime-kuma `src/components/MonitorListFilter.vue`: the status filter lists Up / Down /
  Pending / Maintenance each with its count (`$root.stats.down` …) next to Running / Paused, so
  "what's broken" is a filter, not a scan. `src/components/MonitorList.vue` keeps `filterState` and
  matches `monitor.status` against it. We use chips (one row fits at 1024) instead of a dropdown,
  and put the filter in the hash. No code copied.

**Learned**

- "Failing" needs a definition that ignores runs without a result; otherwise every running or
  stopped task flips state and the chip flickers while you look at it.
- `history.replaceState` on a hash route keeps the URL honest without going through `route()`;
  the existing soft refresh then reads the same params, so live updates keep the chip.

**Ideas for later**

1. Home page health card: a "失败中 N" link to `#/tasks?status=failing` when N > 0.
2. Favicon badge / notification when a task *starts* failing (streak goes 0 → 1), not on every failure.
3. Sort by fail streak ("most broken first") and show the streak on the task detail header.

## 2026-10-24 (09:20): runs list — filter by date (quick ranges + a small calendar)

Category: **missing feature** (runs page, API). The last rounds were UX/navigation (task list),
disk I/O and security; this is idea 1 from 10-23 10:20 ("date range on the runs list").

**Done**

- Runs page head has a date button next to "新建快速运行": **全部时间 / 今天 / 昨天 / 最近 7 天 /
  最近 30 天** apply at once; a month calendar picks any span (click the first day, then the last;
  hover previews the span, future days are greyed out, today has a dot). Apply / Clear in the
  footer. Keyboard: arrows move by day / week (across months), Enter picks, Esc closes and gives
  focus back to the button. The button turns blue and shows the span ("10月12日 – 10月22日",
  "Oct 12 – Oct 22", year added when it isn't this year); the exact bounds and zone are in its
  tooltip, not on the page.
- Days are calendar days in the scheduler's zone, resolved **on the server** (`runsRange`), so the
  client and server agree on "today" and the home page "今日运行" count matches `range=today`.
  API: `GET /api/runs?range=today|yesterday|7d|30d` or `from=/to=YYYY-MM-DD` (both days included,
  either may be left out); bad values are a 400. Bounds go in as parameters
  (`created_at >= ? AND created_at < ?`; RFC3339 UTC text sorts in time order).
- The status chip counts, search, sort, keyset "load more" and the task filter all follow the range;
  the range is in the address (`#/runs?range=7d`, `#/runs?from=…&to=…`), so reload / back / links
  keep it and switching chips keeps it.
- Empty range says so ("最近 7 天没有运行") with a "查看全部时间" button.
- Home page "今日运行" card is now a link to today's runs; command palette has "今天的运行".
- New index `runs(created_at)` (migration 010): the list's newest-first order and the range no
  longer scan the whole table when no task filter is set.
- Same on macOS / Windows / Linux, desktop window and browser: no native date input (WebKitGTK
  and WKWebView differ there), plain buttons + CSS grid, Intl for month / weekday names (Monday
  first in zh-CN, Sunday in en), no modifier keys. 1024×655: popover 384×320 under the button,
  page scrollWidth 1024 in zh-CN and en.
- Shots: `/workspace/tidebot-shots/runs-range-pick-1024x655.png`, `runs-range-applied-1024x655.png`,
  `runs-range-empty-1024x655.png`, `home-runs-today-link-1024x655.png` (+ `-en` for each).
- Tests: `TestRunsRange` (table in a fixed UTC+8 zone: presets, open ends, swapped / bad dates,
  injection text, an instant that is already tomorrow in UTC+8), `TestRunsDateRangeFilter` (list,
  counts, search, status, keyset paging both ways, dashboard "today" agrees, 400s),
  `TestRunsDateRangeUI` (wiring, CSS, i18n keys).

**Inspiration**

- n8n-io/n8n `packages/frontend/editor-ui/src/features/execution/executions/components/ExecutionsFilter.vue`
  and `executions.utils.ts`: start / end date pickers in the executions filter, turned into
  `startedAfter` / `startedBefore` for the query and counted as an active filter (badge), with
  date changes debounced. We keep whole days, resolve them on the server in the scheduler's zone,
  add one-click quick ranges and keep the range in the hash. No code copied.

**Learned**

- Letting the client send instants would make "today" depend on the browser's zone; sending day
  keys and resolving them next to the data keeps every count on the page consistent.
- A hover preview must not rebuild the grid (the element under the pointer would be replaced and
  `mouseenter` fires again); toggling classes keeps it stable.

**Ideas for later**

1. Date range on the spend page reusing the same picker (today it has 7d / 30d / all).
2. "Export these runs" (CSV) for the current filter and range.
3. Per-day mini histogram above the calendar (runs per day, failures red), like Grafana's range picker.

## 2026-10-24 (12:20): spend page — click a day in the chart to see only that day

Category: **interaction / accessibility** (spend page, not touched since 10-22). The last rounds
were the runs / task lists, SQLite and 2FA; this makes the daily chart a way in, not just a picture.

**Done**

- Every bar of the daily spend chart is now a button. Click (or Enter / Space) picks that day:
  the total, the breakdown table (any tab: task, provider / model, model, provider) and the CSV
  export narrow to it; click again, the chip's × or Esc goes back to the whole range. The picked
  bar stays blue and its date label bold, the others fade to half; the bars switch at once and the
  table follows when its answer is in (cached per range + tab + day, so going back is instant, no
  skeleton, no flash).
- Next to the total a small chip says "仅 10月21日周三 / Only Wed, Oct 21", and a "当天运行 / Runs
  that day →" link opens `#/runs?from=…&to=…` (the date filter from the 09:20 round).
- Keyboard: the chart is one tab stop (roving tabindex on the picked day, else today); ←/→ move
  day by day, Home / End jump to the ends, the focused bar shows its tooltip (date · amount · what
  a click does) and a focus ring. Screen readers get `aria-pressed` and the date + amount as label.
- The view is in the address: `#/spend?range=30d&by=model&day=2026-10-21` (defaults left out),
  changed with `history.replaceState`, so reload, back / forward and links reopen it; plain
  `#/spend` keeps the last range and tab but not the day. Switching to a range that no longer
  holds the day drops the day.
- API: `GET /api/spend/breakdown` and `/api/spend/export` take `day=YYYY-MM-DD` (a real date not
  before the range start, else 400); the per-day series still covers the whole range so the chart
  doesn't move. Day goes in as a parameter. The export file is named `tidebot-spend_<day>.csv`.
- Same on macOS / Windows / Linux, desktop window and browser: plain buttons + CSS, Intl for the
  date, no modifier keys, transition off with reduced motion. 1024×655: chip + link on one line in
  zh-CN and en, scrollWidth 1024.
- Shots: `/workspace/tidebot-shots/spend-day-picked-1024x655.png`, `spend-day-keyboard-1024x655.png`,
  `spend-day-hover-1024x655.png` (+ `-en` for the first two). Demo data only.
- Tests: `TestSpendDay` (valid, before the range, impossible date, injection text),
  `TestSpendBreakdownDay` (rows / total narrow, series unchanged, empty day, 400s, export rows and
  file name), `TestSpendDayUI` (wiring, keys, CSS, i18n, no native dialogs).

**Inspiration**

- open-webui/open-webui `src/lib/components/admin/Analytics/ChartLine.svelte` (hovered day shows
  the per-model split, other series fade) and `Dashboard.svelte` (leaderboard rows open a
  per-model drill-down, `selectedModel` + `AnalyticsModelModal.svelte`). winfunc/opcode
  `src/components/UsageDashboard.tsx` has hover-only daily bars, which is what we had. We drill
  down in place (the table under the chart) instead of a modal, and add keyboard and the address.
  No code copied.

**Learned**

- Re-rendering the chart on pick drops focus; remembering the focused day and refocusing after the
  paint keeps arrow-key browsing smooth.
- The server must treat the day as part of the range (reject days before `since`), otherwise a
  stale link shows a total that the range chip doesn't explain.

**Ideas for later**

1. Shift-click a second bar to pick a span of days (same picker as the runs list).
2. Stack the bars by provider (colours from the provider icons) with a legend, like Open WebUI's chart.
3. Clicking a row in "by task" opens that task's runs for the picked day.

## 2026-10-24 (15:20): task form — retries, missed runs and success notices editable in the WebUI

Category: **missing feature / "everything from the WebUI"** (task form, API). The last rounds were
list filters and the spend chart; this one closes a gap: the per-task run policy (`task_policies`:
retries, catch-up, success notices) existed since phase 2 but could only be changed with
`agentctl call policy.set`.

**Done**

- The new / edit task dialog has a folded "失败与补跑 / Retries & missed runs" box under the working
  folder. Folded, its line says what is chosen ("重试 2 次 · 错过补一次", "no retry · skip missed ·
  notify on success") and updates as you change things; the breaker rule (3 failures in a row →
  paused) is in the ⓘ tooltip, not on the page.
- Inside: **失败重试** 不重试 / 最多 1–5 次 (tooltip: only temporary errors, ~1 min then ~5 min);
  **错过的运行** 跳过 / 补跑一次 / 逐个补跑（最多 5 次）; **补跑期限** 1 h / 6 h / 12 h / 1 d / 3 d / 7 d
  (an odd stored value is kept as its own option; greyed out when "skip"); **成功时也通知**.
- When the task is already failing the box opens by itself with a warning line
  "已连续失败 2 次，再失败 1 次会自动暂停。".
- API: `GET /api/tasks/{id}/form` returns `form.policy`, `fail_streak`, `breaker_at`;
  `POST /api/tasks` and `PUT /api/tasks/{id}` take an optional `policy`
  (`retry_max` 0–5, `catchup` skip|run_once|run_all, `catchup_grace_minutes` 1–10080,
  `notify_success`). Left out = unchanged (older pages keep working). Priority, allowed tools,
  side effects and the failure count are never touched by the form. Values are validated before
  anything is written; SQL is the existing parameterized upsert.
- Priority ("urgent may run on battery") is deliberately **not** shown: nothing reads it yet
  (`policy.AllowedOnBattery` has no caller), and a switch that does nothing is worse than none.
- Same on macOS / Windows / Linux, desktop window and browser: native `<select>` / checkbox /
  `<details>`, no paths or modifier keys. 1024×655: the box fits the dialog, footer buttons stay
  visible, page scrollWidth 1024 in zh-CN and en.
- Shots: `/workspace/shots/task-policy-open-1024x655.png`, `task-policy-changed-1024x655.png`,
  `task-policy-new-collapsed-1024x655.png` (+ `-en` for the first two). Demo data only.
- Tests: `TestTaskFormPolicy` (defaults shown, create with policy, edit keeps priority / tools /
  failure count, leaving `policy` out changes nothing, six bad bodies incl. injection text → 400 and
  nothing written), `TestTaskFormPolicyUI` (wiring, JS defaults equal `policy.Default`, CSS, i18n,
  no native dialogs).

**Inspiration**

- louislam/uptime-kuma `src/pages/EditMonitor.vue`: "Retries" sits next to the interval with a
  one-line description, the retry interval only appears when retries > 0, and "Resend notification
  if down X times" says in its label what the number means ("resend every 3 times" / "disabled").
  We fold the block (most people keep defaults), put the meaning on the folded line, disable the
  window when it doesn't apply, and keep long explanations in tooltips. No code copied.

**Learned**

- An optional pointer field (`policy` omitted vs. present) lets a form grow without breaking an
  older open tab: its PUT just leaves the policy alone.
- `policy.Store.Put` already preserves `consecutive_failures`; reading the row first and changing
  only the four form fields is what keeps the CLI-only fields (priority, tools) safe.

**Ideas for later**

1. Wire `priority` for real (skip non-urgent scheduled runs on battery / low-power mode on all three
   OSes), then show it in this box.
2. Make the breaker threshold per task (3 now, fixed) and show "paused by breaker" with a
   one-click "reset and resume" on the task page.
3. Show the policy summary as a tooltip on the task detail header, so you don't need to open Edit.

## 2026-10-24 (18:20): paused tasks say why — and resuming starts the failure count over

Category: **logic / correctness** (pause reasons, circuit breaker). The last rounds were list
filters, the spend chart and the task form; this one fixes a quiet bug and a blind spot.

**Done**

- Bug: after the breaker paused a task (3 failures in a row) and you resumed it, the failure count
  stayed at 3, so the very next failure paused it again. Resuming a paused task (WebUI, agentctl,
  saving the form as enabled) now clears `consecutive_failures`; saving an already active task does
  not touch it.
- Every pause now records why and when: new columns `tasks.pause_kind` (user / breaker / budget /
  pack / plugin), `pause_detail` (error class, budget reason, plugin id; ≤300 bytes, cut on a rune
  boundary) and `paused_at` (migration 011). Pausing an already paused task keeps the first reason
  (a breaker trip after a manual pause does not relabel it, nor does editing a paused task).
  Leaving paused / archiving clears them. Tasks paused before this have an empty kind and just say
  "paused". The reason strings that `SetStatus` and `Cost.PauseTask` used to accept and drop are
  now stored; the breaker uses `Tasks.Pause(…, breaker, class)` instead of the budget pause.
- WebUI: the status pill says it in a word — 失败暂停 / Paused · failing, 预算暂停 / Paused · budget,
  待启用 / To review, 插件暂停 / Paused · plugin, plain 已暂停 for a manual pause — and the tooltip
  (hover or keyboard focus) gives the sentence: when, and the localized error class or budget
  reason. Same on the task list, task page and home heartbeat rows (`/api/tasks`,
  `/api/tasks/{id}`, `/api/dashboard` carry `pause_kind`, `pause_detail`, `paused_at`,
  `breaker_at`).
- Task page, automatic pauses only: one full-width line under the header, e.g.
  "连续失败 3 次（认证失败），已自动暂停。修好后点「恢复」，失败计数会清零。" with a link to the
  task's failed runs (breaker) or the spend page (budget). Resume shows a toast saying the count
  was reset (or, for budget, that it may pause again). No native dialogs.
- Same on macOS / Windows / Linux, desktop window and browser: plain SQL + CSS tooltips, no paths,
  no modifier keys. 1024×655: the line fits on one row in zh-CN and en, page scrollWidth 1024.
- Shots: `/workspace/tidebot-shots/task-paused-breaker-1024x655.png`,
  `task-list-pause-reason-1024x655.png` (+ `-en`). Demo data only.
- Tests: `TestPauseReason` (tasksvc: kinds, first reason kept, resume resets the count,
  active→active doesn't, rune-safe cut, injection text stored verbatim, archive clears),
  `TestRetryThenBreaker` extended (breaker records the class; after resume one failure doesn't
  pause again), `TestPauseReasonAPI` (detail / list / dashboard, budget pause, resume via CSRF,
  manual pause = user, editing keeps the reason), `TestPauseReasonUI` (wiring, escaping, CSS,
  i18n incl. every error class, no native dialogs).

**Inspiration**

- n8n-io/n8n `packages/cli/src/active-workflow-manager.ts` + `activation-errors.service`: when a
  trigger fails, the workflow is deactivated and the error is registered per workflow, then cleared
  on successful re-activation; `packages/frontend/editor-ui/src/features/workflows/components/
  WorkflowActivationErrorMessage.vue` shows it on demand. louislam/uptime-kuma
  `src/pages/Details.vue` has the paused-monitor Resume button in the header. We keep the reason
  on the task row, show it in a word + tooltip, and clear the failure count on resume. No code
  copied.

**Learned**

- Status writes came from three places with a `reason` argument that was silently dropped
  (`_ = reason`); a single transition function (old status → new) is the right place for "only
  on change" side effects like the reset.
- SQLite `UPDATE … SET` reads old values, but a read-then-write in one transaction is clearer when
  the side effect touches another table.

**Ideas for later**

1. Breaker notice: include a "Resume" button in the desktop notification / notification center.
2. "Paused · failing" filter chip on the task list (subset of paused).
3. Auto-resume budget pauses at the budget reset (opt-in), since the reason is now known.

## 2026-10-24 (21:20): notification channels set up in the WebUI — add, test, switch off, remove

Category: **missing feature / "everything from the WebUI"** (Settings → Notifications, notify
core). The last rounds were pause reasons, the task form and list filters; this one closes a gap
the settings page itself pointed at: "添加渠道：`agentctl notify add`" — a command that didn't
even exist (only the raw `notify.add_channel` IPC call did).

**Done**

- Settings → Notifications → 通知渠道 has an "添加渠道" button. The dialog starts with a 3×2 card
  picker (飞书 / 钉钉 / 企业微信 / Telegram / 邮件 / Webhook; native radios, so arrow keys work)
  and shows only that kind's fields, with a one-line "where to get it" hint per kind.
- Auto-fill: pasting a robot URL picks the kind from its host (open.feishu.cn / larksuite,
  oapi.dingtalk.com, qyapi.weixin.qq.com) and says "已识别为钉钉机器人". The name follows the kind
  ("钉钉", then "钉钉 2" if taken) until you type your own. For email, the sender address fills
  SMTP server, port, user name and recipient (same lookup as the email plugin, typed fields are
  never overwritten) and says when the provider wants an app password / 授权码.
- "发送测试" sends what is in the form **before saving** (and, when editing, with the saved URL /
  secret if those fields are left blank). The result shows inline under the form, not as a toast.
  Each saved channel also has a test icon, edit, delete (in-app confirm, says per-task rules go
  too) and an on/off switch; the card repaints in place, no page reload.
- "发送哪些通知": six groups instead of raw event names — failed or didn't finish, needs my
  confirmation, budget alerts, paused after failures, run succeeded (only tasks with success
  notices on), system (update, rollback, disk low, plugin messages); each has a tooltip. Default:
  all but "run succeeded". Stored as one all-task rule per event, so routing, quiet hours and the
  digest work as before; per-task rules are kept on edit. A channel made with a `*` rule shows
  "全部通知" and says saving narrows it to the ticked groups.
- Secrets: robot URLs carry the access token, so URLs saved from the WebUI now go to the secret
  store (`notify.<id>.url`) instead of `config_json`, like the bot token / SMTP password / signing
  secret. The page only gets the host back (tooltip); edit fields say "已保存，留空则不修改".
  Removing a channel deletes both secrets. Unknown config keys are dropped server-side.
- Fixes found on the way:
  - DingTalk and Feishu answer HTTP 200 when they refuse a message (keyword missing, bad
    signature, bad token). That counted as delivered. Robot replies are now checked
    (`errcode` / `code` / `StatusCode` / Telegram `ok`), so tests and real notices report e.g.
    "code 19001: … access token invalid".
  - Email on port 465 (what QQ / 163 / Gmail list) never worked: `smtp.SendMail` only speaks
    STARTTLS. 465 now uses implicit TLS (TLS 1.2+); "Name <me@x>" senders and `;`-separated
    recipients work.
  - DingTalk "加签" and Feishu "签名校验" bots are supported (optional signing secret).
- Errors come back as stable codes (`notify: url_bad`, …) and are shown in the UI language.
- Same on macOS / Windows / Linux, desktop window and browser: no paths, no modifier keys, no
  `:has()` (selected card is a class, for older WebKitGTK). 1024×655: the dialog scrolls inside,
  header and "发送测试 / 取消 / 保存" stay visible; zh-CN and en checked.
- Shots (demo data only): `/workspace/tidebot-shots/settings-notify-channels-zh-CN-1024x655.png`,
  `settings-notify-add-zh-CN-1024x655.png`, `settings-notify-del-zh-CN-1024x655.png` (first two also `-en`).
- Tests: `TestChannelSaveSummaryTest` (validation codes, URL and secrets kept out of the
  database, groups → rules, per-task rules survive edits, blank fields keep stored values, test
  before saving, robot refusals, DingTalk / Feishu signing, enable switch, legacy `*` channels,
  remove clears secrets), `TestSplitAddrs`, `TestNotifyChannelsFromWebUI` (through `CallExt`:
  overview never carries the token, a failed run reaches the channel, off stops it),
  `TestNotifyChannelsUI` (wiring, in-app confirm, i18n for every code / kind / group).

**Inspiration**

- louislam/uptime-kuma `src/components/NotificationDialog.vue`: one dialog for every provider,
  the default name follows the type until edited (`getUniqueDefaultName` adds a number when the
  name is taken), and the Test button sends the unsaved form (`server/server.js`
  `testNotification`). `server/notification-providers/dingding.js` signs with
  `timestamp + "\n" + secret` and treats any `errmsg` other than "ok" as a failure — that's what
  showed our 200-but-refused gap. Ideas only, no code copied.

**Learned**

- Chat robots (DingTalk, WeCom, Feishu) report most failures in the JSON body with HTTP 200; a
  status-code check alone says "sent" for a message nobody saw.
- Go's `net/smtp.SendMail` has no implicit-TLS mode; port 465 needs `tls.Dial` + `smtp.NewClient`.

**Ideas for later**

1. Per-task channel choice in the task form ("send this task's failures to 运维群"), using the
   per-task rules that already exist.
2. Show the last delivery result per channel (time, ok / error) from the `notifications` table,
   in the row tooltip.
3. Reuse a configured WeCom / DingTalk / email plugin as a channel with one click instead of
   pasting the URL twice.

## 2026-10-25 (00:20): skill page — browse a version's files, not only their diff

Category: **skills / missing feature** (skill detail page). The last rounds were all tasks,
runs, notifications and settings; this one goes back to the skill library. Until now the only
way to read what a skill actually contains was to download the .zip, or to compare two
versions and read the diff — a skill with one version showed nothing at all. The
`/api/skills/<id>/files` list existed but nothing used it (idea 4 of the 10-22 20:30 entry).

**Done**

- The skill page's main card has two tabs: 版本对比 (the diff, as before) and 文件. 文件 shows
  the chosen version's files as a tree (folders first, collapsible, sizes in the tooltip) and
  the selected file read-only with line numbers, in a box that scrolls inside itself (fits
  1024×655; the tree and the file scroll separately).
- Auto-pick: opens SKILL.md (or the shallowest `*/SKILL.md`, else the first file); switching
  versions keeps the same file when it exists there. Each row in 版本树 has a folder icon that
  opens that version's files directly.
- File header: path, size (lines and line-ending kind — LF / CRLF (Windows) / mixed — in the
  tooltip), copy button. Binary files and files over 256 KB show a short note and the version
  download instead of garbage; empty files say so.
- The address keeps the tab, version and file (`?tab=files&v=…&f=…`), so reload, back/forward
  and a pasted link open the same view; rollback / promote reloads stay on the files tab.
- Keyboard: ←/→ switch tabs; in the tree ↑/↓/Home/End move, → opens a folder, ← closes it or
  jumps to its folder, Enter opens a file.
- No flicker: switching tabs only toggles panes; opening a file keeps the previous one on screen
  (dimmed) until the new one arrives; answers for a file that is no longer selected are
  dropped; recently opened files (≤ 24) are kept in memory since versions never change.
- New endpoint `GET /api/skills/<id>/file?v=<version>&path=<file>`: the path must be a key of
  that version's own file list (no `..`, absolute or made-up paths — 404), the version must
  belong to the skill (400), GET only. Text comes back as stored (CRLF kept) and is escaped by
  the page; no HTTP caching, so nothing lingers in the browser cache after sign-out.
- Same on macOS / Windows / Linux, desktop window and browser: paths are the stored `/` form,
  monospace stack already covers Menlo / Consolas / Liberation Mono, no modifier keys involved.
- Shots (demo data only): `/workspace/tidebot-shots/skill-files-zh-CN-1024x655.png`,
  `skill-files-binary-zh-CN-1024x655.png`, `skill-files-en-1024x655.png`.
- Tests: `TestSkillFileView` (CRLF / LF text, line counts, binary, oversized, traversal and
  unknown paths, foreign version / skill, method), `TestViewSkillFileEOL`,
  `TestSkillFileBrowserUI` (tabs, endpoint wiring, escaping, address state, i18n).

**Inspiration**

- siteboon/claudecodeui `src/modules/code-editor/hooks/useCodeEditorDocument.ts`: a load
  counter (`loadGenerationRef`) so a slow read for a file you already left never lands on the
  one you opened next, and CRLF normalised for display; `CodeEditorBinaryFile.tsx`: binary files
  get a placeholder instead of being decoded; `src/modules/file-tree/hooks/useExpandedDirectories.ts`
  for per-folder open state. Ideas only, no code copied.

**Learned**

- The import keeps files byte for byte, so a skill made on Windows really carries CRLF; showing
  that in the tooltip explains "why does the diff mark every line" without cluttering the view.
- A gutter `<pre>` next to a `white-space: pre` text `<pre>` keeps line numbers aligned with no
  per-line DOM, which is plenty for files up to the 256 KB limit.

**Ideas for later**

1. Download a single file from the viewer (attachment, `nosniff`), handy for scripts.
2. Search inside the open file (Ctrl/⌘+F inside the box, n / N to jump) and a "find in all files".
3. Render SKILL.md as formatted Markdown with a "源码 / 预览" toggle.
4. Mark files changed since the previous version in the tree (dot), and jump from a tree file to
   its diff.

## 2026-10-25 (03:20): runs don't start on an almost full disk — skipped with the reason

Category: **logic / correctness + resource usage** (runner, Settings › Data › Storage). The last
rounds were features and list UX (skill files, notification channels, pause reasons, task form);
this one picks up idea 2 of the 10-21 16:00 low-disk entry. The low-disk warning only said
"clean up soon"; a run started with a few MB left still launched Claude Code and then failed
half-way (cut-off log, SQLite write errors, partial artifacts), was retried, and after three of
those the breaker paused the task — which stayed paused after the disk was cleaned.

**Done**

- New runner hook `Options.StartCheck`, run for **every** run once it has its slot (queued or
  not), before `BeforeStart`. A "no" ends the run as skipped through the existing
  `finishSkipped` path: run row `skipped`, no start time, no cost, log line, slot passed on.
- `App.diskStartCheck`: measures the data volume fresh (one `statfs` / `GetDiskFreeSpaceEx`, not
  the 15-minute cache) and refuses under the minimum, with the message
  `skipped: disk full: <free bytes>/<minimum bytes>`. It refreshes the cached disk status (tray,
  storage card) and sends the `disk_low` notice if due (the watcher's daily throttle applies).
  A disk that can't be measured never blocks (same as before on unsupported platforms).
- Skipped for a full disk = not the task's fault: no retry, no breaker strike, no "run failed"
  notice. Once space is back, the next run starts normally — nothing to resume by hand.
- Settings › Data › Storage has a new row 最少保留空间 / Keep free at least: 不检查, 100 MB,
  200 MB, 500 MB (default), 1 GB. Saved through `storage.settings` (`min_free_mb`, 0..1024,
  validated server-side; other values rejected, a corrupt stored value falls back to 500).
  The ceiling is the low-disk warning's lowest threshold (1 GiB), so a blocked disk is always
  also "low" and the tray / bell already point at it.
- While blocked, the storage card shows a red notice ("磁盘只剩 312 MB，低于最少保留空间
  500 MB，新运行暂不启动……") instead of the yellow low-disk one; the rules (checked at each
  start, not a failure, no retry, no pause) are in its ⓘ tooltip.
- A run skipped this way explains itself in the viewer's language on the status pill tooltip and
  the run page ("未启动：数据所在磁盘只剩 X，低于最少保留空间 Y。在「设置 › 数据 › 存储空间」
  清理……").
- Same on macOS / Windows / Linux, desktop window and browser: the measurement is the existing
  cross-platform `internal/diskspace`; the UI is a plain `<select>` and text, no paths or
  modifier keys. 1024×655 checked in zh-CN and en (the row fits on one line in both).
- Shots (demo data, disk status faked in the browser): `/workspace/tidebot-shots/storage-min-free-zh-CN-1024x655.png`,
  `storage-min-free-en-1024x655.png`.
- Tests: `TestStartCheckSkipsUnqueuedRun` (runner: skipped row, BeforeStart not called, slot
  freed), `TestDiskFloorSkipsRuns` (4 scheduled runs skipped with the figures, no retry, no
  breaker, no failed event, one disk_low notice, cache refreshed; runs again once space is
  freed; 0 = off; unknown disk never blocks), `TestDiskFloorSetting` (default, 1 GB → blocked,
  bad values rejected, retention untouched, corrupt value falls back), `TestDiskFloorUI`
  (wiring, the page's pattern matches the stored message, i18n in both languages).

**Inspiration**

- Sonarr/Sonarr `src/NzbDrone.Core/MediaFiles/EpisodeImport/Specifications/FreeSpaceSpecification.cs`:
  a "minimum free space" setting checked right before each import, rejecting with a specific
  reason ("Not enough free space"), skippable by a setting, and accepting when the free space
  can't be determined (`freeSpace` has no value → accept). tidebot borrows the check-at-start,
  the explicit reason and the fail-open rule. Ideas only, no code copied.

**Learned**

- The runner already had a clean "turned away at the slot" path for budgets; a second hook
  (`StartCheck`, every run) was cleaner than making `BeforeStart` run twice for unqueued runs,
  which would have logged and notified budget breaches twice.
- Budget-skipped queued runs still count as a breaker failure in `runWithPolicy`; disk-full
  skips must not, or a cleaned-up disk leaves tasks paused.

**Ideas for later**

1. When a run is refused for a full disk, run the retention cleanup once (throttled, e.g.
   once per 30 min) and re-check before giving up; say "freed X" in the notice.
2. Group "skipped: disk full" runs in the bell ("3 runs skipped, disk almost full") instead of
   relying on the daily low-disk notice.
3. Desktop tray: show "运行已暂停启动（磁盘已满）" as its own problem line while blocked.
4. Also check the task's working folder volume when it lives on another disk.

## 2026-10-25 (06:20): j / k through list rows — open, tick, run without the mouse

Category: **UI interaction / keyboard** (tasks, runs, skills, home and task-detail lists). The
last rounds were features and backend (disk floor, skill files, channels, pause reasons); this
one picks up the keyboard line of `docs/ux-iteration-plan.md` §3 ("列表内 J/K 上下、Enter 打开"),
which was never done: the shortcut sheet had `↑ ↓ 在列表里上下移动`, but that only worked in the
command palette — on a list page you still had to reach for the mouse for every row.

**Done**

- On any page with clickable rows (`[data-href]`: task list, runs list, skills list, home
  "running now", task-detail recent runs), **j / k** move a highlighted row (tinted
  `--accent-50` plus a 3 px accent bar on the left, no layout shift), clamped at both ends,
  hidden rows skipped, scrolled into view only when needed, focus moved to the row
  (`aria-current`, `tabindex=-1` added and removed again).
- **Enter / o** open the row, **x** ticks its checkbox (task list → the batch bar shows up),
  **r** runs it now (task list), **Esc** drops the highlight, **/** jumps to the page's search
  box (task and run lists show a small `/` badge in the box, hidden while focused or filled).
- The row is remembered per page by its link, not its node: live repaints (runs list polls
  every 2 s, search, sort, chip counts) put the highlight back once per frame through one
  `MutationObserver`; coming back from a row (Back, or a click on the nav) shows the row you
  opened. A click on a row is remembered the same way.
- Enter / o / x / r only act on a row picked with j / k on this visit; a row remembered from a
  click is only highlighted, so `o` on a task page still opens its folder and a focused button
  or chip keeps its own Enter.
- Skills list rows are now clickable like tasks and runs (whole row opens the skill).
- Shortcut sheet: new lines for j / k, Enter / o, x / r and /; `↑ ↓` now says it is for the
  palette and menus. Short enough to fit one or two lines at 1024×655 in both languages.
- Same on macOS / Windows / Linux, desktop window and browser: plain letter keys, no ⌘ / Ctrl,
  ignored while typing, with a modifier held, or with a dialog / the palette open; no native
  dialogs.
- Shot (demo data): `/workspace/tidebot-shots/list-keyboard-cursor-zh-CN-1024x655.png`.
- Tests: `TestListKeyboardCursor` (wiring, CSS, i18n; under node with a small fake DOM:
  clamping, hidden rows, focus / scroll, x / r clicks, repaint keeps the row, Enter opens,
  remembered-but-not-picked row ignores o, focused button keeps Enter, Esc, /, click memory).

**Inspiration**

- miniflux/v2 `internal/ui/static/js/app.js`: `goToListItem(offset)` moves a `.current-item`
  class over the visible `.items .item`, focuses it and scrolls only when it is off screen;
  `keyboard_handler.js` + the `keyboardHandler.on("j" / "k" / "o" / "Enter" / "/")` table, with
  keys ignored in inputs. tidebot borrows the class-on-the-row model, visible-only rows, focus
  and "scroll only when needed", and keys the row by its link so repaints don't lose it. Ideas
  only, no code copied.

**Learned**

- A `tr` with `tabindex` picks up the global `[tabindex]:focus-visible` ring, which draws
  oddly on table rows; the cursor style turns it off and uses the left bar instead.
- A search input with no `min-width: 0` keeps its intrinsic width in a flex row and pushes a
  trailing badge out of a narrow box (runs toolbar at 1024 px in English).

**Ideas for later**

1. Shift+j / Shift+k to extend a selection range (tick several tasks), and `x` on the runs list
   once it has bulk actions.
2. Same cursor in the plugins and notification-channel lists (cards, not rows, today).
3. `g g` / `G` for first / last row (Miniflux has them), and j / k on the run-detail log lines.
4. Show the `/` badge on the skills list once it gets a search box.

## 2026-10-25 (09:20): runs going at the same time share what is left of a budget

Category: **logic / correctness (cost control)**. The last rounds were UI and keyboard (j / k,
skill files, channels) and the disk floor; this one picks up idea 1 of the 10-23 06:20 entry
("budget reservations"). Every run's cap was "what is left of today's budget", read from the
ledger when it was admitted. Two runs admitted together (cron at the same minute, a manual run
next to a scheduled one, max concurrency 2+) each got the **whole** remainder: with $0.30 left,
two runs could spend $0.60 between them, and the daily cap was overshot by one run per slot.

**Done**

- New `cost.ReserveRun` (+ `Hold`, `Held`, in `internal/cost/hold.go`): the last budget step
  before a run launches. Under one lock it reads every daily money budget the run counts
  against (global, its bucket, its task), subtracts what the runs already going **still hold**
  (their cap minus what they have spent so far — the live ledger already counts that part, so
  nothing is counted twice), lowers the run's cap to the room left and holds it until the run
  ends. Holds are in memory only (they die with the process, like the runs).
- Less than a cent left once the running runs are counted → the run is **skipped**, not failed:
  run row `skipped` with `skipped: budget blocked: global/ daily USD cap held by 2 running
  (3.1248+1.8600/5.0000)`, a `held` budget event with action "skip", no pause, no retry, no
  breaker strike, no "budget breached" notice. The next run after they end starts normally.
- A cap already reached at that moment is the normal breach (budget's own action), shared with
  the request-time check through `App.budgetBreach`.
- What a run spends moves from its hold to the ledger as it goes (`OnUsage` → `SetSpent`); the
  hold is released after the final ledger write, also for stopped, failed, skipped and quit runs.
  A hold from before midnight doesn't count against the new day.
- Subscription runs (no money cap) hold nothing; Anthropic's `--max-budget-usd` gets the lowered
  cap too.
- New runner hook `Options.AtStart`, run for **every** run last (after `StartCheck` and
  `BeforeStart`), so unqueued runs also get a visible skipped row instead of vanishing.
- Spend page: the budget row shows the held part as a light striped segment after the spent
  part and "+$1.35" next to the amount; the tooltip says how many runs hold how much. The
  "remaining" card is cap − spent − held, explained in its tooltip only when something is held.
- Run page / pill tooltip explain the held skip in the viewer's language (different text from a
  real budget stop: "任务不会被暂停"); spend events and the notification center translate the
  held reason; global events no longer start with an empty name ("：已达…" → "全局：已达…").
- Same on macOS / Windows / Linux, desktop and browser: pure Go + CSS gradient, no paths or keys.
- Shot (demo data, held figures faked in the browser since the demo provider is a subscription):
  `/workspace/tidebot-shots/budget-held-zh-CN-1024x655.png`.
- Tests: `TestReserveRunSharesRemainder` (second run gets only the rest, third held, spend moves
  from hold to ledger once, release gives it back, Summary shows held), `TestReserveRunScopesAndCurrency`
  (task / bucket only count their own holds, CNY caps, no cap holds nothing),
  `TestReserveRunBreachAndNewDay`, `TestReserveRunConcurrent` (20 goroutines never hold more
  than the cap), `TestAtStartRunsForEveryRun` (runner order and skip), `TestConcurrentRunsShareBudget`
  (app, metered provider: second run skipped with the reason, task active, no strike, no retry,
  no breach notice, runs again after the first one stops), `TestSubscriptionRunHoldsNothing`,
  `TestBudgetHeldUI` (Go and JS patterns match the core's text, i18n in both languages).

**Inspiration**

- BerriAI/litellm `litellm/proxy/hooks/parallel_request_limiter_v3.py`: `reserve_tpm_tokens`
  reserves the estimated tokens against every limited scope **before** the upstream call ("so
  concurrent requests cannot all observe 'under limit' before any of them increments the
  counter"), all-or-nothing; post-call reconciliation applies only the actual − reserved delta;
  `_refund_reserved_tokens` gives back a reservation; a `reservation_released` flag makes the
  first release win. tidebot borrows check-and-reserve as one step, reserve per scope,
  reconcile against actual spend and idempotent release. Ideas only, no code copied.

**Learned**

- The live ledger (10-22 12:00) made this cheap: a hold only needs to carry the *unspent* part,
  so a long run's hold shrinks on its own and the totals are never counted twice.
- `.progress` has `overflow: hidden`, so a CSS tooltip on the bar itself is clipped; the tooltip
  sits on the amount instead.

**Ideas for later**

1. Instead of skipping a held-off scheduled run, wait (bounded) for a running run to release
   its hold and start then.
2. Show "预留 $x" in the Home "running now" row and the run page's live cost while it runs.
3. Hold quota-based subscription runs against the provider's request / token window the same way.
4. Fix the budget-row selects wrapping under their labels at 1024 px (seen in the shot).

## 2026-10-25 (12:00): spend page budgets — one aligned row each, the cap edits in place

Category: **UI polish / interaction** (spend page, settings › budgets). The last rounds were
mostly features and backend (budget holds, j / k, disk floor, skill files, channels). This one
picks up idea 4 of 09:20: at 1024 px the budget card put "超出后" and "提醒阈值" on lines of
their own with the selects wrapping under them, so four budgets took the whole window. While
fixing it, a real bug turned up: saving a cap in Settings › Budgets sent no action / warn level,
and the server filled in the defaults, so **changing the global cap silently reset "on breach"
to "pause the task" and "warn at" to 80 %** (and a bucket cap wiped the bucket's token cap).

**Done**

- Budgets card is full width with one 48 px row per scope on a shared grid: scope · period, bar,
  used / cap (right-aligned, tabular numbers), "on breach" select, "warn at" select. Column heads
  replace the label next to every select; the breach explanation moved to the ⓘ tip; a "预算设置"
  link goes to Settings › Budgets. 5 budgets now take ~340 px (card included) instead of ~800 px. Task names that
  don't fit are cut with "…" and shown in full on hover.
- Budget events sit full width below, cells top-aligned, so the detail column no longer wraps
  into five lines.
- The cap is a button that reads as text: hover / focus draws a box around it without moving
  anything, tooltip "点击修改上限，填 0 取消上限". Click or Enter opens a small input in place
  (currency sign in front, grows with the text). Enter or leaving the field saves, Esc cancels,
  empty or unchanged puts the old value back. Accepts `5`, `2.50`, `12,5`, `$7.25`, `¥ 30`; a bad
  value turns the box red with a message and stays open (leaving it then just drops it). `0`
  asks first in the app's own dialog ("不再限制「辅助」的花费？" / "不设上限"). After saving, the page
  refreshes in place (scroll kept, no skeleton), focus returns to the cap, toast says the new cap.
- `/api/budgets` is now a partial update: any of `max_usd`, `max_tokens`, `action`, `warn_at_pct`
  left out keeps its current value (new budgets still get pause / 80 %). Also validates
  `max_usd` 0..1 000 000 (rounded to 4 decimals), `max_tokens` 0..10¹², period `day` / `run`.
  The spend page and Settings send only the field that changed. Parameterized SQL as before.
- English action labels shortened ("Block, pause task" / "Block run only") so they fit the 160 px
  select; zh-CN unchanged.
- Under 800 px each row folds into three lines (name + amount, bar, the two selects).
- Same on macOS / Windows / Linux, desktop window and browser: plain CSS grid (`display:
  contents` rows, no `:has()` for older WebKitGTK), the outline uses `::before` so the
  `[data-tip]::after` tooltip still works, no modifier keys, no native dialogs. 1024×655 checked
  in zh-CN and en: no cell overflows, page scrollWidth 1024.
- Shots (demo data, spend figures faked in the browser since the demo provider is a
  subscription): `/workspace/tidebot-shots/budget-rows-cap-edit-zh-CN-1024x655.png`,
  `budget-rows-cap-editing-zh-CN-1024x655.png`, `budget-rows-cap-edit-en-1024x655.png`.
- Tests: `TestBudgetPartialUpdate` (cap change keeps action / warn / token cap, token cap off,
  warn change keeps caps, 0 turns the cap off, new bucket gets defaults and 4-decimal rounding,
  7 bad requests rejected without touching the budget), `TestBudgetRowsUI` (markup, in-app
  confirm, only the changed field posted from both pages, CSS, i18n in both languages, label
  length; `parseCap` under node: 14 inputs).

**Inspiration**

- n8n-io/n8n `packages/frontend/@n8n/design-system/src/components/N8nInlineTextEdit/InlineTextEdit.vue`:
  the preview text gets a box drawn by a pseudo-element on hover / focus so nothing shifts, the
  input width follows a hidden measuring span between a min and max, `submit-mode="both"`
  (Enter and blur submit), cancel restores the model value, an empty value is not submitted.
  tidebot borrows the no-shift outline, grow-with-text width (via `size`), Enter / blur / Esc
  and "empty reverts". Ideas only, no code copied.

**Learned**

- A form POST that sends "all fields" from a page that only shows some of them is how the
  settings page reset the breach action: partial updates on the server are the safer default.
- The shared tooltip is `[data-tip]::after`; any decoration on an element with `data-tip` has
  to use `::before`, or the tooltip text renders on top of it.
- Grid rows with `display: contents` can't take `order` per row on small screens; folding them
  means switching the row back to its own grid.

**Ideas for later**

1. Add a budget for any task from the spend page (a "+" row with a task picker) instead of
   only from the task form.
2. Edit the global token cap the same way (it is only in Settings today).
3. Undo in the toast after removing a cap (8 s, puts the old cap back).
4. Same inline edit for the per-run cap and timeout on the task page.

## 2026-10-25 (15:20): notification channels show how their last send went

Category: **correctness / observability** (Settings › Notifications, notify core). The last
rounds were budget holds (logic) and the budget rows (UI). Idea 2 of 10-24 21:20: once a channel
was saved, nothing in the WebUI said whether notices still arrived. A DingTalk robot that
started refusing (keyword check, IP allow-list, rotated token) failed silently until someone
noticed missing alerts.

**Done**

- Each channel row has a status cell between the name and the buttons: green dot + "已送达 · 2
  小时前", red "发送失败 · 1 分钟前" / "连续失败 3 次 · …", hollow "未发送过". The relative time
  ticks with the shared `[data-ago]` ticker. Details only in the tooltip (anchored right, also on
  keyboard focus): local time, time taken, the cleaned error, the last success or "还没有成功送达过".
- Core: migration `012_notify_delivery.sql` adds `last_at / last_ok / last_error / last_ms /
  last_ok_at / fail_streak` to `notify_channels`. `Service.Send` (dispatch, digest, legacy
  `notify.test`) records every send; `Test` records only when the form equals the saved setup
  (the list's test button), so trying unsaved values never colours the row. Saving a new
  address / secret / config forgets the old result; rename or regroup keeps it.
- Errors are stored cleaned: URLs reduced to their host (robot URLs carry access tokens,
  `user:pass@` dropped), Telegram-style bot tokens masked, whitespace folded, 200 runes max.
- The list's test button refreshes the row in place (no remount flash) and keeps focus.
- Same on macOS / Windows / Linux, desktop window and browser: plain CSS, no paths, no
  modifier keys, no native dialogs; times in the WebUI's time zone. zh-CN and en for every string;
  1024×655 checked in both languages (scrollWidth 1024).
- Shot (demo data, local fake robot): `/workspace/tidebot-shots/2026-10-25-notify-last-delivery.png`.
- Tests: `TestChannelLastDelivery` (ok, two refusals → streak 2 with the last success kept,
  unsaved form test ignored, saved test clears the streak, rename keeps / new URL resets, no
  token stored), `TestCleanErr` (Telegram path token, DingTalk query token, `user:pass@`, bare bot
  token, whitespace, length cut), `TestNotifyLastDeliveryUI` (markup, tooltip, in-place refresh,
  CSS, i18n in both languages, label length).

**Inspiration**

- healthchecks/healthchecks `hc/api/models.py` (`Channel.notify`: every send, test sends too,
  updates `last_notify`, `last_notify_duration` and `last_error` on the channel row) and
  `templates/front/channels.html` ("Failed, 2 hours ago" in red with the error in a tooltip,
  "Delivered, …", "Never"). tidebot borrows the per-channel last result, the duration and the
  short-state-plus-tooltip layout, and adds the failure streak and last success. Ideas only, no
  code copied.

**Learned**

- `postJSON` already never echoed the URL, but SMTP / `net` errors can; cleaning at the one
  place that stores errors is cheaper than auditing every transport.
- A test of edited form values must not change the saved row's state, or "test before save"
  would paint a broken channel green.

**Ideas for later**

1. After N failures in a row (e.g. 5), raise one in-app notice "「钉钉 · 运维群」连续 5 次发送失败"
   (bell + desktop), never through the failing channel itself.
2. Show a red dot on Settings › Notifications in the settings nav while a channel is failing.
3. A small per-channel history (last 10 sends) in the edit dialog, from the `notifications` table.
4. Healthchecks disables a channel on a permanent error (e.g. WeCom "invalid webhook key");
   tidebot could offer "停用此渠道" in the tooltip instead of doing it silently.

## 2026-10-25 (20:00): unplugged laptop — scheduled runs that can wait, wait for power

Category: **cross-platform behavior + resource usage** (core runner gate, Settings › General,
task form). The last rounds were notification status (correctness), budget rows (UI) and budget
holds (logic). final-plan §12 promised "电源感知": on battery or low battery only urgent tasks
run. `policy.AllowedOnBattery` existed but nothing called it and nothing read the battery, so a
MacBook on the train started every 30-minute Claude Code session (a CPU core busy for minutes)
just like on the desk.

**Done**

- New `internal/power`: one reading = known / has battery / on battery / percent / OS power
  saver. macOS: `/usr/bin/pmset -g batt` (full path: PATH is minimal when started from Finder),
  plus `pmset -g` for Low Power Mode (`lowpowermode 1` up to 13, `powermode 1` later) only while
  unplugged; Windows: `GetSystemPowerStatus` via `x/sys/windows` (no cgo; `SystemStatusFlag` =
  battery saver); Linux: `/sys/class/power_supply` (Mains / USB-C online, system battery
  `capacity` / `status`, device batteries like mice ignored) and `platform_profile = low-power`.
  Unknown (containers, BSD, read errors) never holds anything back. Parsers are plain functions
  tested on every OS (CRLF too).
- Rule: task priority urgent / normal / background. Settings › General › Power, mode
  「电量低时」(default): background waits whenever on battery, normal waits at ≤ 20 % or with
  the power saver on; 「用电池时」: everything but urgent waits on battery; 「不限制」: off.
  Only scheduled runs (cron + their retries) are held; Run now, buttons, webhooks, plugin
  triggers and `agentctl tasks run` always start (that RPC used the "cron" trigger; it now says
  "manual", like the WebUI's Run now).
- A held run ends as skipped with `skipped: power saving: <battery|low|saver> <pct>` (no
  retry, no breaker strike, no "failed" notice), explained in the runs list / run page in the
  viewer's language. The task is remembered; a watcher goroutine starts only then, reads the
  power once a minute and stops when nothing waits (zero polling otherwise). Power back (or a
  looser mode chosen) → each waiting task runs once, unless its missed-runs policy is "skip"
  or its catch-up window has passed — the same rules as a missed schedule.
- Readings are cached 15 s so a 09:00 burst of tasks spawns pmset once.
- Settings › General › Power card: mode select (saved on change, saved mark), the reading as
  a pill in the card head (用电池 · 18 %, warn colour when low; 接电源 / 无电池 / 无法读取), the
  rules in the row text, details in the pill tooltip; "N 个任务在等电源" notice when any wait.
- Task form › 失败与补跑: retries / missed runs / window now share one row of three, the new
  priority select ("紧急 · 用电池也照常运行" / "普通 · 电量低时等待" / "后台 · 等接上电源再跑")
  sits next to "notify on success", so the block is no taller. The folded summary adds 紧急 /
  仅接电源时运行. An older page that sends no priority keeps the task's.
- Same on macOS / Windows / Linux, desktop window and browser: plain CSS, no paths in the UI,
  no shortcuts, no native dialogs; zh-CN and en; 1024×655 checked in both (scrollWidth 1024; the
  en select fits on the row after shortening "On low battery").
- Shots (demo data, power reading faked in the browser since the box has no battery):
  `/workspace/tidebot-shots/2026-10-25-power-saving.png`, `2026-10-25-power-saving-en.png`,
  `2026-10-25-power-saving-taskform.png`.
- Tests: `TestParsePmsetBatt`, `TestParsePmsetLowPower`, `TestReadSysfs` (unplugged with a
  mouse battery, plugged, USB-C charger, server, no mains entry, missing root),
  `TestFromWindows`, `TestPowerHold` (13 mode × priority × reading cases, runs on Windows too),
  `TestPowerSavingHoldsScheduledRuns` (4 held runs without strike or failed event, manual and
  urgent run, background vs normal at 80 %, catch-up once on power, "skip" and an expired
  window not caught up, watcher stops), `TestPowerSettings` (default, webhook not held, retry
  held in battery mode, turning it off releases at once, bad / corrupt values),
  `TestTaskFormPriority`, `TestPowerUI` (markup, wiring, runErr pattern against the core
  message, i18n both languages, label length). `newTestApp` pins the reading to "unknown" so
  other tests don't depend on the CI machine's battery.

**Inspiration**

- duplicati/duplicati `Duplicati/Library/Utility/Power/PowerSupply.cs`,
  `LinuxPowerSupplyState.cs` (Mains online → AC, no Mains at all → AC, all Mains offline →
  battery), `MacOSPowerSupplyState.cs` (`pmset -g batt` "'AC Power'" / "'Battery Power'", ioreg
  fallback), `WindowsPowerSupplyState.cs` (WMI `Win32_Battery`), and `Library/Main/Options.cs`
  `disable-on-battery` (only scheduled backups skipped, manual ones run, unknown = run).
  tidebot borrows the per-OS sources, "unknown never blocks" and "scheduled only"; it reads
  Windows through `GetSystemPowerStatus` instead of WMI (no COM, also gives battery saver), and
  adds the battery percentage / OS power saver tier, per-task priorities and the catch-up when
  power is back. Ideas only, no code copied.

**Learned**

- `agentctl tasks run` was recorded as a "cron" run; any rule keyed on the trigger (this one,
  `taskStillRunnable`) treated a hand-started run as scheduled.
- macOS 14 renamed `lowpowermode` to `powermode` (1 = low, 2 = high on some MacBook Pros);
  matching only "1" keeps High Power Mode from counting as a saver.
- Linux lists Bluetooth mice and headsets under `power_supply` as `type=Battery` with
  `scope=Device`; without that filter a desktop with a mouse looked like a laptop.

**Ideas for later**

1. Tray: a problem-area line "3 个任务在等电源" with "现在就跑" (one click releases them).
2. Don't start new runs right before sleep (macOS `IOPMAssertion` / Windows
   `PowerRegisterSuspendResumeNotification`), the other half of §12's "即将睡眠时不启动新运行".
3. Show the task priority as a small icon on the task list (bolt = urgent, leaf = background).
4. Let the low-battery threshold be chosen (10 / 20 / 30 %) next to the mode.

## 2026-10-26 (00:00): tasks move between computers — export to a JSON file, import with a preview

Category: **feature** (Tasks page, new API). The last rounds were power saving (cross-platform /
resource), notification delivery state (correctness) and budget rows (UI). A user with tidebot
on a Mac and on a Linux server had to retype every task (instruction, schedule, retries,
budget…) on the second machine; there was also no way to keep tasks outside the database.

**Done**

- `GET /api/tasks/export[?ids=…]` → `tidebot-tasks-YYYYMMDD.json` (date in the WebUI's time
  zone): `{kind: "tidebot.tasks", version: 1, exported_at, app, tasks: […]}`; each task keeps
  name, goal (only when it differs from the instruction), instruction, requirement texts,
  schedule, on/off, timeout, daily budget, per-run cap, model access *by name*, skill by id +
  name, allowed tools and run policy (retries, catch-up, success notice, priority).
  Never exported: working folder (a local path and personal; paths differ between OSes), task
  ids, run history, trigger / webhook tokens, notification channels, keys.
- `POST /api/tasks/import {file, apply, pick, enable}`: `apply=false` only checks and writes
  nothing; each row says the name it gets here and notes — `renamed` (a live task has the
  name; numbered "名 2" like Duplicate, also between rows of the same file),
  `provider_missing` (falls back to the default access), `skill_missing` (matched by id, then
  by name; else left unbound) — or the reason it can't be imported (same validation as the
  task form). `apply=true` creates the ticked rows; imported tasks are **paused** unless
  "turn schedules on as in the file" is ticked. A row that fails half way is archived, not
  left half made. File ≤ 4 MB, ≤ 200 tasks; a file from a newer format version is refused.
- Tasks page: Import / Export in the page head (export disabled with no tasks), Export in the
  batch bar for the ticked rows. Import dialog: drop zone or file picker (`.json`), pasting
  the file's text also works (remote desktop / SSH sessions); preview list with a checkbox per
  row, notes as small amber tags with the detail in the tooltip, the file's app version and
  export time in the tooltip of the count line; footer "导入 N 个任务" follows the ticks.
  Downloads go through the existing `downloadFile` (native Save dialog in the desktop app).
- Same on macOS / Windows / Linux, desktop window and browser: no paths in the file, BOM and
  CRLF tolerated on read, no shortcuts, no native dialogs; zh-CN and en; 1024×655 checked in
  both (scrollWidth 1024, footer button bottom at 595 px, the list scrolls inside 280 px).
- Shots: `/workspace/tidebot-shots/2026-10-26-task-import.png`, `…-task-import-en.png`,
  `…-task-export.png`, `…-task-export-en.png`.
- Tests: `TestTaskExportImport` (no folder / id leaks, all vs. picked export, unknown id 404,
  preview writes nothing, numbering across the DB and the file, missing provider / skill,
  invalid cron row, untitled row named from the first line, apply keeps constraints with new
  ids, tools, timeout, skill, policy, budget, paused by default, `enable` keeps on/off, bad
  files 400, CSRF 403), `TestNumberedName`, `TestTaskTransferUI`.

**Inspiration**

- n8n-io/n8n `packages/cli/src/commands/import/workflow.ts`: imported workflows are deactivated
  unless `--activeState=fromJson` is given → tidebot imports paused, with an opt-in checkbox.
- langgenius/dify `api/services/app_dsl_service.py`: the DSL carries `kind` + `version`
  (`check_version_compatibility`), secrets are left out of exports unless asked
  (`include_secret=False`), and `check_dependencies` reports plugins missing on the target
  ("leaked dependencies") → tidebot's `kind`/`version` header, no secrets or local paths at
  all, and the per-row `provider_missing` / `skill_missing` notes. Ideas only, no code copied.

**Learned**

- A task's skill binding stores only the id; ids differ per machine, so the export adds the
  skill name and the import matches by id first, then by name.
- Re-using `validateTaskForm` for each row kept import rules identical to the form (cron,
  limits, provider, skill), so the preview can't promise what the create would refuse.

**Ideas for later**

1. Bundle the bound skills into the export (a .zip with the JSON and each skill version) so a
   task with a skill moves in one file.
2. "Replace existing task with the same name" as an import mode (new version instead of a
   numbered copy), like Dify's overwrite import.
3. `agentctl tasks export / import` using the same format, for scripted setups.
4. Command palette entries "导出全部任务" / "导入任务".

## 2026-10-26 (04:20): same scrollbar, fonts and native controls on macOS / Windows / Linux

Category: **cross-platform / UI polish** (styles only). The last rounds were all features
(task export/import, power, notification state, budgets). Earlier layout checks ran in headless
Chrome, which hides scrollbars, so one thing was never seen: on Windows (WebView2 / Edge /
Chrome) and Linux (WebKitGTK, Chrome) the page scrollbar is a 15–17 px grey bar that comes and
goes with the page length. Measured at 1024×655 with real scrollbars: the content was 1024 px
wide on Tasks, Skills and Settings › Providers and 1009 px on Home, Runs, Plugins, Spend — every
switch between them moved the whole page 15 px sideways, the "跳动" we promised away.

**Done**

- One thin sand scrollbar everywhere: 8 px lane, transparent track, `--border-strong`-coloured
  pill thumb (2 px inset), darker on hover; `::-webkit-scrollbar` covers WKWebView / Safari,
  WebView2 / Chrome and WebKitGTK, `scrollbar-width: thin` + `scrollbar-color` only inside
  `@supports not selector(::-webkit-scrollbar)` (Firefox), because Chromium 121+ ignores the
  webkit rules on any element that has the standard properties.
- `html { overflow-y: scroll }`: the page always keeps its 8 px lane, so the content is 1016 px
  wide on every page in both languages (was 1024 / 1009), no horizontal overflow anywhere
  (checked Home, Tasks, Runs, Skills, Plugins, Spend, Settings, Providers, Budgets; zh-CN + en);
  the new-task dialog still fits (bottom 639, Create button at 614 of 655).
- `overscroll-behavior: contain` on dialogs, drawers, popovers, the command palette, the
  notification centre and the file / task lists inside dialogs: wheeling past the end of the
  palette list used to scroll the page behind by 521 px, now 0. The log and the amendment
  thread keep handing the wheel on to the page.
- `:root { color-scheme: light; accent-color: var(--accent) }`: native selects, date pickers
  and scrollbars stay light under a dark GTK / Windows theme, and checkboxes / radios are the
  tidebot blue instead of the GTK theme's orange or green.
- Font stacks: the English UI now has each OS's CJK face (PingFang SC / Hiragino, Microsoft
  YaHei UI, Noto Sans CJK SC / Source Han Sans / WenQuanYi) so a Chinese task name isn't drawn in
  a random fallback on Linux; colour emoji faces after `sans-serif` (digits never come from
  them); mono adds Cascadia Mono (Windows 11), DejaVu Sans Mono / Noto Sans Mono (Linux) and a
  CJK fallback for Chinese in logs.
- Shots (real scrollbars, `--hide-scrollbars` off): `/workspace/tidebot-shots/2026-10-26-scrollbars.png`,
  `…-scrollbars-en.png`, `…-scrollbars-run.png`, `…-scrollbars-run-en.png`, `…-scrollbars-modal.png`.
  flicker-check: same as before the change (CLS ≤ 0.002 on the settings tabs).
- Test: `TestCrossPlatformCSS` (webkit scrollbar rules, the Firefox properties only inside the
  `@supports` block and no `scrollbar-gutter`, the page lane not taken away by an html / body
  rule, color-scheme + accent-color, the overscroll list and that the log isn't in it, CJK +
  emoji faces in both UI stacks with emoji after the generic, the mono stack per OS ending in
  `monospace`, every `font-family` with a generic fallback, balanced braces).

**Inspiration**

- farion1231/cc-switch `src/index.css`: thin always-visible `::-webkit-scrollbar` with a
  padding-box thumb, the note that setting `scrollbar-width` / `scrollbar-color` makes WebView2
  ignore the webkit rules, and `.scroll-stable` using `overflow-y: scroll` instead of
  `scrollbar-gutter: stable` because WKWebView reserves no gutter for a styled scrollbar.
- CherryHQ/cherry-studio `src/renderer/assets/styles/scrollbar.css` (scrollbar colours as
  variables, transparent track / corner) and `src/renderer/assets/styles/font.css` (separate
  Windows stack with Microsoft YaHei UI, Cascadia Code for code, emoji faces at the end).
- open-webui/open-webui `src/app.css`: transparent `::-webkit-resizer` / scrollbar corner so
  textareas don't show a grey square. Ideas only, no code copied.

**Learned**

- Headless Chrome (Playwright adds `--hide-scrollbars`) lays pages out at the full 1024 px, so
  every earlier "fits 1024×655" check was 15 px more generous than a real Windows window.
  Screenshot scripts should launch with `ignore_default_args=["--hide-scrollbars"]`.
- The palette list leaked its wheel to the page only after reaching its end, which is exactly
  when a user keeps scrolling; `overscroll-behavior` fixes it without locking the body (locking
  would drop the scrollbar lane and shift the page again).

**Ideas for later**

1. Make `scripts/flicker-check.py` launch with real scrollbars and also report the content
   width per page, so a width jump fails the check.
2. The flicker check still sees ~60 skeleton frames on a skill detail page (also before this
   change): prefetch the skill on hover of its row, like the task rows.
3. Hide the thumb until the pointer is over a pane (Cherry Studio's `showOnHover`) for the
   small inner lists, keeping the page bar always visible.
4. Lock the page behind an open dialog without losing the lane (`overflow: hidden` +
   `padding-right: 8px` on html while `.modal-bg` is present).

## 2026-10-26 (08:40): open pages before the click — intent prefetch, read-only RPCs keep the page cache

Category: **performance (browser + server over a network)**. The last rounds were
cross-platform styles, task export/import and power; this one picks up idea 2 from 04:20
(skill detail loads late) and makes it general. On the same machine every request is ~1 ms so
nothing showed, but the server version is used over LAN / the internet, where each detail
page waited one round trip after the click, and the Plugins and skill pages emptied the whole
page cache because their read-only RPCs went out as POST and every POST counted as a write.

**Done**

- Intent prefetch: resting the pointer on an internal link or `[data-href]` row for 60 ms
  (mousemove restarts the clock, so sweeping across a list loads nothing), pressing it
  (`pointerdown` / `touchstart`, before the click lands), tabbing to it (`focusin`) or picking
  the row with j / k loads that page's first requests into the page cache. Covered: Home, Tasks,
  task detail (each tab, same paths as the render via `taskDetailPaths`), run detail, Skills and
  skill detail (including its three read RPCs). Addresses with filters (`?…`) are left out.
- The render takes a prefetched answer younger than 10 s as is (no second request); older ones
  are served and revalidated like any cached page. A 4xx refusal (e.g. "no canary to compare")
  is kept for the same 10 s so the page doesn't ask again; 5xx / network errors are dropped.
- Guards: only when signed in, tab visible, not the current page, not on Save-Data, at most 6
  in flight, never inside a dialog; keys the cache already holds (≤ 5 min) are skipped; a
  write while a prefetch is in flight (cache generation moved) discards its answer; a 401 from
  a prefetch doesn't open the sign-in screen (`quiet`).
- Read-only RPCs (`dashboard`, `plugins.list/catalog/get/config_get`, `triggers.list`,
  `backup(s).list`, `notify.overview`, `pricing.get`, `pricing.catalog.get`, `storage.get`,
  `power.get`, `network.get`, `skills.proposals/compare`, plus `skills.optimize_settings`
  without `mode` via `rpcRead`) no longer clear the page cache and are cached/deduped like GETs.
- Measured (Chrome, DevTools latency emulation, 1024×655): click → content with 150 ms latency
  task 204 → 94 ms, skill 195 → 65 ms, run 192 → 75 ms; with 400 ms latency ~800 → 70–150 ms
  (no skeleton). Back to Tasks after Plugins and a skill page at 400 ms: 795 → 20 ms.
  flicker-check unchanged (only the known skill-detail inner skeleton). No visual change, so no
  screenshot. Same code path on macOS / Windows / Linux, desktop window and browser (DOM events
  only, no shortcuts, no native dialogs, no new strings).
- Tests: `TestIntentPrefetch` (route → requests table incl. tab and encoded ids, skipped
  routes, every guard, render uses the prefetch without a request, stale prefetch revalidated,
  4xx kept / 5xx not, write race discards, read RPCs keep and share the cache, write RPCs drop
  it, in-flight cap released, no re-render from a prefetch); `TestListKeyboardCursor` checks j
  prefetches the picked row.

**Inspiration**

- sveltejs/kit `packages/kit/src/runtime/client/client.js` (`setup_preload`): `mouseover` arms a
  `mousemove` "pointer comes to rest" timer (20 ms), `mousedown` / `touchstart` preload at tap
  priority, no preload for the current URL, nothing when `navigator.connection.saveData`.
- open-webui/open-webui `src/app.html`: `<body data-sveltekit-preload-data="hover">` — the whole
  app opts into hover preloading. Ideas only, no code copied.

**Learned**

- Playwright's sync `page.route` with `time.sleep` serialises every request; use CDP
  `Network.emulateNetworkConditions` to add latency per request instead.
- The prefetch must not refresh keys the page cache already serves: the render returns the
  cached copy at once and relies on its own revalidation to repaint; a prefetch landing in
  between would update the cache silently and the page would stay stale.

**Ideas for later**

1. Prefetch the runs list too (needs the same URL builder `renderRuns` uses for its filters).
2. Server side: mark read-only RPCs in the registry and let the UI fetch the list, instead of a
   hand-kept `RPC_READS` array.
3. Viewport prefetch for the first few rows of Home's running list (SvelteKit's `viewport`
   priority), only on fast connections.

## 2026-10-26 (12:00): pause every schedule at once — for an hour, until tomorrow 9:00 or until resumed

Category: **feature / "everything from the WebUI" + cross-platform parity** (core scheduler,
Home, sidebar, command palette, desktop tray). The last rounds were performance (intent
prefetch), cross-platform styles and task export / import. "Pause all schedules" existed only
as a checkbox in the desktop tray: the server version (agentd, browser) had no way to do it at
all, the WebUI never showed that the tray had paused everything (Home kept listing "next 24
hours" runs that would not happen), and the pause had no end — easy to forget after a holiday.

**Done**

- Core: `scheduler.PauseUntil(on, until)` (zero = until resumed by hand); a timed pause ends
  by itself on the next tick and calls `OnAutoResume` once; `PauseState(now)` treats a pause past
  its end as over even before the tick clears it. Pause state behind a mutex (was an atomic flag).
- `internal/app/schedpause.go`: lengths `1h`, `4h`, `tomorrow` (09:00 next day in the
  scheduling timezone, DST-safe), `manual`; stored in setting `scheduler.pause` (end + start),
  restored at start-up for agentd and the desktop app alike; a timed pause that ran out while
  tidebot was off is over; the tray's old `desktop.scheduler_paused` flag moves over once.
  Pausing again keeps the start time. `Due` counts active tasks that came due meanwhile (same
  predicate as `ListDueTasks`). RPC `scheduler.pause.get` / `scheduler.pause.set` (WebUI and
  `agentctl call scheduler.pause.set '{"paused":true,"for":"1h"}'`).
- Nothing new on resume: due tasks follow each one's existing missed-runs setting (skip / once /
  all within the grace period). Runs by hand, buttons and webhooks are not affected.
- WebUI: a pause button in Home › Next 24 hours opens a small menu (each length shows its end,
  e.g. "今天 16:10 恢复"; arrow keys / Home / End / Enter / Esc, focus returns to the button);
  while paused the card shows one amber line "全部定时已暂停 · 明天 9:00 恢复 [立即恢复]" and
  dims the runs the pause holds back ("暂停中"); the sidebar shows an amber "定时已暂停" pill on
  every page (fed by the existing 30 s status poll — no new request), whose menu has "立即恢复"
  and "改为 …"; command palette: pause 1 h / until resumed, or resume. Start time, end and
  the due count are in the tooltip, not inline. Pausing toasts with Undo; resuming says how
  many due tasks will catch up or skip. A status answer that left before a change can't undo
  it (`spAdopt` keeps the newest).
- Desktop tray: the checkbox uses the same core call (pause until resumed); the tooltip says
  "Tidebot（已暂停，14:05 恢复）" for a timed pause from the WebUI; the tray menu follows a pause /
  auto-resume made elsewhere (state is in the tray signature).
- Fits 1024×655 (menu 280 px, flips above when there is no room below; sidebar pill collapses
  to its icon under 960 px); zh-CN + en strings; no native dialogs. flicker-check unchanged
  (only the known skill-detail inner skeleton). Shots: `/workspace/tidebot-shots/2026-10-26-pause-all.png`
  (+ `-menu`, `-sidebar`, `-en`).
- Tests: `TestPauseUntilEndsByItself` (scheduler: holds, ends once, past-end poll fires, manual
  never ends, resume clears), `TestSchedPauseEnd` (lengths, timezone, DST, bad input, tray
  time — runs on Windows too), `TestSchedPauseState` (persist + restart, expired, legacy flag,
  extend keeps start, due count, RPC, tray), `TestSchedPauseUI` (wiring, no native dialogs,
  i18n keys, dashboard field, node: newest answer wins, pill / tooltip text, escaping).

**Inspiration**

- louislam/uptime-kuma `server/model/maintenance.js` (`getStatus`: a "manual" maintenance
  is active until switched off, a single window is active between its start and end) and
  `src/pages/EditMaintenance.vue` (`setQuickDuration`: one-click 15 / 30 / 60 min lengths
  instead of typing an end time). Ideas only, no code copied.

**Learned**

- The demo binary embeds the static files: after a CSS/JS change, rebuild (`scripts/demo-webui.sh`)
  before taking screenshots, or the shot shows the old styles.
- `scripts/flicker-check.py` launches Playwright's bundled Chromium, which isn't installed on the
  box; running it with `channel="chrome"` works.

**Ideas for later**

1. Tasks page and task detail: show "下次 …" as held (and the sidebar pill's state) while paused.
2. Pause one task "until …" with the same lengths (today only pause / resume by hand).
3. Recurring quiet hours (e.g. no scheduled runs 23:00–07:00), Uptime Kuma's recurring windows.
4. `agentctl scheduler pause 1h | resume | status` as a friendlier wrapper over `call`.
5. A notification when a timed pause ends and N due tasks start catching up.

## 2026-10-26 (16:00): desktop tray idles for real — change-gated poll, light ping, indexed spend queries

Category: **resource usage** (desktop app idle footprint, SQLite query plans). The last rounds
were features (pause all, export / import) and UI (prefetch, cross-platform styles). The
desktop app sits in the tray all day, and its 2 s tray poll did the full tray model every
time: count running runs, `Cost.Summary` (today's spend per bucket plus one sum per budget),
count failures of the last hour, read the language setting, and ping the core with the IPC
`status` call (a DB count plus `runtime.ReadMemStats`, a stop-the-world pause). On a
database with 20k runs / ledger rows (a few months of hourly tasks) one tray model took
**13.9 ms** — 30 times a minute, with nobody looking.

**Done**

- `app.TrayRev(ctx, daemonErr, now)`: a cheap "might the tray look different?" token —
  SQLite `total_changes()` on the store's single connection (any write: runs, usage, budgets,
  settings incl. language), the Unix minute (the 1-hour failure window and the budget day
  roll over with time), liveness, the pause state and the last disk reading (both in memory).
  `app.TrayGate` remembers the last token; the desktop `pollTray` skips the tray model and the
  language read while it stays the same. A failed read gives a never-repeating token
  (recompute rather than go stale).
- New IPC `ping` (answers `{"ok":true}`: no DB, no ReadMemStats); `PingIPC` uses it. `status`
  is unchanged for `agentctl`. The daemon-down check stays at 2 s (detected in < 5 s).
- Migration 013: `idx_cost_created`, `idx_cost_task_created` on `cost_ledger` (every spend
  range query — budgets, today's spend, spend by task — filtered on `created_at` with no
  index and scanned the whole ledger) and `idx_runs_status_finished`; the tray's "failed in the
  last hour" query is split into two index ranges with the same `COALESCE(finished_at,
  created_at)` meaning.
- Measured (`BenchmarkTrayPoll`, 20k runs + 20k ledger rows, Linux x86): tray model 13.9 ms →
  1.1 ms; an idle poll is now `TrayRev` ≈ 4 µs + ping (handler 24 µs → 0.02 µs). Idle tray CPU
  per minute ≈ 420 ms → ~1–2 ms (one recompute per minute for the time window). The spend
  queries behind Home, the spend page and the pre-run budget check get the same indexes.
- No visible change, so no screenshot. Same code path on macOS / Windows / Linux (the tray poll
  is shared; `ping` goes over the unix socket or the Windows named pipe like any call).
- Tests: `TestTrayGate` (pure, runs on Windows too), `TestTrayRev` (reads and `TrayStatus` don't
  move the token; minute, daemon down, run start / fail, language, spend, pause / timed pause /
  resume / pause running out, disk low / freed all do), `TestTrayGateFollowsStatus` (30 idle polls
  compute once; every change reaches the tray on the next poll), `TestPingRPCIsLight` (pings
  through the real IPC server don't write), `TestTrayRecentFailuresWindow` (split query keeps the
  old semantics incl. NULL `finished_at`, stopped / succeeded excluded),
  `TestTrayQueriesUseIndexes` (EXPLAIN QUERY PLAN names the new indexes).

**Inspiration**

- farion1231/cc-switch `src-tauri/src/tray.rs` (`refresh_tray_if_problems_changed`,
  `refresh_tray_if_status_changed`): the tray status is recomputed on events (hover, the routing
  service starting / stopping) with a 1 s throttle and the menu rebuilt only when the collected
  status differs from `LAST_STATUS`. We already rebuilt only on change; the new part is not
  collecting at all unless a cheap token moved. Ideas only, no code copied.

**Learned**

- A liveness probe should be the cheapest call the server has: `status` looked harmless, but
  `ReadMemStats` stops the world and ran every 2 s.
- `COALESCE(a, b) >= ?` can't use an index; `a >= ? OR (a IS NULL AND b >= ?)` written as two
  `COUNT`s can (NULLs sit at the front of the index).
- `go test -bench` with a `testing.TB` app helper is enough to put a number on idle cost; the
  surprise (13.9 ms) came from a missing index, not from the poll rate.

**Ideas for later**

1. Drive the tray from the app's event bus (run started / finished, settings saved) and drop the
   2 s DB token check to a 30 s safety net; keep the 2 s ping only for liveness.
2. `rpcStatus` / Home `dashboard`: same token-gated cache server-side, so several open tabs share
   one `Cost.Summary` per change.
3. Audit the other `COALESCE(finished_at, created_at)` filters (runs list date ranges, task
   "last run") for the same split.
4. Ship `BenchmarkTrayPoll`-style numbers in CI as a guard (fail if idle tray poll > 1 ms).

## 2026-10-26 (20:00): pause one task for a while — it resumes by itself, and the next run says when "pause all" holds it

The 12:00 run let you pause every schedule for an hour or until tomorrow, but a single task
could only be paused until you remembered to resume it. And while "pause all" was on, the task
list and the task page still promised "下次 明天 3:00" for runs the pause would hold back.

**Done**

- Task page: **Pause** opens the same small menu as "pause all" (1 hour, 4 hours, until 9:00
  tomorrow, until resumed), each line showing when it would end; keyboard as before (arrows,
  Enter, Esc gives focus back). The toast has Undo. The menu code is now one `pzMenu` shared by
  both, so they can't drift apart.
- A timed pause is stored on the task (`pause_kind = 'snooze'`, end in `pause_detail`, no
  migration). The pill reads 限时暂停 / Snoozed, its tooltip gives the end and the start; the task
  list's schedule cell and the Overview's schedule row say "明天 0:08 恢复 · 下次 明天 18:00".
- The scheduler's poll calls a `Wake` hook first (also while every schedule is paused), which
  resumes tasks whose end has passed; a snooze that ran out while tidebot was off ends on the
  first tick. Waking (or resuming early) **skips** the fire times inside the snooze instead of
  catching up — a snooze means "not during this time". A plain pause by hand still follows the
  task's missed-run setting, unchanged.
- Snoozing again changes the end and keeps the start; "until resumed" turns it into a plain pause.
  An automatic pause (failures, budget, plugin, import review) can't be overwritten by a snooze
  (`ErrPausedOther`). WebUI goes through the new ext RPC `task.pause_for` (CSRF, owner session);
  `agentctl call tasks.pause {"id","for":"4h"}` does the same.
- While "pause all" is on, the task list's "下次 …" and the Overview's next run are dimmed with
  "· 暂停中" (tooltip: when the pause ends) if the pause holds that run back; repainted in place
  when the pause starts / ends (status poll or the menu), no reload. A task paused any other way
  shows "暂停中，不按计划运行" instead of a cron preview that would not happen.
- Tests: `TestTaskSnooze` (end / extend / manual / skip on wake and on early resume, a time still
  ahead kept, plain pause still catches up, automatic pause and archived tasks refused),
  `TestWakeRunsWhilePaused`, `TestTaskPauseFor` (RPC answer, bad length, agentctl form, wake
  during "pause all"), `TestTaskPauseUI` (static + node: held / not held around the pause end,
  manual pause holds all, escaping, snooze pill). Same Go and JS paths on macOS / Windows / Linux;
  times are RFC3339 UTC strings and shown in the scheduling timezone.
- Screenshot: `/workspace/tidebot-shots/2026-10-26-task-pause-for.png` (1024×655, task page with
  the menu open). README screenshots are unaffected (the Pause button only gained a caret).

**Inspiration**

- louislam/uptime-kuma `server/model/monitor.js` (`isUnderMaintenance`, the beat loop marks a
  check inside a maintenance window as MAINTENANCE rather than queueing it) and
  `server/model/maintenance.js` / `monitor_maintenance`: a maintenance window can target single
  monitors, and nothing is owed afterwards — hence "skip, don't catch up" for a snooze.
- louislam/uptime-kuma `src/pages/EditMaintenance.vue` (`setQuickDuration` 15 / 30 / 60 / 120 /
  240 min buttons) and `src/pages/Details.vue` (Pause on the monitor page): quick lengths instead
  of a date picker. Ideas only, no code copied.

**Learned**

- The "next run" a page shows is a promise; every pause (global, per task, automatic) has to be
  folded into it, or the UI says something the scheduler won't do.
- Reusing the free-text `pause_detail` column for the end time avoided a migration; comparing
  RFC3339 UTC strings in SQL is safe as long as every writer uses the same format.

**Ideas for later**

1. `agentctl tasks pause --for 4h` flag (today only `agentctl call`).
2. Snooze from the task list (row menu / `p` key in the j/k cursor) and the batch bar.
3. A notice when a snooze ends ("「Clean Logs」已恢复，下次 18:00"), opt-in per task.
4. "Skip next run only" as a fifth choice (advance `next_run_at` once, no pause).

## 2026-10-27 (00:05): daily tasks keep their hour — cron read in the scheduling timezone after every run

Category: **correctness** (the last rounds were features, resource usage and performance).
robfig/cron reads a schedule's fields in the zone of the `from` time it is given. The first
next run was computed from `time.Now()` (local), but after each scheduled fire the scheduler
passed `time.Now().UTC()`, and catch-up / snooze paths passed times parsed from the database
(UTC). So on a Shanghai machine "0 9 * * *" ran at 9:00 once and then at **17:00** (9:00 UTC)
from then on, while Home's "next 24 hours" and the cron preview still promised 9:00. Machines
set to UTC never saw it, which is why tests passed.

**Done**

- `Scheduler.SetLocation` / `Location`: the scheduler reads every cron in one zone (the
  configured scheduling timezone, `cfg.Location()`, the same one Home, budgets and the preview
  use). `NextRun` converts `from` into that zone before asking cron and returns the result in
  `from`'s zone, so every caller (fire, skip on overlap, missed runs, snooze wake, task create /
  edit / import, preview) agrees.
- `Scheduler.Realign` at core start: scheduled tasks whose stored next run is still ahead but is
  not the cron's next fire time in that zone get it recomputed (fixes rows written by the old
  code, and a changed timezone). Past-due times are left alone so the missed-run setting still
  decides; broken expressions are skipped. Logged per task.
- `time/tzdata` embedded in `internal/config`: Windows has no system zoneinfo, so a configured
  timezone or `$TZ` silently fell back to local time there; now it loads the same on macOS,
  Windows and Linux (~450 KB binary).
- No UI change (the times shown were already right; the runs now match them), so no screenshot.
- Tests: `TestNextRunReadsCronInSchedulerZone` (UTC / local / other-zone `from` all give 9:00
  Shanghai, result keeps `from`'s zone), `TestNextRunAcrossDST` (New York 9:00 stays 9:00 over
  the March change), `TestFireKeepsWallClock` (a real poll + fire stores the coming 9:00
  Shanghai, not 17:00), `TestRealign` (only the wrong future row changes; past-due, broken and
  manual tasks untouched; idempotent; a zone change moves future runs).

**Inspiration**

- n8n-io/n8n `packages/core/src/execution-engine/scheduled-task-manager.ts` (`register`): the
  timezone is part of the cron itself (`new CronTime(expression, timezone)`, `new CronJob(...,
  timezone)`) and of the registration key, so the next fire never depends on the zone of
  whatever "now" value is passed in, and a timezone change means re-registering. Ideas only, no
  code copied.

**Learned**

- With robfig/cron's default `time.Local`, `Next(t)` uses `t.Location()` — a UTC `from` is a
  different schedule. Bind the zone once and convert at the single entry point.
- Tests that only run on UTC CI machines can't see zone bugs; pin a non-UTC zone in the test.

**Ideas for later**

1. Show the scheduling timezone in Settings › General and allow changing it in the WebUI
   (Realign already handles the switch).
2. Per-task timezone (n8n has one per workflow), shown in the task form's cron preview.
3. Warn in the cron preview when a time falls in a DST gap / repeats (e.g. 2:30 on change days).
4. Route Home's "next 24 hours" and the budget runs-per-day estimate through `Sched.NextRun`
   too, so there is a single cron code path.

## 2026-10-27 (04:00): scheduling timezone can be seen and changed in Settings › General

Category: **UX** (the last round was correctness: cron read in the scheduling timezone).
The zone that decides when cron fires, when daily budgets reset and how every time is shown
could only be set in the config file or `$TIDEBOT_TIMEZONE`; Settings showed it read-only.

**Done**

- Settings › General › "调度时区 / Scheduling timezone": a select-looking button with the zone
  and its current UTC offset (local time in the tooltip) opens a searchable picker: "自动（跟随
  系统）" first (config file / `$TIDEBOT_TIMEZONE` / `$TZ` / system), then 419 IANA zones
  (zone.tab + zone1970.tab + UTC) sorted west to east, each with offset and local time, full
  date in the tooltip. Search matches name, region, `+8`, `UTC+08:00`, `GMT+8`; ↑↓ / PgUp /
  PgDn / Enter / Esc; opens on the zone in use. Picking saves at once; toast says how many tasks'
  next run moved. No native dialogs; fits 1024×655 (only the list scrolls).
- Core: `timezone.get` / `timezone.set` RPC (CSRF via `/api/rpc`), setting `schedule.timezone`
  (only names in the list; "" = automatic). Applies live: scheduler (`SetLocation` now atomic),
  budgets (`cost.LocFn`), quiet hours (`notify.LocFn`), WebUI (`Deps.LocFn`), tray, pauses; then
  `Scheduler.Realign` moves upcoming runs (past-due keep the missed-run rule). Persists across
  restarts. `/api/settings` gains `tz_offset`; offsets/local times come from the server's
  embedded tzdata so every WebView shows the same.
- Tests: `TestSchedulingTimezone` (list sorted, bad / unknown / "Local" refused, New York moves
  9:00 Shanghai to 9:00 New York, all subsystems switch, persisted, same zone moves nothing,
  back to automatic), `TestZonesLoad` (every zone loads, no duplicates), `TestTimezoneUI`,
  `TestTZOffsetMin` (DST, half-hour zone).

**Inspiration**

- louislam/uptime-kuma `src/components/settings/General.vue` and `src/util-frontend.js`
  (`timezoneList`): "Auto: <guessed>" as the first option, zones labelled `(UTC+08:00) Name` and
  sorted by current offset, server timezone separate from the browser's display zone. Ideas
  only, no code copied; search, local-time preview and realigning runs are tidebot's own.

**Learned**

- A runtime-changeable zone must be read through one getter (`App.Loc`) — four subsystems had
  each captured `cfg.Location()` at startup.
- Compute offsets on the server: `Intl` `longOffset` and zone data differ across older
  WebKitGTK / WebView2 builds.

**Ideas for later**

1. Per-task timezone in the task form (n8n has one per workflow).
2. DST gap / repeated-hour warning in the cron preview.
3. Route Home's "next 24 hours" and the budget runs-per-day estimate through `Sched.NextRun`.
4. `agentctl config timezone set <zone>` for headless servers.

## 2026-10-27 (08:00): a notification channel that keeps failing tells you — once, elsewhere

Category: **reliability / notifications** (recent rounds were scheduling, timezone, pauses,
tray, prefetch). Ideas 1 and 2 of 10-25 15:20: a channel's row showed "连续失败 3 次", but
only if you opened Settings › Notifications. A DingTalk robot that started refusing (keyword
check, rotated token) still failed silently until alerts were missed.

**Done**

- After `notify.DownAfter` (3) failed real sends in a row, one "通知渠道「运维群」连续 3 次发送
  失败" notice: in the bell (under 失败, error as the body), as a desktop notification and on
  every *other* channel that takes system messages — never on the failing one
  (`Message.SkipChannel`). One notice per outage, not per failure; when the channel delivers
  again, one "已恢复" notice. Tests from the settings page (and `agentctl`'s `notify.test`) move
  the streak but never raise either; changing the address / secret starts over.
- Red dot on Settings in the sidebar and on Settings › Notifications while an enabled channel's
  last send failed; the count is only in the tooltip ("1 个通知渠道最近一次发送失败"). The dot
  follows the list right after a test / save / switch (no extra request) and the bell's
  once-a-minute poll (`channels_failing` in `/api/notifications/center`). Collapsed sidebar:
  the dot sits on the icon.
- Bell entries for "channel down / back" and "low disk" open their settings page, laid out like
  the plain entries (title / body / time stacked) instead of the side-by-side link row.
- Core: migration `014_notify_channel_down.sql` (`down_notified` flag; channels that already
  get system messages get rules for `channel_down` / `channel_up`). The streak update uses
  `UPDATE … RETURNING`, the flag flip is guarded (`WHERE down_notified=0`) so two sends failing
  at once raise one notice. Errors in the notice are the already-cleaned ones (no URL tokens).
- Same on macOS / Windows / Linux, desktop and browser: plain CSS dot, no paths, no native
  dialogs. zh-CN and en for every string (server and WebUI); 1024×655 checked (scrollWidth 1024).
- CI: the Linux desktop job's `apt-get install` hit the Azure Ubuntu mirror at ~40 KB/s twice
  (20 min job timeout; run of 0f7acba was cancelled, a rerun passed). `scripts/ci-apt-install.sh`
  now caches the .debs between runs (actions/cache), puts 20 s timeouts / 3 retries on every
  request and, if the install still stalls past 7 min, retries once against
  archive.ubuntu.com. Used by full-matrix and release.
- Shot: `/workspace/shots/notify-channel-down-1024x655.png`.
- Tests: `TestChannelDownUp` (threshold, one notice per outage, tests stay quiet, recovery,
  new address resets, SkipChannel, FailingCount ignores disabled), `TestChannelDownReachesOthers`
  (bus event → message in the viewer's language → other channel only, bell row, recovery),
  `TestChannelDownCenter`, `TestChannelDownUI`.

**Inspiration**

- louislam/uptime-kuma `server/model/monitor.js` (`isImportantForNotification`: notify on
  PENDING→DOWN and DOWN→UP only; retries before DOWN): one notice per outage after a few
  failures, one when it is back. healthchecks/healthchecks `hc/api/models.py` (`Channel.notify`
  keeps `last_error` and flips `disabled` on permanent errors) for keeping the state on the
  channel row. Ideas only, no code copied.

**Learned**

- A notice about a broken channel must not be routed through the normal rules unfiltered, or
  it goes to the very channel that is broken (and counts as one more failure).
- "Test" sends need their own path end to end; the old `notify.test` RPC called `Send` and would
  have raised outage notices for a CLI test.

**Ideas for later**

1. Offer "停用此渠道" on the "连续失败" notice / row when the error is permanent (WeCom "invalid
   webhook key", DingTalk "token is not exist"), Healthchecks-style, without doing it silently.
2. A small per-channel history (last 10 sends) in the edit dialog.
3. Let the threshold (3) be chosen per channel next to the groups.
4. Resend the notices a channel missed while down, once it recovers (opt-in, capped at 10).

## 2026-10-27 (12:00): runs list exports what it shows — CSV for a spreadsheet, JSONL for scripts

Category: **feature** (recent rounds: notifications, timezone UX, cron correctness, pauses,
tray resource use). Idea 2 of 10-24 09:20: the runs list could be filtered by status, task,
search text and date, but the only way to get runs out was the spend page's CSV (cost rows,
no status filter, no errors or prompts) or copying pages by hand.

**Done**

- Runs page header: "导出 / Export" (ghost button with a caret, next to the date range). Its
  menu says how many runs and which filters ("导出 9 条运行 · 失败 · 最近 7 天 · 搜索“x”"), then
  CSV ("Excel、Numbers 可直接打开") and JSONL ("每行一个 JSON，便于脚本处理"); the note in the menu
  covers the rest (all matching runs, not just the loaded pages; CSV in the scheduling zone,
  JSONL in UTC; amounts in the display currency). Arrow keys / Home / End / Enter / Esc;
  disabled while the list is empty; its tooltip hides while the menu is open. Goes through the
  shared `downloadFile` → native "Save as" in the desktop app, a download in a browser.
- `GET /api/runs/export?format=csv|jsonl&lang=` takes exactly the list's query (`runsFilter`
  + `runsOrder`, both now shared with `/api/runs`), up to 100,000 runs. CSV: BOM, 20 localized
  columns (date, start, finish, task, run id, status, trigger, provider, model, version,
  seconds, requests, 4 token counts, amount, currency, error on one line, prompt),
  formula-safe cells (`csvSafe`). JSONL: English keys, stored UTC times, error kept as is.
  Prompts are cut at 4000 bytes and errors at 2000 on a rune boundary (the file is built in
  memory so the single DB connection is not held by a slow reader). File name follows the
  range: `tidebot-runs_2026-10-21_to_2026-10-27.csv`, one day → that day, none → `all_to_<today>`.
- `popMenu` pulled out of the pause menu (`pzMenu` now builds its items and calls it), so
  every small menu has the same placement and keys.
- Same on macOS / Windows / Linux, desktop and browser: no paths, no native dialogs, both
  languages, scrollWidth 1024 at 1024×655 (zh-CN and en checked).
- Tests: `TestRunsExport` (order, localized cells, formula guard, times, clipping, every
  filter + sort, file names, JSONL, 400s / 405), `TestClip`, `TestRunsExportUI`.
- Shots: `/workspace/screens/runs-export-menu-1024x655.png`, `…-en-1024x655.png`.

**Inspiration**

- langfuse/langfuse `web/src/components/BatchExportTableButton.tsx` (an icon export menu on
  each table that sends the table's filter, search and order, one entry per format) and
  `packages/shared/src/features/batchExport/types.ts` (CSV / JSON / JSONL with their MIME
  types). Langfuse queues a job and emails a link; a single-user app can answer at once.
  Ideas only, no code copied.

**Learned**

- Pull the WHERE and ORDER BY out of the list handler before adding a second consumer —
  otherwise the export and the list drift (a new chip that only one of them knows).
- Excel reads a lone `\n` inside a quoted cell fine but row heights explode; fold errors to
  one line in CSV and keep them exact in JSONL.

**Ideas for later**

1. "Export selected" once the runs list has row ticks (x in the j/k cursor).
2. Command palette entry "导出当前运行列表".
3. `agentctl runs export --status failed --range 7d --format jsonl` over the same query.
4. Include each run's log (zip of CSV + logs) for a chosen few runs, for bug reports.

## 2026-10-27 (16:00): skill files in Markdown open formatted — preview / source switch

Category: **UI polish / reading** (recent rounds: runs export, notification outages, timezone
settings, cron correctness, task snooze, tray idling). Idea 3 of 10-25 00:20: the skill file
browser showed SKILL.md and its reference pages only as raw text with line numbers — front
matter, tables and fenced commands read like source code, and links between the pages did
nothing.

**Done**

- Skill page › 文件: `.md` / `.markdown` files open as formatted text; a small "预览 / 源码"
  switch in the file header (arrow keys too) goes back to the numbered source. The choice is
  remembered for every Markdown file (`tb_md_view` in localStorage); copy always copies the
  source. Hints on the two buttons say external images are not loaded.
- Renderer (`mdHtml`, no library, ~150 lines): YAML front matter as a compact key / value table
  (folded `>` / `|` values joined), ATX + setext headings, paragraphs with hard breaks,
  emphasis / strong / strike, code spans and fenced or indented code (language label top
  right), block quotes, nested and task lists, GFM tables with alignment, rules, backslash
  escapes, CRLF files.
- Links: http(s) / mailto open in a new tab (address in the tooltip); a relative link such as
  `reference/fields.md` or `../x.md` resolves against the file's folder and opens that file in
  the viewer (its folders unfold, the tree row is selected); `#heading` scrolls within the
  pane (GitHub-style slugs, no element ids on the page); a link to a file the version doesn't
  have says so in a toast. Everything else (javascript:, data:, `//host`, absolute paths)
  stays plain text. Images become a "🖼 alt" link — nothing is fetched while reading.
- Safety: the file's text is escaped before any markup is added and only a fixed set of tags
  comes out; raw HTML in the file shows as text. No lookbehind in the regexes (an older WebKit
  in the desktop app would reject the whole script).
- Look: sand palette, 14 px body / 8px grid, headings with a hairline, code blocks on the same
  `#fbfaf6` as the source view; the pane scrolls on its own inside the 1024×655 layout
  (scrollWidth 1024 in zh-CN and en). Same on macOS / Windows / Linux, desktop and browser.
- Tests: `TestMarkdownPreviewUI` (wiring, strings in both languages, styles, no native dialogs
  / innerHTML / lookbehind in the block) and `TestMarkdownRender` (runs the renderer in node:
  front matter, lists, tables, fences, setext, link resolution, autolinks, XSS cases).
- Shots: `/workspace/tidebot-shots/skill-md-preview-1024x655.png`, `…-en-1024x655.png`.

**Inspiration**

- siteboon/claudecodeui `src/modules/code-editor/CodeEditor.tsx` (Markdown files get a
  preview / edit toggle in the editor header, `CodeEditorHeader.tsx`) and
  `src/modules/code-editor/markdown/MarkdownPreview.tsx` (GFM tables, task lists, links in a
  new tab with `noopener noreferrer`). They use react-markdown; tidebot keeps a small escaped
  renderer instead of adding a dependency. Front matter as a table follows GitHub's rendering.
  Ideas only, no code copied.

**Learned**

- Bare-URL linking must not run the label back through the inline pass (it re-matches itself
  and recurses forever) — autolinks get an escaped label.
- Placeholders for code spans / links before escaping keep the order of passes simple and make
  "escape everything, add known tags" easy to check.

**Ideas for later**

1. Same preview for the task prompt and the run's final answer (agents answer in Markdown).
2. Rendered diff for Markdown in the compare tab (changed blocks highlighted, not lines).
3. Outline (h1–h3) in a small popover for long references, Open WebUI-style.
4. Search inside the open file (⌘/Ctrl+F in the pane, n / N), shared with the log view.

## 2026-10-27 (20:00): run page shows the agent's final answer, formatted

Category: **logic / data + reading** (recent rounds: skill Markdown preview, runs export,
channel outages, timezone, cron fix, task snooze). Idea 1 of 10-27 16:00: the final answer of
a run — what a scheduled task is actually for — was only in the log as one `result:` line,
newlines flattened and cut at 400 characters. Nothing kept the full text.

**Done**

- Runner: the stream's final `result` text is stored with the run (`runs.result_text`,
  migration 015), CRLF folded to LF, capped at 128 KB on a UTF-8 boundary
  (`result_truncated` set). The API key is masked the same way as in the log; an error result
  is not stored twice (it already is the run's error message).
- API: `GET /api/runs/{id}` returns `result` / `result_truncated`; the runs list and export
  don't carry it, so lists stay small.
- Run page: a "最终回答" card under the stat cards with "预览 / 源码" (own remembered choice
  `tb_ans_view`, arrow keys too), copy the raw text, and download as `<run id>.md` (system
  save dialog in the desktop app). Line count and size in the title's tooltip; a "已截断" pill
  with a tooltip when cut. The body scrolls inside the card (max 320 px / 40 vh, overscroll
  contained) so the log stays reachable at 1024×655. Runs from before this have no card.
- Renderer: `mdHtml(text, null)` is the answer mode — no front-matter table (a leading `---`
  is just a rule) and relative links stay text (there are no files to open); web links open in
  a new tab and `#heading` links scroll inside the card. Same escaping as the skill preview.
- Tests: `TestCapRunResult`, `TestRunResultStore` (cap, UTF-8, quotes stay data),
  `TestRunOnceWithMock` (answer stored end to end), `TestRunResultMaskedAndErrorsNotStored`,
  `TestRunAnswerAPI` (detail yes, list no), `TestRunAnswerUI`, `TestRunAnswerRender` (node).
- Shots: `/workspace/tidebot-shots/run-answer-1024x655.png`, `…-en-1024x655.png`.

**Inspiration**

- cline/cline `apps/vscode/webview-ui/src/components/chat/CompletionOutputRow.tsx`: the turn's
  last response sits in its own quiet container with a small label and a copy button, rendered
  through `MarkdownRow`, separate from the tool chatter above it. tidebot does the same on the
  run page, with the existing escaped renderer. Ideas only, no code copied.

**Learned**

- The log is a view, not a store: anything a later screen needs (the answer) has to be saved
  as data when the event arrives — the formatter already threw the newlines away.
- One renderer, two contexts: a `null` base was enough to switch off what only makes sense
  inside a skill (front matter, file links) without forking the code.

**Ideas for later**

1. "成功时通知" sends the first lines of the answer (feishu / DingTalk / WeCom take Markdown).
2. Compare a task's last two answers (rendered diff), e.g. to see what changed in a digest.
3. Search runs by answer text (FTS5 index on `result_text`), plus `agentctl runs show --answer`.
4. Full prompt on the run page: the detail still shows the list's 300-char preview.

## 2026-10-28 (00:00): success notices carry the start of the answer

Category: **notifications / correctness** (recent rounds: run final answer, skill Markdown
preview, runs export, channel outages, timezone, cron fix). Idea 1 of 10-27 20:00: "成功时也通知"
only said "运行完成：日报 · 花费 $0.01" — for a daily digest task the answer *is* the point, yet
the group chat got none of it and the bell couldn't even open the run.

**Done**

- When a run succeeds, the stored (key-masked, capped) final answer rides on the event. The
  notice for chat robots (Feishu, DingTalk, WeCom, Telegram), the bell and the webhook gets a
  plain-text excerpt: Markdown marks stripped (headings, emphasis, code fences, quotes, table
  rules; bullets → "•", task boxes → ☐/☑, web links keep their address), at most 8 lines /
  360 characters, "…" plus "完整回答见 tidebot 运行详情" when cut. Far below WeCom's 2048-byte
  text limit even in CJK.
- Email gets the whole answer. Mail bodies are now quoted-printable with CRLF line ends and an
  RFC 2047 subject, so long lines (past SMTP's 998 octets) and any script arrive intact.
- Desktop notification: cost plus the answer's opening (120 characters).
- Per task, "附带回答开头" under "成功时也通知" (on by default, tooltip says what goes where and
  to turn it off for sensitive answers); folded summary reads "成功也通知（附回答）".
  `task_policies.notify_answer` (migration 016). A form, exported task file or
  `agentctl call policy.set` without the field keeps the task's choice.
- Bell: run notices (finished / failed / interrupted) open their run page; the excerpt shows in
  a quiet three-line block, the rest on hover.
- Daily digest folds each notice to one line of ≤ 200 characters (an excerpt would otherwise
  fill it).
- Tests: `TestAnswerExcerpt`, `TestDigestLine`, `TestBuildMailLongAnswer` (QP round trip, line
  length, encoded subject), `TestSuccessNoticeCarriesAnswer`, `TestPolicySetKeepsNotifyAnswer`,
  `TestTaskFormNotifyAnswer`, `TestNotifyAnswerUI`.
- Shots: `/workspace/tidebot-shots/2026-10-28-notify-answer-bell-1024x655.png`,
  `…-form-1024x655.png` (and `-en`).

**Inspiration**

- healthchecks/healthchecks `hc/api/transports.py` (`get_ping_body(ping, maxlen)` appends
  "[truncated]") with `hc/integrations/telegram/transport.py` and
  `hc/integrations/slack/transport.py` (chat messages clip the last ping body at 1000 chars
  "for consistency") and `hc/integrations/email/transport.py` (email carries the whole body).
  tidebot applies the same split to a run's answer. Ideas only, no code copied.

**Learned**

- A chat excerpt should be flattened, not just cut: raw `**`, `|---|` and fences read worse in
  a WeCom text message than a shorter plain line.
- `smtp.SendMail` dot-stuffs but doesn't wrap lines; any user-sized text in mail needs a
  transfer encoding.
- A new boolean that defaults to *on* needs "absent means keep" on every writer (form, import,
  RPC), or older callers silently switch it off.

**Ideas for later**

1. Markdown message types for DingTalk / WeCom / Feishu cards (headings and links rendered).
2. A public base URL setting so channel messages can link straight to the run page.
3. Per-channel choice of excerpt vs. full answer (e.g. full text to one email, excerpt to chat).
4. "Only notify when the answer changed" for digest-style tasks (compare with the last answer).

## 2026-10-28 (04:00): provider models picked from the provider's own list

Category: **settings / model providers — UI interaction** (recent rounds were all run answers and
notifications). The five model fields in a provider drawer were free text: you copied ids such as
`deepseek-v4-flash` or `qwen3-coder-plus` from a docs page, and a typo only showed up when a
run failed.

**Done**

- `POST /api/providers/{name}/models` asks the provider's `GET …/v1/models` with the saved key
  (Bearer or x-api-key as configured, `anthropic-version` set). Gateways that serve Anthropic
  under a sub-path (`/anthropic`, `/api/anthropic`, `/apps/anthropic`, `/coding`, `/claude`)
  fall back to the root `/v1/models`, `/models` (and DashScope's `/compatible-mode/v1/models`)
  with Bearer — only on 404/405; a refused key or rate limit is the answer. Anthropic paging
  (`has_more` / `after_id`, ≤ 10 pages) is followed. Reads `data[]` (id, display_name,
  owned_by, created / created_at) and `models[]` (slug / id / name); odd ids and duplicates
  dropped, ≤ 500, newest first when dated, else by id. POST so it passes the CSRF check; the
  key is masked out of every error.
- Kept in memory 10 minutes per provider, keyed by base URL + auth + key hash; saving, renaming
  or removing the provider drops it; the button fetches again.
- Drawer: "获取模型列表" at the right of the Models heading (disabled until saved, like Check).
  The first focus on a model field fetches by itself when a key is saved. Each field becomes a
  combobox: the list opens under it (upwards near the footer), typing filters with the match
  in bold, ↑/↓/PageUp/PageDown + Enter picks, Esc closes the list before the drawer, any other
  name can still be typed. Display names show muted, owner on hover. After a fetch the button
  reads "10 个模型" and its tooltip says where from and when.
- A filled-in model not on the fetched list gets a quiet amber note ("不在该接入的 10 个模型中，
  可点「检测」确认"); a Check result in the same slot wins.
- No list (all candidates 404) says so once on the button tooltip without a toast on auto-fetch.
- Tests: `TestModelListURLs`, `TestParseModelList`, `TestListModelsFallbackCacheAndSecrets`,
  `TestListModelsPagesAndUnsupported`, `TestProviderModelsRoute` (CSRF), `TestProviderModelPickerUI`.
- Shots: `/workspace/tidebot-shots/2026-10-28-provider-models-1024x655.png`,
  `…-provider-models-haiku-1024x655.png` (and `-en`).

**Inspiration**

- farion1231/cc-switch `src-tauri/src/services/model_fetch.rs` (candidate URLs: strip known
  Anthropic-compat suffixes, try `/v1/models` then `/models`, move on only on 404/405, redact
  the key in error bodies; parse `data[]` or `models[].slug`) and
  `src/components/providers/forms/shared/ModelInputWithFetch.tsx` / `ModelDropdown.tsx` (a
  fetch button beside the model input that turns into a searchable dropdown; the input stays
  free text). Ideas only, no code copied.

**Learned**

- One shared popover for several inputs needs every blur/input handler to check it still owns
  the popover, or the field you leave closes the list the next field just opened.
- The drawer's Esc listener runs in the capture phase, so an inner list can't stop it with
  `stopPropagation`; the drawer has to look for an open list itself.

**Ideas for later**

1. Offer the list in the "add provider" drawer before saving (send the typed key once, not stored).
2. Use the fetched list in the task form / quick run to pick a per-task model override.
3. Pricing editor: add rows straight from the fetched models that have no price yet.
4. Show the list's model count on the provider card tooltip, and flag cards whose saved models
   went missing from the provider's list.

## 2026-10-28 (08:00): run page shows the whole prompt — and "rerun" reruns all of it

Category: **correctness** (recent rounds were features: provider model list, answer excerpts,
final answer card). Idea 4 of 10-27 20:00 turned out to hide a real bug: every run query cut the
prompt to its first 300 *bytes* plus "…", including the one behind the run page and the rerun
endpoint.

**Done**

- 重跑临时运行时用完整提示词：`POST /api/runs/{id}/rerun` 以前从列表查询取提示词，超过 300 字节的
  只重跑了开头加「…」。运行详情、「编辑后重跑」「存为任务」同样拿到的是截断版。现在列表仍只带
  预览（`queryRuns`），详情和重跑用 `queryRunsFull`。
- 截断不再切坏中文：新包 `internal/textclip`（`Head` / `Ellipsis`）按字符边界截字节数。替换了
  运行列表预览、技能描述（1024 字节，存进库里的是坏字节）、更新说明、服务商检测/模型列表的错误
  信息和模型名、自动推断的输入、运行导出。
- 服务商错误先打码再截断：以前先截 300 字节再去掉密钥，恰好跨在截断处的密钥会留下一段前缀。
- 运行页详情卡的提示词：保留换行，超过 4 行折叠并渐隐，「展开全部」或点文字展开（超过 40vh
  卡内滚动），可复制完整提示词；字数和行数在标签的悬停提示里。只在确实溢出时出现按钮
  （挂载后测量，宽度变化时用 ResizeObserver 重算），短提示词和以前一样。
- Tests: `TestHead`, `TestEllipsis`, `TestRunPromptFull`（列表预览是合法 UTF-8、详情完整、
  重跑拿到完整提示词）, `TestRunPromptUI`, `TestMaskBeforeClip`.
- Shots: `/workspace/screenshots/2026-10-28-run-prompt-folded-1024x655.png`, `…-open-…`（及 `-en`）.

**Inspiration**

- cline/cline `apps/vscode/webview-ui/src/components/chat/task-header/TaskHeader.tsx`：任务原文
  `whitespace-pre-wrap`、限高 4.5rem 并用渐变遮罩淡出，`scrollHeight > clientHeight` 判断是否
  需要折叠，点击展开到 25vh 内滚动，旁边一个复制按钮。tidebot 照这个思路做了运行页提示词。
  只借鉴思路，未复制代码。

**Learned**

- 「列表只要预览」的截断放在共用查询里，后来每个复用它的接口都悄悄拿到了截断版——截断应该是
  调用方的选择，不是查询的默认。
- Go 里 `s[:n]` 对中文是按字节切的；JSON 编码把坏尾巴变成 U+FFFD，SQLite 则原样存下坏字节。
- 打码和截断的顺序会影响安全：先打码。

**Ideas for later**

1. 任务详情页的提示词也用同样的折叠/展开（现在是整段平铺的就地编辑框）。
2. 运行列表搜索提示词时，预览里高亮命中的位置（命中在 300 字节之后时显示命中附近的片段）。
3. `agentctl runs show <id>` 输出完整提示词和最终回答。
4. 全仓检查其余 `[:n]` 字节截断（日志字段、插件输出），统一走 `textclip`。

## 2026-10-28 (12:00): finished run logs are kept gzipped

Category: **resource usage (disk)** (the last rounds were correctness and features; the last
resource round was the tray on 10-26). Every run writes a human-readable `runs/<id>.log`, kept
30 days by default and never compressed — an hourly task fills the folder with hundreds of
near-identical text files a month.

**Done**

- `runner.CompressFinishedLogs`: the retention tick (at start-up, then every 6 h, after the
  cleanup so nothing about to be deleted gets packed) gzips the logs no run writes to any more:
  not in flight in this runner, not queued/running in the database, untouched for 10 minutes.
  Best-compression gzip, written to `<id>.log.gz.tmp`, synced, renamed, then the plain file is
  removed; the modification time is copied over (retention counts days from it). Files under
  4 KB (one filesystem block, nothing to free) and ones that wouldn't shrink stay as they are.
  If the plain file can't be removed (Windows: a reader still has it open) the copy is dropped
  and the next sweep tries again; temp files left by a crash are removed after an hour.
- Readers don't care which form is on disk: `runner.OpenLogFile` / `ReadLogFile` prefer the
  plain file, else the `.gz`. The run page's SSE log streams a packed log in one pass with the
  same line ids (offsets into the original text), so a reconnect with `Last-Event-ID` / `?from=`
  still continues where it left off; the AI-plugin job view reads it the same way. Retention,
  storage usage and backups count `.log.gz` (and leftovers) under the right run id.
- Settings › Data › Storage: the "run logs" tooltip adds "其中 N 个已结束运行的日志已压缩：原始 →
  现在" (raw size from the gzip trailer, no decompression). zh-CN and en.
- Demo (9 runs whose logs carry Read tool output of Go source, the less compressible case):
  239.7 KB → 64.6 KB. Plain run logs (timestamps, tool calls, repeated prefixes) shrink further.
  Same code on macOS / Windows / Linux (pure Go `compress/gzip`, no new dependency).
- Tests: `TestLogRunID`, `TestCompressLogFileRoundTrip` (CJK + CRLF bytes identical, mtime kept,
  ISIZE), `TestCompressLogFileLeavesSmallAndRandom` (plain wins when both exist),
  `TestCompressFinishedLogsSkipsLiveBusyRecent`, `TestRunEventsPackedLog` (same stream as the plain
  file, resume by offset), `TestRetentionTickPacksFinishedLogs`, `TestStoragePackedTipUI`.
- Shots: `/workspace/tidebot-shots/2026-10-28-storage-packed-logs-1024x655.png` (and `-en`).

**Inspiration**

- jhuckaby/Cronicle `lib/job.js` (`uploadJobLog`: a finished job's `log.txt` is piped through
  `zlib.createGzip` into storage as `jobs/<id>/log.txt.gz`, the local file removed afterwards) and
  `lib/api/job.js` (`api_get_job_log` serves the stored `.gz` as is with `Content-Encoding: gzip`).
  tidebot keeps the live file plain and packs only once the run is done and quiet. Ideas only, no
  code copied.

**Learned**

- Windows can't delete a file another handle has open (Go doesn't open with
  `FILE_SHARE_DELETE`), so "compress, then remove" must be able to back out and retry later
  instead of leaving two copies.
- Keeping SSE ids as offsets into the *original* text made the packed path a drop-in: the client
  never learns the file changed form.
- A gzip trailer's ISIZE gives the original size for free; good enough for a usage tooltip.

**Ideas for later**

1. Serve "download log" (a future button on the run page) straight from the `.gz` with
   `Content-Encoding: gzip`, like Cronicle.
2. Pack right after a run ends (with the 10-minute quiet delay on a timer) instead of waiting for
   the 6-hourly tick.
3. Compress artifacts that are plain text (reports, exports) the same way, or store them in a
   per-run zip.
4. Show "freed by compression" next to the last cleanup in the storage tooltip.

## 2026-10-28 (16:00): runs search shows where it matched; search boxes wait for the input method

Category: **UX / interaction** (the last rounds were disk usage, correctness and features).
Searching the runs page matched the full prompt, the error, the task name and the id in SQL, but
the rows only showed "task #id" and the trigger — a hit 600 bytes into a prompt left no trace,
so you couldn't tell why a row was there. And every search box searched while you were still
typing pinyin ("tianqi" before 天气), while Enter / Esc that only confirm or cancel an IME
candidate also ran our shortcuts.

**Done**

- 运行搜索显示命中片段：`GET /api/runs?q=` 每行带 `match`（命中字段 prompt / error / task / id、
  命中次数、片段）。按完整提示词匹配（列表本身仍只带 300 字节预览），按 SQLite LIKE 的规则只折叠
  ASCII 大小写，片段从命中前 8 个字符（不跨到上一行）到命中后 80 个字符，按字符边界截断，空白
  （含 CRLF、Tab）压成一个空格，片段内每处命中都标出，截断处加「…」；片段按「普通/命中」交替的
  数组返回，页面逐段转义，不用再在前端重新查找。
- 运行列表：有搜索词时，标题下的触发方式行换成「提示词 · …片段…」，命中处高亮（与日志搜索同色），
  命中字段和次数在悬停提示；只在任务名命中时不出片段，改为高亮标题。
- 输入法：`window` 捕获阶段统一拦下输入法组字中的按键（`isComposing` 或 Safari 的 keyCode 229），
  用回车选词不再执行命令面板第一项、不再提前保存就地编辑的名称，Esc 取消候选不再关掉弹窗/抽屉。
- 搜索框改用 `imeInput`：组字期间不搜索，选词结束（compositionend）立即搜一次，清空立即生效，
  其他输入按原来的防抖；同一内容不重复请求。用于运行、任务、日志搜索，命令面板，服务商选择、
  时区选择和图标搜索。
- Tests: `TestFindRunHit`（字段顺序、ASCII 折叠、多处命中、跨行、按字符截断、跨窗口的命中保持
  完整、次数上限）, `TestRunsSearchHit`（超过预览长度的命中、% 和 _ 按字面、无搜索词不带 match）,
  `TestRunsHitUI`（node 跑 `runHitHtml` 转义和 `imeInput` 组字/选词/防抖/清空）。
- Shots: `/workspace/tidebot-shots/2026-10-28-runs-search-hit-1024x655.png`（及 `-en`）。

**Inspiration**

- CherryHQ/cherry-studio `src/main/utils/searchSnippet.ts`（命中前后各取一段、合并区间、截断处
  加 "..."）和 `src/renderer/components/HighlightText.tsx`（片段里标出关键词）；
  `src/renderer/components/GlobalSearch/useImeAwareDebouncedValue.ts`（组字时冻结、compositionend
  立即提交、清空同步提交）。cline/cline `apps/vscode/webview-ui/src/components/history/HistoryView.tsx`
  （历史列表按命中区间高亮，`ignoreLocation` 的注释正是"命中在 60 字符之后就被漏掉"的同类问题）。
  只借鉴思路，未复制代码。

**Learned**

- 搜索命中的位置只有服务端知道（列表只有预览），所以片段要在服务端切；按「普通/命中」交替返回
  比返回偏移量更稳：Go 的字节偏移、JS 的 UTF-16 下标不用互相换算。
- SQLite LIKE 只对 ASCII 不分大小写；片段用同样的规则，才不会出现「列出来了但标不出命中」。
- 单元格大约只放得下 16 个汉字：命中前的上下文要短，否则命中被省略号吃掉。
- 输入法的回车在 Safari 上 `isComposing` 已经是 false，只能靠 keyCode 229 识别。

**Ideas for later**

1. 运行详情页从搜索进入时（带 `?q=`），提示词卡自动展开并高亮命中，日志搜索框预填同一个词。
2. 全局搜索（顶栏 / 命令面板）的运行结果同样显示命中片段。
3. 任务列表搜索提示词时也给片段（现在只按名称在前端过滤）。
4. 多个词（空格分隔）按 AND 搜索，每个词分别高亮。

**Follow-up (same round)**: CI on macOS caught a flaky `TestCanaryCompareAndDone` — `optimize.nowUTC`
used RFC3339Nano, which drops trailing zeros, so `created_at` compared as text could put
"…:14.1Z" after "…:14.12Z" and the canary's own runs fell before its start. Timestamps there are
now fixed width (`TestNowUTCSortsAsText`). Idea: grep the rest of the repo for RFC3339Nano values
that are compared or sorted as text.

## 2026-10-28 (20:00): daily times survive daylight saving — once a day, every day

Category: **correctness / cross-platform scheduling** (the last rounds were search UI, disk usage
and run-page features). Idea "DST gap / repeated-hour warning in the cron preview" (10-26 20:00,
10-27 00:05) turned out to hide two real bugs in robfig/cron, which the scheduler, the preview,
Home's "next 24 hours" and the budget estimate all used directly:

- clocks forward: "30 2 * * *" in America/New_York had no run at all on 2026-03-08;
- clocks back: "0 1 * * *" ran twice on 2026-11-01 (01:00 EDT and 01:00 EST) — twice the cost;
- zones with a 30-minute shift (Australia/Lord_Howe): robfig skipped whole days for *every*
  daily time around the change (its DST handling assumes one-hour steps).

Asia/Shanghai has no DST, so nothing changes there; it matters as soon as the scheduling
timezone (Settings › General) is a DST zone, on any OS (Windows uses the embedded tzdata).

**Done**

- `internal/scheduler/dst.go`: `NextIn(sched, from, loc)` matches cron fields against the wall
  clock (robfig walks a UTC copy, which has no DST) and resolves each matching wall time to real
  instants. Rules as in croner: a **fixed-time** job (one minute and one hour) whose time doesn't
  exist runs once when the clock has jumped (03:00), if still the same day; a time that occurs
  twice runs only on the first pass. **Interval** jobs (`*/15`, hourly, `9-17`) skip times in
  the gap and run on both passes of the repeated hour, so the spacing stays even (identical to
  robfig in whole-hour zones; a second walk from the fall-back edge finds the later pass).
  `@every` and `CRON_TZ=` schedules are left to robfig.
- `Scheduler.NextRun` (due runs, missed-run catch-up, `Realign`) goes through it, so stored next
  runs that the old code put on a duplicate or skipped day are corrected at start-up by the
  existing realign. Home's upcoming list and the budget "runs per day" estimate use it too (the
  10-27 idea "route through Sched.NextRun").
- `NextDSTNote`: the preview answer carries `dst` {kind gap / skip / fold, date, wall, at} for
  the first change within a year. The schedule editor shows one quiet amber line under the
  next runs, e.g. "夏令时：3/14周日 没有 02:30（时钟拨快），当天改在 03:00 运行" or "11/1周日 的
  01:00 会出现两次（时钟拨慢），只运行一次"; the rule and the zone are in the tooltip. Task detail's
  next-run tooltip adds the same sentence. zh-CN and en.
- Tests: `TestNextInDST` (gap, weekly gap, fold, created on either pass, hourly both passes and
  gap, interval in gap, Lord Howe ±30 min), `TestNextInOncePerDay` (9 fixed times × 5 zones ×
  2 years: exactly one run per calendar day; interval schedules equal robfig over 3000 steps),
  `TestNextDSTNote`, `TestSchedulerNextRunDST` (UTC from, as read from the database),
  `TestSchedulerPreviewDSTNote`, `TestRunsPerDayDST`, `TestSchedulerDSTUI`.
- Shots: `/workspace/tidebot-shots/2026-10-28-schedule-dst-1024x655.png` (gap, tooltip open),
  `…-schedule-dst-fold-1024x655.png` (fold; the list shows 11/1 01:00 once), and `-en`.

**Inspiration**

- Hexagon/croner `src/croner.ts` (`_findOccurrence` / `_walk` / `_runAt`: walk the wall clock,
  resolve each match as single / ambiguous / gap; fixed-time jobs run the first pass of a repeat
  and at the gap end if on the same day, interval jobs both passes and skip the gap; a second walk
  from the fall-back edge when the reference is on the first pass) and `src/pattern.ts`
  (`isFixedTime`). Cross-checked with cuu508/cronsim (healthchecks' cron library,
  `cronsim/cronsim.py`, `fixup_tz` handling). Ideas only, no code copied.

**Learned**

- robfig/cron's DST handling only works for one-hour shifts; walking the wall clock in UTC and
  resolving instants afterwards is simpler and correct for any offset change.
- Go's `time.Date` picks one side for a missing or doubled local time without saying which;
  `Time.ZoneBounds` (Go 1.19+) gives the transition instants needed to tell them apart.
- "Fixed time" must be decided per expression: an hourly job that ran twice in the repeated hour
  is right, a daily one is a bug.

**Ideas for later**

1. Per-task timezone (n8n has one per workflow), with the note in that zone.
2. Mark the adjusted time in the preview list itself (small "夏令时" tag on that row).
3. A notification the day before a change for tasks whose time moves ("明天 02:30 的任务改在 03:00").
4. Show the next change for the scheduling timezone in Settings › General's timezone tooltip.

## 2026-10-29 (00:05): task list, Home and spend page stay fast with a long run history

Category: **performance** (the last rounds were DST correctness, search UX, log compression,
prompt correctness and features; the last performance round was 10-26 08:40). Measured on the
demo server with 50 000 runs and ledger rows (5 tasks): `GET /api/tasks` and `/api/dashboard`
took ~450 ms each, `/api/runs/counts` 47 ms, `/api/spend/breakdown?range=all` 300 ms — the
task list and Home re-poll these, and the spend page loads `/api/tasks` first. A task every
15 minutes reaches 35 000 runs in a year.

**Done**

- Last N runs per task (task list strip, Home heartbeat bars) — `recentBeats`: each task reads its
  newest N entries of `idx_runs_task_created` (`r.rowid IN (SELECT rowid … WHERE task_id = t.id
  ORDER BY created_at DESC, id DESC LIMIT ?)`) instead of `ROW_NUMBER() OVER (PARTITION BY
  task_id)` over `SELECT r.*`, which numbered and copied every run ever made (prompt and final
  answer included) to keep 10. Same rows and order (ties by id); Home's bars now also break ties
  by id. `/api/tasks` 450 → 1.4 ms, `/api/dashboard` 480 → 2.4 ms.
- `/api/runs/counts` joins tasks only when there is search text (the only use of the task name):
  the count comes from `idx_runs_status` alone, 47 → 4 ms.
- `/api/spend/breakdown`: sums the ledger first, then looks up the ≤ 50 task names; runs are
  joined only for model / provider keys (older ledger rows without them); "all" no longer walks
  the day index; the chart series sums only the last 90 days (all it can show). 300 → 170 ms.
- Tests: `TestRecentBeatsMatchesWindow` (1 500 runs in random order with equal timestamps: same
  result as the old window query for 1 / 10 / 20 / 400, plan uses the index and never scans
  runs), `TestTaskListAndDashboardHistory`, `TestRunCountsHistory` (no-search counts = table,
  task-name search still matches), `TestSpendBreakdownHistory` (every range × key equal to the
  old one-pass query; series within 90 days).
- No UI change, no new strings, no migration.

**Inspiration**

- louislam/uptime-kuma `server/client.js` (`sendHeartbeatList`: per monitor `ORDER BY time DESC
  LIMIT 100` on the `(monitor_id, time)` index from `db/old_migrations/patch-improve-performance.sql`;
  `sendHeartbeatLists`: narrow column list, join on the picked ids instead of whole rows). Ideas
  only, no code copied.

**Learned**

- In SQLite a window function over `SELECT *` materialises every column of every row before the
  outer `rn <= N`; the cost grew with the size of prompts and answers, not just the row count.
- `rowid IN (correlated LIMIT subquery)` gives a per-group top-N that stops early on an index —
  the rowid is part of every index entry, so the inner query never touches the table.
- modernc.org/sqlite is ~2–3× slower than the C library on the same plan; measure through the
  server, not only with the Python sqlite3 module.

**Ideas for later**

1. Global search (`/api/search`, ~140 ms at 50 000 runs) and `/api/runs/counts?q=` (~130 ms) scan
   every prompt: an FTS5 table over prompt / error (trigram tokenizer for Chinese) would make both
   index lookups.
2. Keep a per-day rollup of the ledger (like Uptime Kuma's `stat_daily`) so "all time" spend is a
   sum of a few hundred rows.
3. A `scripts/bench-history.sh` that seeds N runs into the demo server and prints endpoint
   timings, run before each weekly release to catch regressions.
4. Retention's "keep the last N runs per task" (`internal/app/system.go`) still uses a window
   query; it only selects ids, but could use the same per-task index read.

## 2026-10-29 (04:00): tasks carry tags — the list filters and searches by them

Category: **feature / UX** (the last rounds were performance, DST correctness, search UX, log
compression and prompt correctness). With a dozen tasks the list had only status and skill to
narrow it; nothing grouped "daily reports" or "client A" together.

**Done**

- Migration `017_task_tags.sql`: `task_tags(task_id, tag, pos)`, primary key per task and tag,
  index on tag. Archived tasks keep theirs but are never listed or suggested.
- `internal/webui/task_tags.go`: tags are trimmed, inner spaces folded, a leading `#`/`＃`
  dropped, duplicates removed without case (first spelling wins), max 8 × 24 characters, no
  commas or control characters. A tag typed in another case joins the spelling already in use
  ("daily" → "Daily"). Parameterized SQL, one transaction per save.
- API: the task form carries `tags` (left out = unchanged, so older pages and agentctl don't
  wipe them; `[]` clears); `/api/tasks`, the detail and `/form` answer with them (list: one
  query for all tasks); `GET /api/tasks/tags` → tags in use with counts; batch actions
  `add_tag` / `remove_tag`; duplicate copies tags; export / import carry them.
- WebUI: chip input in the task form under the prompt (Enter, comma or Tab adds, Backspace on an
  empty box removes the last, × removes one, IME composition left alone, Enter never submits),
  tags already in use offered underneath with their counts in the tooltip. Task list: up to two
  chips beside the name (+N with the rest in the tooltip); clicking one filters, a "全部标签"
  menu (only when tags exist) does the same, the address keeps `?tag=`; the search also matches
  tag names; the batch bar has "标签" (add to / remove from the selected tasks, in-app dialog).
  Task page: chips after the created/updated line, each links to the filtered list. Hue from an
  FNV-1a hash of the lowercased name into six quiet sand-theme colours — same on every page and
  OS, no colour picker. Toolbar search box now shrinks (140–240 px) so search, status chips,
  skill and tag menus stay on one row at 1024 px in both languages. zh-CN and en.
- Tests: `TestNormalizeTags`, `TestTaskTagsAPI` (create / keep / clear, case joins, list, detail,
  form, in-use counts, batch add / remove / empty, duplicate, export → import),
  `TestTaskTagsUI` (wiring, strings, no native dialogs, escaping, hue spread via node).
- Shots: `/workspace/tidebot-shots/2026-10-29-task-tags-list-1024x655.png`, `…-filter-…`,
  `…-form-…` and the `-en` variants.

**Inspiration**

- louislam/uptime-kuma `src/components/TagsManager.vue` (tags picked from the ones in use, a
  name in another case is "already exists"), `src/components/Tag.vue` (small chip, optional ×),
  `src/components/MonitorList.vue` (search text also matches tag names; filter by tags). Ideas
  only, no code copied; tidebot drops colours and values to keep it one field.

**Learned**

- A string hash with multiplier 31 is useless modulo 6 (31 ≡ 1), the "hue" became the sum of the
  character codes and most CJK pairs landed on the same colour; FNV-1a spreads them.
- Optional pointer fields (`*[]string`) keep "left out" and "cleared" apart, which matters for
  agentctl and older open pages that PUT the form without the new field.

**Ideas for later**

1. Filter runs and spend by tag (spend breakdown "by tag").
2. Several tags in the filter at once (Uptime Kuma allows any-of).
3. Rename / merge a tag everywhere from a small "manage tags" list in Settings.
4. `agentctl tasks create --tag` and tags in the global ⌘K search.

## 2026-10-29 (08:00): shortcuts speak each OS — ⌘K on a Mac, Ctrl+K elsewhere, and only that

Category: **cross-platform / keyboard** (the last rounds were tags (feature / UX), list
performance and DST correctness; the last cross-platform round was 10-28 20:00). Three
differences showed up across macOS, Windows and Linux: the inline editor said "Ctrl+Enter 保存"
on a Mac, quick run's tooltip read "⌘+Enter", sort hints said "Alt" where a Mac keyboard says
⌥; the palette also opened on Ctrl+K on a Mac (that is "delete to end of line" in every macOS
text field) and on Ctrl+Alt+K on Windows (AltGr+K on Polish / German layouts); and the
single-letter shortcuts (j / k, g h, n t, r / e / o, x) did nothing with Caps Lock on or a
Russian / Greek layout.

**Done**

- `app.js` key helpers next to the IME guard: `KB_MAC` (one platform check, `userAgentData`
  then `navigator.platform` then the UA; replaces three copies of the `navigator.platform`
  regex), `keyLabel("Mod+Enter")` → "⌘Enter" on a Mac / "Ctrl+Enter" elsewhere (⌘ ⌥ ⇧ ⌃
  written together on a Mac, `Ctrl+` `Alt+` `Shift+` elsewhere; `aria` gives Command / Option /
  Control for screen readers), `kbdHtml()` (one `<kbd>` per key of a sequence, "g h" → two),
  `modKey(e)` (⌘ alone on a Mac, Ctrl alone elsewhere, never with Alt), `submitKey(e)`
  (⌘ or Ctrl + Enter on every OS — neither gives it a meaning in a text box, and earlier hints
  taught Ctrl+Enter), `kbLetter(e)` (letters by meaning: Caps Lock lowercased, Shift kept,
  a non-Latin character falls back to `e.code` KeyJ → j).
- Topbar search badge, shortcuts dialog (new row "⌘Enter / Ctrl+Enter: save or run from a
  text box"; reorder shown as ⌥← / ⌥→), quick run tooltip, inline editor hint, Buttons and
  providers sort hints now go through `keyLabel`. The four strings take `{k}` in zh-CN and en;
  zh-CN also gets full-width punctuation there.
- Palette: `modKey` + `kbLetter` (⌘K on a Russian layout still opens it). Global and list
  keys use `kbLetter`.
- Tests: `TestPlatformKeys` (wiring; no `navigator.platform` outside `KB_MAC`, no hard-coded
  "⌘ K" / "Ctrl K", no modifier names in either dictionary; node: labels Mac / PC / ARIA,
  chords, sequences; modKey on both OSes incl. AltGr and the Windows key; submitKey; kbLetter
  for Caps Lock, Shift, Russian, Greek, French digit row, punctuation). `TestListKeyboardCursor`
  and `TestQuickRunMemory` follow the helpers.
- Shots (macOS UA zh-CN / Windows UA en): `/workspace/tidebot-shots/2026-10-29-shortcuts-mac-zh-1024x655.png`,
  `…-shortcuts-win-en-…`, `…-shortcuts-inline-mac-zh-…`, `…-shortcuts-inline-win-en-…`.

**Inspiration**

- microsoft/vscode `src/vs/base/common/keybindingLabels.ts` (`UILabelProvider`: per-OS
  modifier names and separator — ⌘⌥⇧⌃ with no separator on macOS, "Ctrl+" elsewhere;
  `AriaLabelProvider`: long names "Command", "Option" for screen readers).
- n8n-io/n8n `packages/frontend/@n8n/composables/src/useDeviceSupport.ts` (`isCtrlKeyPressed`:
  metaKey on macOS, ctrlKey elsewhere; `controlKeyText`) and
  `packages/frontend/@n8n/design-system/src/components/N8nKeyboardShortcut/N8nKeyboardShortcut.vue`
  (one key cap per key, ⌥ vs Alt). Ideas only, no code copied.

**Learned**

- "metaKey || ctrlKey" is the common shortcut check and wrong on both sides: it steals
  Control-based text editing on macOS and fires on AltGr (reported as Ctrl+Alt) on Windows.
- `e.key` follows the layout and Caps Lock; `e.code` names the physical key. Shortcuts should
  prefer the meaning and fall back to the position only when the layout has no Latin letter.

**Ideas for later**

1. Show a key hint in more button tooltips ("立即运行 · r", "编辑 · e") with `kbdHtml`, like
   VS Code's "(⌘K)" suffix in hover titles.
2. ⌘/Ctrl+Enter submits every dialog form (task form, provider drawer, AI plugin), with the hint
   on the primary button.
3. ⌘/Ctrl+S in the skill file editor and the task form.
4. Desktop app menu accelerators (macOS menu bar: ⌘, opens Settings, ⌘N new task) wired to the
   same commands.

## 2026-10-29 (12:00): tidebot unreachable — one translated message and a bar that reconnects

Category: **robustness / cross-platform** (the last rounds were keyboard (cross-platform), tags
(feature), list performance and DST correctness). When agentd restarted, was upgraded, or the
laptop woke up with the server-mode page open, each engine reported it its own way and in English
— "Failed to fetch" (Chrome / WebView2), "Load failed" (Safari / WKWebView), "NetworkError when
attempting to fetch resource." (Firefox) — as a red toast per click or an error page, live pages
kept polling, nothing said when it was back, and a failed start fell through to the login page.

**Done**

- `app.js` connection block next to `fail()`: `netFetch()` wraps every fetch to tidebot's own
  endpoints (`apiRaw`, downloads, desktop save, uploads); no answer (TypeError) or a reverse proxy's
  own 502 / 503 / 504 page (not JSON) becomes `err.offline` with `e.offline = true`; our own
  timeout (AbortError) stays a timeout; any answer from tidebot clears the state.
- A short blip shows nothing: the first probe (`GET /api/rev`, 8 s timeout, 401 counts as "back")
  goes out after 1.5 s. If it fails, a pill at the bottom centre says "与 tidebot 的连接已断开 ·
  N 秒后重试" with "立即重试"; retries back off 2, 3, 5, 5, 10, 10, 15, then every 30 s. Disconnect
  time and attempt count are in the tooltip. The bar is built once per outage and only the
  countdown text changes (the button keeps focus, `role=status` announces once, the countdown is
  `aria-hidden`). Fixed position, so the page never shifts; toasts move up while it shows; above
  dialogs and drawers, under tooltips; no animation with reduced motion.
- Hidden tab: the countdown stands still (no requests); coming back, the `online` event and a
  dropped live-log stream (`EventSource` error) all trigger a check. Live pages skip their
  `/api/rev` poll while down.
- Back: "已重新连接" for 2 s, the offline toast closes, the sidebar Claude Code status and the
  bell reload, an error page is routed again, any other page repaints in place — unless a dialog
  is open or someone is typing on the page. A start that failed for lack of connection keeps the
  splash and boots again instead of showing the login page.
- `fail()`: an offline error toasts once, not once per click.
- zh-CN and en (`err.offline`, `conn.*`; the `net.*` keys already belong to the proxy settings).
  Lucide `wifi-off` icon added as `offline`.
- Tests: `TestConnectionBar` (wiring; no raw `fetch()` outside `netFetch`, the probe and the i18n
  loader; CSS; keys and placeholders in both languages; node with a fake clock, DOM and fetch:
  Chrome / Safari / Firefox messages, AbortError, proxy 502/503 vs JSON 503, 500, 401, backoff
  list, blip shows nothing and repaints nothing, bar after a failed probe, countdown, bar built
  once, hidden tab makes no probes, one offline toast, "Retry now", reconnect repaints and hides
  the bar after 2 s, dialog keeps the page, error page re-routed, failed start boots again).
- Shots (real agentd stopped and started again):
  `/workspace/tidebot-shots/2026-10-29-connection-lost-1024x655.png`, `…-connection-back-…` and
  the `-en` variants.

**Inspiration**

- louislam/uptime-kuma `src/mixins/socket.js` (2 s delay before "Lost connection to the socket
  server. Reconnecting…" to avoid noise; `connectCount` to reload data after a reconnect) and
  `src/layouts/Layout.vue` (one `lost-connection` bar instead of per-request errors).
- microsoft/vscode `src/vs/workbench/contrib/remote/browser/remote.ts` ("Attempting to reconnect
  in N seconds…", "Reconnect Now" skips the wait) and
  `src/vs/platform/remote/common/remoteAgentConnection.ts` (growing wait list
  `[0, 5, 5, 10, 10, 10, 10, 10, 30]`). Ideas only, no code copied.

**Learned**

- A fetch that gets no answer rejects with a TypeError whose message differs per engine; the
  type is the only portable signal, and an aborted fetch (our timeout) must be kept apart by name.
- Rebuilding a live region every second makes it unclickable (the button is replaced mid-click)
  and noisy for screen readers; update one text node instead.

**Ideas for later**

1. Show the version agentd came back with, and offer a reload when the static assets changed
   (an upgrade under an open tab).
2. Queue a failed "run now" while offline and offer to send it on reconnect.
3. Desktop app: when the embedded server stops, show the same bar instead of a blank window.

## 2026-10-29 (16:00): success notices only when the answer changed — digest and watch tasks stop repeating themselves

Category: **feature / notifications** (the last rounds were connection robustness, keyboard
(cross-platform), tags, list performance and DST correctness). A daily digest or a "has this page
changed?" task with "notify on success" sent the same message every day even when nothing was
new, so people turned success notices off and missed the days that mattered.

**Done**

- Migration `018_answer_same.sql`: `task_policies.notify_changed` (off by default) and
  `runs.answer_same_as` (id of the earlier run with the same answer).
- `db.AnswerKey` folds every run of whitespace (spaces, tabs, blank lines, CRLF, full-width
  space) into one space; `Store.MarkAnswerSame` compares a succeeded run's final answer with the
  task's previous succeeded run that has one (indexed by `task_id, created_at`, parameterized SQL)
  and stores the match. Always compared, so switching the option on later already knows the last
  answer; failed runs in between don't count; empty answers and the first run never match.
- `app`: after a success, `markAnswerSame` sets `Event.AnswerSameAs` and `Event.Unchanged` (the
  task wants only changes); `EventToMessage` drops the notice for every channel and the bell, the
  desktop shell skips its banner. Failure, approval and budget notices are never held back.
- Task form › 失败与补跑: a third line under 成功时也通知 — 仅在回答有变化时通知, tooltip with the
  rule; the two sub-options grey out (class, not `:has()`, for older WebKitGTK) while success
  notices are off; the folded summary adds 回答有变化才通知. `policy.set`, older pages, imported
  files and agentctl that don't send the field keep the task's choice; export carries it.
- Run page: the final answer card gets a quiet chip 与上次相同 linking to the matching run; the time
  of that run and the whitespace rule are in its tooltip. A run cleaned up since shows no chip.
- zh-CN and en strings. Tests: `TestSuccessNoticeOnlyWhenAnswerChanged`,
  `TestPolicySetKeepsNotifyChanged`, `TestTaskFormNotifyChanged`, `TestRunAnswerSameAPI`,
  `TestNotifyChangedUI`, `TestAnswerKey`; new-task defaults test updated.
- Shots: `/workspace/tidebot-shots/2026-10-29-1600.png` (form, tooltip open) and
  `…-1600-run.png` (chip with tooltip), real agentd with mock Claude at 1024×655.

**Inspiration**

- dgtlmoon/changedetection.io `changedetectionio/processors/text_json_diff/processor.py`:
  `ChecksumCalculator.calculate(text, ignore_whitespace)` and the `previous_md5` comparison — a
  change is "the normalized text's checksum differs from last time", whitespace optionally
  ignored, and only a change triggers a notification. Idea only; we compare the normalized text
  directly (answers are capped at 128 KB) and keep the match on the run for the UI.

**Learned**

- Keeping the comparison result on the run (not only deciding the notice) costs one indexed
  query per success and makes the decision visible afterwards — "why didn't I get a message?" is
  answered on the run page.
- Agents re-wrap the same content; comparing raw text would call almost every run a change.

**Ideas for later**

1. Ignore lines matching a pattern (dates, "generated at …") before comparing, like
   changedetection.io's `ignore_text`.
2. A diff of this answer against the previous one on the run page (line diff we already have for
   skills).
3. Mark runs with an unchanged answer in the task's last-10 strip (hollow dot) and the runs list.
4. "Notify when the answer changed" for failures too: send a failure once, not every retry day.

## 2026-10-29 (20:00): run page compares the answer with last time — changed lines, changed words marked

Category: **UI / reading** (the last rounds were notifications (only when the answer changed),
connection robustness, keyboard (cross-platform), tags, list performance and DST correctness).
"Only when the answer changed" told you *that* a digest or watch task changed, not *what*: you had
to open two runs and compare 100 lines by eye to find "¥1,899 → ¥1,699".

**Done**

- `db.PrevAnswer` (shared with `MarkAnswerSame`): the task's previous succeeded run with an
  answer, created before this one; failed runs and quick runs without a task have none.
- Run detail returns `answer_prev {run_id, at}` (one indexed query, only when the run has an
  answer). New `GET /api/runs/{id}/answer-diff`: `prev`, `same` (equal once whitespace is
  ignored, the notice rule), `added`, `removed`, `lines` (every line of this answer plus the
  removed ones, numbered on both sides).
- `AnswerDiff`: CRLF and trailing spaces don't count; common head and tail are cut first and the
  existing Myers `LineDiff` runs only on the middle; more than 1000 changed lines are shown as
  replaced (`coarse`) so a rewritten 128 KB answer can't make the quadratic-memory trace explode.
- Word marks: the removed and added lines of each change are paired (first with first …) and
  diffed again by token — words, numbers like `1,299.50` as one token, each Han / kana / Hangul
  character on its own, whitespace runs; a pair with no word in common keeps only the line
  colour. Segments always join back to the exact line.
- Answer card: a third choice 对比上次 next to 预览 / 源码 only when there is an earlier answer
  (its time in the tooltip); remembered like the other two, falls back to preview elsewhere;
  ←/→ cycle all three. The diff loads on first use and is cached for redraws. Summary row
  (+N −M · link to that run, time in the tooltip; "only spaces and line breaks differ" or "large
  change" when it applies) stays at the top while the body scrolls inside the card. Unchanged
  stretches of 4+ lines fold to "展开 N 行未改动的内容" (3 lines of context) and open in place
  without losing the scroll position. Everything escaped; line numbers coerced to numbers.
- zh-CN and en strings. Tests: `TestAnswerDiff` (pairs, number and CJK tokens, trailing spaces,
  CRLF, coarse path, segments rejoin), `TestAnswerDiffAPI` (prev skips failed runs, quick runs and
  first answers, 404, whitespace-only = same, GET only), `TestAnswerDiffUI` (wiring, CSS, keys and
  placeholders, node: folding, opening a fold, short stretches not folded, escaping, empty/same
  states); answer/prompt UI tests follow the new `ansMode(r)`.
- Shots (real agentd + mock Claude, 1024×655):
  `/workspace/tidebot-shots/2026-10-29-2000-answer-diff-1024x655.png` and `…-en-…`.

**Inspiration**

- dgtlmoon/changedetection.io `changedetectionio/diff/__init__.py` (`render_nested_line_diff`:
  changed line pair keeps the line colour, changed tokens get a darker mark; a line with nothing
  in common is shown whole) and `changedetectionio/diff/tokenizers/natural_text.py` (words and
  whitespace as tokens). Idea only; our tokenizer also keeps numbers whole and splits CJK by
  character, and the diff reuses tidebot's own Myers implementation.

**Learned**

- Myers' trace costs O(D·(N+M)) memory; cutting the common head/tail first and capping the middle
  keeps the worst case at a few MB while typical answers (a few changed lines) stay exact.
- Word marks only help when the two lines share something; marking a fully rewritten line just
  paints it twice.

**Ideas for later**

1. Compare with any earlier run (picker of the task's last successful runs), not only the last one.
2. Ignore lines matching a pattern (dates, "generated at …") in both the diff and the notice rule.
3. Put the changed lines (not the answer's first lines) into the success notice when the task
   notifies only on change.
4. Side-by-side view on wide windows.

## 2026-10-30 (00:00): spend page — "by tag" shows what each group of tasks costs

Category: **cost / budget** (the last rounds were answer diff (reading), notify-only-on-change,
reconnect, cross-platform shortcuts, tags, list performance and DST). Tasks got tags yesterday,
but the spend page could only split by task, model or provider: "how much do my 日报 tasks cost
this week" meant adding up rows by hand.

**Done**

- `GET /api/spend/breakdown?by=tag`: the ledger joined to `task_tags`, grouped by tag without
  case (`COLLATE NOCASE`, same rule as the form). A run of a task with two tags counts under both
  (LiteLLM's spend per request tag does the same); untagged tasks and quick runs share one `''`
  row, so nothing drops out. Every row now carries `tasks` (distinct tasks behind it).
- The tag rows overlap, so their sum is not the total: in tag mode `total_usd` and
  `estimated_runs` are read from the ledger itself, and `overlap` says whether the rows add up
  to more. Range, picked day, the chart and the 估算 badge work as on the other tabs.
- Spend page: a fifth tab 按标签 / By tag, shown once any task has a tag (or the address has
  `by=tag`), kept in the address like the others. Each tag is its colour chip and links to the
  task list filtered by it (`#/tasks?tag=…`), "N 个任务" in the tooltip; the untagged row is
  muted text with "没有标签的任务和临时运行" in its tooltip. When rows overlap, an ⓘ next to 占比
  explains that shares can add up past 100 %. Each share bar stays "this tag ÷ total".
- zh-CN and en strings. Tests: `TestSpendBreakdownByTag` (case-folded tag, overlap, total from the
  ledger, untagged + quick run row, task counts, other tabs `overlap=false`, bad `by` → 400),
  `TestSpendByTagUI` (wiring, i18n keys).
- Shots (real agentd + mock data, 1024×655):
  `/workspace/tidebot-shots/2026-10-30-0000-spend-by-tag-1024x655.png` and `…-en-…`.

**Inspiration**

- BerriAI/litellm `litellm/proxy/spend_tracking/spend_management_endpoints.py`
  (`get_spend_by_tags` / `ui_get_spend_by_tags`: `jsonb_array_elements_text(request_tags)` so a
  request is counted once per tag, sorted by spend, with a request count per tag). Idea only; we
  also keep an untagged row (LiteLLM leaves untagged spend out) and a separate total so the
  percentages stay honest.

**Learned**

- Any "group by a many-to-many label" breaks the "rows sum to the total" assumption the UI made;
  the total has to come from the base table and the UI has to say the shares overlap.
- `COUNT(DISTINCT task_id)` ignores NULL, which is what we want: quick runs aren't tasks.

**Ideas for later**

1. Budgets per tag (daily / monthly cap for everything tagged 监控), next to task and global.
2. Tag column in the spend CSV export (all tags of the run's task, joined).
3. Pick a tag on the spend page to narrow the "by model" / "by task" tabs to it.
4. Show the week's spend per tag as a tooltip on the task list's tag filter menu.

## 2026-10-30 (04:00): Settings › Security lists signed-in devices — sign one out, old desktop sessions cleared

Category: security / settings UX.

**Done**

- The "会话" row in Settings › Security only said "signed in on this browser", plus a "sign out others
  (n)" button whose count also included sessions the desktop app left behind on every launch (each
  launch made a new local session; only that process ever knew its id). It is now **已登录的设备 /
  Signed-in devices**: one row per signed-in browser or desktop window, this window first with a
  "本窗口" pill, then by last activity. Each row: icon (browser / phone / desktop), "Chrome 130 ·
  macOS", "最近活动 12 分钟前" (relative, full date in its tooltip); sign-in time, address (loopback
  shown as 本机) and expiry sit in the name's tooltip. Every other row has a sign-out button behind
  the in-app confirm dialog (desktop rows say the window signs itself back in); the list and the
  "sign out others" count repaint in place, no page re-render.
- Migration 019: `sessions.client`, `sessions.os`. At sign-in the User-Agent is read into a browser
  name + major version and an OS name (`auth.ParseUA`: Edge / Opera / Samsung / Vivaldi / Yandex /
  Firefox / Chrome / Safari / curl; iOS / iPadOS / Android / ChromeOS / Windows / macOS / Linux). Only
  those fixed names and digits are stored, never the raw header. Desktop sessions get the host OS.
- `GET /api/auth/sessions`, `POST /api/auth/sessions/signout {id}` (session + CSRF, 1 KB body cap);
  `/api/settings` carries the list so the page paints in one go. Rows are addressed by a handle
  (truncated SHA-256 of the session id with a label); the session id never leaves the server, and a
  raw id is not accepted as a handle. The current window can't be ended from the list (400 `current`,
  sign out is the button for that); an unknown or already-ended handle is 404 `gone`.
- The desktop app drops the sessions of its earlier launches when it starts (`PruneLocalSessions`,
  same origin only: `desktop` for the in-process bridge, `desktop-loopback` for the fallback). The
  listing also deletes expired rows on the way.
- zh-CN and en strings. Tests: `TestParseUA`, `TestSessionListSignOutAndPrune` (auth),
  `TestSignedInDevices` (UA parsed at login, no session id in the answer, CSRF, current refused,
  sign-out ends the session, 404 after, 405), `TestDesktopPrunesOldLocalSessions`,
  `TestSignedInDevicesUI` (wiring, confirm dialog, i18n keys).
- Shots (real agentd + mock data, 1024×655):
  `/workspace/tidebot-shots/2026-10-30-0400-signed-in-devices-1024x655.png`, `…-confirm-…` and `-en`.

**Inspiration**

- immich-app/immich `web/src/routes/(user)/user-settings/DeviceList.svelte` (current device on top,
  other devices below, per-device log out after a confirm, "log out all devices"),
  `web/src/lib/components/user-settings-page/DeviceCard.svelte` (OS icon, "OS • browser", last seen
  as relative time) and `server/src/dtos/session.dto.ts` (`deviceType` / `deviceOS` stored per session,
  `current` flag). Idea only; we store just parsed names, address rows by a hash instead of the id, put
  the dates and address in a tooltip and clean up the desktop app's own leftovers.

**Learned**

- Every desktop launch created a 7-day session that nothing could use again; they inflated "sign out
  others (n)" for people who only use the app. Sessions minted per process need cleaning when the
  next process starts, not only when they expire.
- A list of sessions must not expose the cookie value: a derived handle is enough to address a row.

**Ideas for later**

1. Show where an unfamiliar sign-in came from in a notification ("新设备登录：Edge 130 · Windows，
   192.168.1.40"), opt-in, like GitHub's new-device email.
2. Name a device ("办公室电脑") so the list reads better than the browser name.
3. Sign-in history (successful and failed attempts from `login_attempts`) under the device list.
4. Shorter session lifetime option (1 day / 7 days / 30 days) in the same section.

## 2026-10-30 (08:00): ⌘/Ctrl+Enter confirms any dialog or drawer — from whichever field has focus

Category: UX / keyboard (all dialogs at once, same on macOS / Windows / Linux, desktop and browser).

**Done**

- Before, ⌘/Ctrl+Enter only worked in the quick-run prompt and inline edits; in the task form,
  provider drawer, notification channel form, confirm dialogs and the rest you had to reach for the
  mouse or Tab to the button. Now `modal()` and `openDrawer()` both call `dialogKeys(box)`: ⌘Enter on
  a Mac, Ctrl+Enter elsewhere (the existing `submitKey`) presses the dialog's main button from any
  field, textareas included.
- Which button: when the focus is inside a form, that form's primary submit (`requestSubmit(button)`,
  so browser validation and the form's own submit handler run exactly as on click), else the form's
  last usable submit; outside a form, the last enabled `.btn.primary` in a footer (`.actions`,
  `.drawer-foot`); a red `danger-solid` confirm counts only when there is no primary. Disabled,
  hidden, `aria-busy` and off-screen buttons are skipped, so "type the name to delete" still guards.
- Not taken: while the unsaved-changes bar asks, while an input method is composing
  (`isComposing` / keyCode 229 — Chinese / Japanese candidates), when a field already handled the key
  (`defaultPrevented`: quick run, model picker), on Alt / AltGr. Auto-repeat is swallowed so holding
  the keys does not create two tasks. A dialog stacked over a drawer handles it first and stops it.
- The main button's tooltip says so: "在任意输入框按 ⌘Enter 也可确认" / "Ctrl+Enter from any field";
  a button that already has a tooltip gets " · ⌘Enter" appended, one that already names the key is left
  alone. Added on first hover / focus, so buttons drawn later get it too; `aria-keyshortcuts` is set
  for screen readers. The footer's right-most tooltip opens leftwards so it stays inside the dialog.
- Shortcut help (`?`) row reworded: "弹窗里从任意输入框直接确认（保存、运行、创建），或保存就地编辑".
- Tests: `TestDialogSubmitKey` (wiring in modal + drawer, i18n, CSS; node run over a stand-in DOM:
  primary submit chosen, Mac ⌘, repeat, plain Enter, AltGr, IME, handled key, discard bar, disabled
  fallbacks, footer only, danger only without a primary, nothing to press, tooltip text per OS).
  Checked in Chrome at 1024×655: Ctrl+Enter / ⌘Enter in the new-task prompt creates the task and
  opens it; Ctrl+Enter in the provider drawer saves.
- Shots: `/workspace/tidebot-shots/2026-10-30-0800-dialog-mod-enter-mac-1024x655.png`,
  `…-en-win-1024x655.png`.

**Inspiration**

- langgenius/dify `web/app/components/app/create-app-modal/index.tsx` (`useHotkey('Mod+Enter')` with
  the dialog content as target, `event.isComposing` / `defaultPrevented` / `repeat` checks, enabled only
  while the create button is), same pattern in `app/create-from-dsl-modal/index.tsx` and
  `snippets/create-snippet-dialog.tsx`. Idea only: Dify wires it per dialog and prints the keys inside
  the button; we do it once in the shared dialog/drawer code and keep the key in the tooltip.

**Learned**

- Wiring the shortcut in the shared modal / drawer is what makes it trustworthy: per-dialog wiring
  always leaves a few dialogs where the key does nothing.
- `requestSubmit(button)` rather than `button.click()` for forms: the submitter is passed (the provider
  drawer's "save" vs "save & test" read `data-mode` from it) and validation runs.

**Ideas for later**

1. ⌘/Ctrl+S in the skill file editor and the task form (save without closing).
2. Show the key on the button itself in wide dialogs (a faint `kbd` like Dify), tooltip-only at 1024.
3. Desktop menu accelerators (⌘, Settings, ⌘N new task) wired to the same commands.
4. Key hints in more button tooltips ("立即运行 · r", "编辑 · e").

## 2026-10-30 (12:00): UI redesign — Graphite by default, three themes with light and dark

**Done**

- **Design tokens.** Every colour in `styles.css` now comes from a token. The palettes are
  generated by `scripts/gen-themes.py` into the `@themes` block, so a theme is one table,
  not a hunt through 3,000 lines. Tooltips, toasts, overlays and tag colours use tokens
  too, so dark palettes stay legible.
- **Three themes, each light and dark:** 石墨 Graphite (default: white, near-black primary
  button, indigo accent), 潮汐 Tide (the old blue-green, calmer) and 午夜 Midnight (dark
  first, amber accent). Settings › 通用 › 外观 has swatch cards and a colour mode
  segment (跟随系统 / 浅色 / 深色).
- **No flash on load.** The choice is saved on the server (`/api/settings/appearance`,
  whitelisted values only) and written onto `<html>` when index.html is served; "follow
  system" is a CSS media query, so nothing waits for a script. The desktop window is
  painted with the theme's background before the webview loads (macOS, Windows, Linux),
  and again once the OS dark-mode flag is known.
- **Icons stay colourful** in every theme: sidebar and settings nav icons, quick-action
  tiles, button cards and table row icons each get a hue (tuned per theme and mode).
- **Structure:** sidebar 208, nav items 32, a 48 top bar that carries the page title or
  breadcrumb, settings sub-nav 168, 40px table rows, one switch / select / segmented
  style. Cards are hairline groups with dividers instead of boxes in boxes. Home: a stat
  strip (no truncated numbers), a quick-action bar, recent-health rows per task and a
  "next 24 hours" column. About: a version header, short links with an external icon
  (full URL in the tooltip).
- Ideas borrowed (no code or assets): Linear and Raycast (graphite neutrals, density),
  Vercel/Geist (hairline groups), GitHub Primer (colour mode: system / light / dark).

**Later**

1. README screenshots: retake with the release on Friday (11/6).
2. Theme toggle in the command palette.
3. Check the pre-paint window colour on real macOS, Windows and Linux desktops (so far it
   is only compiled and checked in CI).
4. A high-contrast variant for each theme.

## 2026-10-30 (12:30): command palette changes the theme — moving previews it, Enter keeps it

Category: UX / interaction (the palette, all three themes, same on macOS / Windows / Linux,
desktop and browser). The last rounds were the UI redesign and ⌘/Ctrl+Enter in dialogs.

**Done**

- ⌘K / Ctrl+K › 「切换主题…」 / "Change theme…" opens a page of its own: three themes (a small
  split swatch: the theme's background and accent, in the current colour mode) and three colour
  modes (跟随系统 / 浅色 / 深色, colourful icons). The current ones say 「当前」 and the cursor
  starts on the current theme.
- Moving with ↑ ↓ or the mouse repaints the whole window with that look after a 90 ms beat (holding
  ↓ does not repaint every row); nothing is saved. Enter saves it (same `/api/settings/appearance`
  as Settings, toast 「外观已切换：午夜 · 深色」, the Settings swatches follow if open). Esc or
  Backspace on an empty box go back to the command list, closing by clicking outside — both put the
  opening look back. A preview still pending when leaving is dropped. Each item changes one thing
  on top of the opening look, so a mode never carries along a theme that was only hovered.
- The input row shows a 「‹ 外观」 crumb (click to go back, tooltip names Esc / Backspace); the footer
  switches to 预览 / 应用 / 返回.
- First page: typing a name (「深色」, 「午夜」, "dark", "midnight") lists that look directly above
  the commands and applies it on Enter; 「主题」 / "theme" still puts 「切换主题…」 first.
- `applyLook` (repaint only) split out of `setLook` (repaint + save); `lookMark` shared with
  Settings › General. `gen-themes.py` emits the `--pv-*` swatch variables for `.pv-dot` too.
- Tests: `TestPaletteLook` (wiring, `.pv-dot` in light / dark / follow-system blocks for every theme,
  i18n; node run: first-page labels and current marks, each item keeps the other half of the look,
  preview waits and is debounced, back reverts, pending preview dropped, Enter saves + marks +
  toasts and closing keeps it, empty filter shows the opening look). Checked in Chrome at 1024×655.
- Shots: `/workspace/tidebot-shots/2026-10-30-palette-theme-zh-1024x655.png` (Graphite, previewing
  Tide), `…-en-midnight-dark-1024x655.png`.

**Inspiration**

- microsoft/vscode `src/vs/workbench/contrib/themes/browser/themes.contribution.ts`
  (`openQuickPick`: auto-focus the current theme, `onDidChangeActive` previews after a 200 ms
  timeout, `onDidHide` without accept puts `currentTheme` back).
- pacocoursey/cmdk `README.md` "Nested items" (a "Change theme…" page; Escape, or Backspace on an
  empty search, goes to the previous page). Ideas only, no code.

**Learned**

- The preview must repaint without saving, and the revert must run from every exit (Esc, Backspace,
  click outside, choosing another command) — putting it in the palette's single `close` plus the page
  switch covers them all.
- Debouncing the preview matters more than speed: an instant repaint per arrow press makes holding ↓
  flash through every palette.

**Ideas for later**

1. A global shortcut for colour mode (e.g. ⌘/Ctrl+Shift+L) with the same toast.
2. Same palette pages for language and "pause all for…" (1 h / until 9:00 / until resumed).
3. Contrast guard: a test computing WCAG ratios of text / accent / status tokens on their surfaces
   for all six palettes (a quick check found Tide light `text-3` on `bg-sunk` 4.1:1, Midnight
   light accent on `bg` 4.2:1, Graphite / Midnight light `info` on `info-50` 4.2:1).
4. Preview the desktop window's own background during the palette preview (now it follows on save).

## 2026-10-30：用户反馈，下一轮优先处理

- **已读通知要能清掉。** 通知面板里已读的通知一直留着，比如「tidebot 0.1.8 可以更新了」。要能清除已读（单条或全部），已读的不要一直占着「其他」分组。另外通知正文直接显示了 release notes 的 Markdown 原文（`#`、`##`、链接语法），应改成简短摘要，完整内容通过链接查看。
- **设置页要随窗口变宽铺满。** 窗口放大后设置页内容区仍是固定宽度，右侧留了一大片空白。要像其他页面一样自适应宽度（必要时给一个舒适的最大宽度并合理分布），1024×655 下仍保持紧凑。

## 2026-10-30 (17:00): skills tidebot manages stay inside tidebot — never in your project or ~/.claude

**Done**

- **Bug fixed: skills were copied into the task's folder.** A task bound to skills, or a button
  running one, wrote them into `<working folder>/.claude/skills/<name>/`. For a task pointed at
  your own project, the Claude Code you run there yourself would then list tidebot's skills too.
  Now each run stages its skills in tidebot's own `data/skillstage/run-*/`, laid out as a Claude
  Code plugin (`.claude-plugin/plugin.json` + `skills/<name>/`), loads it with `--plugin-dir`
  (plus `--add-dir` on the stage's `skills/` so a skill's own files can be read) and deletes it
  when the run ends. Leftover stages and old `data/button-*` scratch folders are removed at start.
- **Skills actually load now (P0).** Runs are `--bare`, which skips `.claude/skills` discovery in
  the working folder, so the old copies were never loaded at all. Checked with Claude Code
  2.1.301 against a local fake API: `--bare` + cwd `.claude/skills` → the skill is not in the
  init `skills` list and `/name` goes to the model as plain text; `--bare` + `--add-dir <dir with
  .claude/skills>` loads it but not together with `--restricted`; `--plugin-dir` loads it with
  `--bare --restricted` and `/tidebot:<name> args` expands the skill with `$ARGUMENTS`.
  Buttons invoke the skill as `/tidebot:<name> <prompt>`. `--bare` has no Skill tool, so a task's
  bound skills (any number) are attached with `--append-system-prompt-file` (a file in the stage;
  older Claude Code < 2.1: `--append-system-prompt`, 16 KB cap).
- **Claude Code's own state for tidebot runs stays in tidebot's folder.** Claude Code writes
  `~/.claude.json` (incl. `skillUsage`), `~/.claude/sessions` and `~/.claude/projects/<dir>/*.jsonl`
  on every run. Runs now get `CLAUDE_CONFIG_DIR=<data>/claude-config` and (2.1+)
  `--no-session-persistence`: with a fake HOME the home folder is byte-for-byte unchanged after a
  real Claude Code run. `--bare` never reads the owner's login, so nothing changes for auth.
- **One-time cleanup of copies older versions left.** At start, for every folder a task ran in
  (its own folder and every `workspace_dir` any task version named), `<dir>/.claude/skills/*` is
  removed only when its files are exactly one stored skill version (same paths and SHA-256, nothing
  extra, no symlinks); an empty `.claude/skills` / `.claude` left behind goes too. Edited copies and
  your own skills stay. Every decision is logged ("legacy skill cleanup: removed / kept"). Marked
  done in settings (`skills.legacy_cleanup_v1`); an unreadable folder makes it retry next start.
- Stage paths from the store must be local (`filepath.IsLocal`); `../` in a stored path is refused.
- **Audit:** no code writes `~/.claude`, `~/.claude.json`, a project's `.claude/settings*.json`,
  `.mcp.json` or `CLAUDE.md` (`guard.ScanWorkspace` only reads them). The hook settings
  (`data/guard-settings.json`), plugin MCP config (`data/mcp-plugins*.json`), skills and system
  prompt file are all in tidebot's data folder and passed as flags.
- Tests: `TestTaskSkillsStayOutOfUserFolders` (snapshot of a project with CLAUDE.md, .mcp.json,
  .claude/settings*.json and its own skill, and of a fake HOME with ~/.claude: unchanged after a
  task run; every path flag points into tidebot's data; stage gone; CLAUDE_CONFIG_DIR set),
  `TestButtonSkillRunInvokesStagedSkill`, `TestPurgeSkillStages`,
  `TestCleanLegacySkillCopiesInTaskWorkspaces`, skillstore `TestStageWritesPluginLayout`,
  `TestStageRejectsUnsafePaths`, `TestCleanLegacyCopies`.

**Learned**

- `claude --help` (2.1.301): `--bare` "skip[s] hooks (those defined in settings …)". Verified: a
  PreToolUse hook passed with `--settings` runs without `--bare` and does **not** run with it. So
  tidebot's guard hook is not enforced in its (always `--bare`) runs; what holds today is
  `--restricted` (no Bash/code tools, file tools confined to the working folders) and
  `--allowedTools` / `--disallowedTools`. New run modes must not rely on the hook.
- Under `--bare` the tool set is Bash, Edit, Read (Edit, Read with `--restricted`); `--tools`
  can't add Write/Grep/Glob/Skill there.

**Ideas for later**

1. Guard without the hook: decide whether runs drop `--bare` (with `--setting-sources ""`,
   `--strict-mcp-config` and the isolated config dir) so the PreToolUse hook works again, or move
   the rules into `--disallowedTools` patterns. Needs its own check of what non-bare loads.

## 2026-10-30 (17:45): Run dialog — run a skill in a folder you pick

**Done**

- **One "Run" dialog instead of Quick run.** Home, the command palette and every row on the
  Skills page open it. Skill and folder are both optional: no skill and no folder is the old
  quick run; a skill gets your prompt as its arguments (`/tidebot:<name> <prompt>`).
- **Folder + permission.** Read-only by default (`--disallowedTools Edit,Write,MultiEdit,
  NotebookEdit,Bash,PowerShell`, not the hook, see the 17:00 entry). "Can edit" changes the
  folder itself; one edit run per folder at a time (409 `busy`). The status pill shows the git
  branch and the number of uncommitted changes; switching to "Can edit" in a dirty repo warns
  to commit or stash first.
- **Folder rules.** Symlinks are resolved first, then the real path is checked: `/`, system
  folders (`/etc`, `/usr`, `C:\Windows`, Program Files…), `~/.ssh`, `~/.aws`, `~/.gnupg`,
  `~/.claude`, `~/.config/gh`, `~/.kube`, `~/.docker` and the like, any folder that contains
  one of them (e.g. your home) and tidebot's own data folder are refused, server-side.
- **Auto-filled.** Picking a skill fills the folder, permission and provider it last ran
  with (only into fields you haven't touched); recent folders are one click.
- **Runs say what ran.** A skill run is titled by the skill (`code-review #475E`), the status
  card reads "tidebot · Read-only", details list skill, version, folder and permission; edit &
  rerun and "save as task" carry them over.
- API: `POST /api/runs/quick` takes `skill_id`, `version_id`, `workspace`, `mode`
  (login + CSRF); `GET /api/runs/defaults?skill_id=`; `workspace-check?mode=run` returns the git
  state without touching the repo (`GIT_OPTIONAL_LOCKS=0`, fsmonitor/untracked cache/hooks off,
  2 s timeout). Migration 020 adds `runs.skill_id`, `skill_version_id`, `run_mode`.
- Fixed: form selects had lost their chevron (`.field select` reset the background image).

**Learned**

- Claude Code's own run view puts what and where above everything else; at 1024×655 the run
  page only has the status card above the fold, so folder and permission go there.

**Ideas for later**

1. Folder browser served by agentd for the browser/Docker case (today: type a path, or the
   desktop picker).
2. `{{var}}` fields from a skill's arguments, so a skill can ask for its inputs.
3. "Changed files" panel after an edit run (git diff against the start), with undo.
4. `agentctl skills run`, "save as button" from a run, and a version picker in the dialog.
5. `git status` still runs a repo's configured filter drivers; consider `-c filter.*` overrides
   or reading the index directly.

## 2026-10-30 (18:00): does CLAUDE_CONFIG_DIR sign a Claude subscription out? — no

**Checked**

- Claude Code keeps a `claude login` under its config dir: `<config>/.credentials.json` on
  Linux/Windows; on macOS a keychain item `Claude Code-credentials`, suffixed with
  `-<sha256(config dir)[:8]>` once `CLAUDE_CONFIG_DIR` is set. So a run that used the login
  and got a new config dir would be signed out.
- tidebot runs never use that login. Every run is `--bare` (since 2026-10-16), where "Anthropic
  auth is strictly ANTHROPIC_API_KEY or apiKeyHelper (OAuth and keychain are never read)", and a
  run without a provider key stops before starting ("resolve api key"). Seen with Claude Code
  2.1.301, a fake HOME holding a dummy login and a local fake API: no `--bare` + default dir →
  Bearer from the login; no `--bare` + other dir → "Not logged in"; `--bare` with either dir
  (even one holding the login) → "Not logged in"; `--bare` + `ANTHROPIC_API_KEY` + other dir →
  works (`x-api-key`). The 17:00 change didn't change anyone's sign-in.

**Done**

- `CLAUDE_CONFIG_DIR` is set only for `--bare` runs (a test holds runs to `--bare`).
- `CLAUDE_CODE_OAUTH_TOKEN` from tidebot's environment is no longer passed to runs.
- The "no key" hint no longer says a subscription login is enough; README says runs need a
  provider key and leave `~/.claude` and the login alone.

**Ideas for later**

1. If runs ever drop `--bare`: keep `CLAUDE_CONFIG_DIR` off for them (or check
   `CLAUDE_SECURESTORAGE_CONFIG_DIR`, which decouples the credential slot, on a real Mac first).

## 2026-10-30 (20:00): the bell can clear notifications — read ones in one click, any one by its ×

User feedback from 14:26 (first item): read notices such as "tidebot 0.1.8 is available" stayed
in the bell forever, and the update notice showed raw Markdown from the release notes.

**Done**

- Bell header: "Mark all read" and **"Clear read"** (disabled when nothing is read; the tooltip
  says how many and that tasks and runs aren't touched). It clears everything up to this
  browser's "seen" mark, including rows older than the 50 the bell lists.
- Each row has an **×** at its top right (beside the link, not inside it), shown on hover and
  keyboard focus, always on touch screens (`hover: none`); labelled with the notice title.
- Clearing redraws the open bell in place (focus moves to the next ×), refreshes the bell dot
  and favicon count, and toasts "Cleared N" with **Undo** — no confirm dialog, as it's reversible.
- Server: `POST /api/notifications/clear` with `ids` (≤ 100, validated), `read_before`
  (RFC 3339) or `undo` (batch token). Migration 021 adds `notifications.cleared_at` holding the
  batch token, so Undo restores exactly that click's rows; rows stay in the log; both list
  endpoints skip cleared rows; index on `(cleared_at, created_at)`. CSRF as every API route.
- Update notices show a one-line summary of the notes (each list item's bold lead-in, else up to
  the first comma or stop, three at most, "+N more"), the plain text without Markdown on hover,
  and open Settings › About › Update, where the full notes are.
- Tests: clear one / read / undo / bad input / no CSRF / legacy list, UI wiring and CSS, both
  languages, and `notesSummary` / `notesPlain` under node (LF and CRLF).

**Learned** — Novu's inbox (novuhq/novu, `packages/js/src/ui/components/elements/Header/MoreActionsOptions.tsx`)
puts "Mark all as read", "Archive all" and "Archive read" in the header menu, and its row actions
(`packages/js/src/ui/components/Notification/NotificationDefaultActions.tsx`, styled in
`packages/js/src/ui/core/style/tables.ts` `defaultActions`) appear on hover *and* keyboard focus.
Archive there is reversible (an Archived tab); tidebot has no tab for that, so the undo toast is
the way back and the batch token keeps undo exact.

**Ideas for later**

1. Read state is still per browser (`localStorage tb_notif_seen`): store it in tidebot so
   "read" on the desktop app is read in the browser too (Novu keeps `isRead` on the server).
2. Prune cleared notifications older than 90 days with the other retention jobs.
3. Channels (email, chat robots) still get the update notes as Markdown text; send the same
   summary plus the notes link.
4. Settings page width at large windows (second item of the 14:26 feedback) is still open.

## 2026-10-31 (00:00): Settings fill wide windows — two columns when there's room

User feedback from 2026-10-30 14:26 (second item): with a bigger window the settings content stayed
720px wide and left a large blank area on the right.

**Done**

- The 720px cap on `.set-main` is gone; the settings column (`.set-col`) is a CSS size container,
  so the layout follows the column's own width (sidebar, settings nav and padding included), not
  the window.
- Column ≥ 1040px (window ≈ 1500px and up): pages with two or more ordinary cards (General, Data,
  Network, About) flow them into two balanced columns (`columns: 2`, cards never split); the
  About header and the Danger zone span both columns. Single-card pages (Providers, Budgets,
  Security, Notifications, Pricing) fill the width.
- Column ≥ 880px: the Budgets form grid adds columns (`auto-fill, minmax(200px, 1fr)`) instead
  of three stretched fields; first grid under a card head gets 8px top space.
- Whole page stops at 1600px, so rows stay readable on 2560px screens.
- 1024×655 (column ≈ 576px) is unchanged: one stacked column, same as before.
- Tests: CSS rules (no 720 cap, container thresholds above the 1024 width), page wrapper, and
  `setFlow` under node (one card, hero + one, about, danger zone).

**Learned** — Cherry Studio (CherryHQ/cherry-studio, `src/renderer/components/SettingsPrimitives.tsx`)
splits settings pages in two kinds: "simple right-content" pages use `SettingsContentColumn`
(`mx-auto max-w-3xl`, a centred 768px column), while pages with their own split layout (Data,
MCP, Channels) use `SettingContainer` and take the full width. tidebot takes the same split by
content, but fills instead of centring (the user asked for fill): list/table pages fill, pages
of several row cards go to two columns. Container queries (Chrome 105, Safari 16, WebKitGTK 2.40+)
make the decision depend on the settings column, so a narrower sidebar or the stacked nav at
≤ 860px can't put two cramped columns side by side; without support the page simply stacks.
A multi-column container drops a column's last bottom margin at a `column-span: all` element,
so the Danger zone needs its own top margin.

**Ideas for later**

1. Within a single wide card, show the row's description beside the label instead of under it
   when there's room (fewer lines on Security / Notifications at 1600px+).
2. Same container rule for the task form drawer and the run dialog at large widths.
3. Keep the settings nav item for the card under the viewport highlighted while scrolling
   (scroll-spy) now that two cards can be side by side.

## 2026-10-31 (04:00): database log rows are trimmed — sign-in attempts, old notifications, budget alerts

Category: resource usage. Cleanup removed run logs and artifacts but no database row was ever
deleted: every sign-in attempt (a password-guessing script adds thousands), every notification
(cleared ones only hidden) and every budget alert stayed forever, and the sign-in rate limit
scanned the whole `login_attempts` table on each try.

**Done**

- `internal/app/rowprune.go`: with each cleanup (every 6 hours and "Clean up now") delete
  sign-in attempts after 30 days, cleared notifications after 30 days, other notifications after
  180 days (never ones still queued for the digest), budget alerts after a year. Run history,
  spend, tasks and versions are never touched.
- Deletes go in batches of 2000 (`DELETE … WHERE id IN (SELECT … LIMIT ?)`), at most 50 per table
  per pass, stopping when the context ends, so a big backlog never holds the write lock long.
- Migration 022: indexes `login_attempts(ip, at)` (rate limit), `login_attempts(at)`,
  `notifications(created_at)`, `budget_events(at)`; a test checks the query plans use them.
- The cleanup record and report carry `deleted_rows`; an automatic pass that only removed rows
  is recorded too. Settings › Data: the size tooltip says what is trimmed and when, and how many
  records the last cleanup removed (toast after "Clean up now" too). The text no longer says
  cleanup only touches files. That tooltip now opens downward (it was cut off at the top of the
  window at 1024×655).
- Tests: keep periods, queued notifications kept, runs untouched, second pass is a no-op,
  batching over 2×2000 rows, canceled context, record after a rows-only pass, index use, UI
  wiring and both languages.

**Learned** — Uptime Kuma (louislam/uptime-kuma, `server/jobs/clear-old-data.js`) trims its
heartbeat and `stat_daily` tables by a keep period and then runs `PRAGMA optimize`; tidebot's
loop already calls `db.Optimize` after each pass. Unlike Kuma, tidebot's periods are fixed: the
rows are logs nobody browses past the first screen, so a setting would be noise. SQLite reuses
freed pages, so the file doesn't grow back; "Shrink database" returns them to disk when wanted.

**Ideas for later**

1. `operation_log` is append-only by design (audit); if it ever gets big, archive rather than delete.
2. `canary_runs`, `plugin_ai_messages`, `amendment_messages` for deleted skills/plugins/tasks
   could go with their owner.
3. Show the database's row counts per table in the storage bar tooltip.

## 2026-10-31 (08:00): notification read state is shared — read in the desktop window, read everywhere

Category: correctness / cross-platform consistency. The bell's "read up to" mark lived only in
each browser's `localStorage` (`tb_notif_seen`), so marking read in the desktop window left the
dot and the favicon failure count on in every browser (and after "Reset UI", everything came back
unread). Idea 1 of the 2026-10-30 (20:00) entry.

**Done**

- The mark is stored in tidebot (`settings` key `notif.seen_at`, UTC RFC 3339 seconds like
  `notifications.created_at`). `GET /api/notifications/center` returns `seen_at`;
  `POST /api/notifications/read {"seen_at": t}` (CSRF, 1 KB body, RFC 3339 only) moves it
  **forward only** (upsert `… DO UPDATE … WHERE excluded.value_json > settings.value_json`), so a
  stale tab can't bring read notices back; a time ahead of the server clock is capped at now so a
  wrong client clock can't silence notices still to come. Returns the mark in force.
- WebUI: `localStorage` stays as the first-frame cache only. Each bell refresh adopts a newer
  server mark; a browser that is ahead (marked here, or read before this release) sends its mark
  once per value, retrying on the next refresh if offline. "Mark all read" never moves the mark
  back. Other windows catch up on `focus` / becoming visible (at most every 10 s, besides the
  1-minute poll); tabs of the same browser at once via the `storage` event. "Reset UI" takes the
  mark back from tidebot instead of blanking it. "Mark all read" tooltip says it syncs.
- Tests: forward-only, UTC normalisation, future cap, bad input / SQL-ish text, GET 405, no-CSRF
  403 (`notif_read_test.go`); the client logic (adopt, push once, retry, never back, storage
  event) runs under node with stubs.

**Learned** — Novu (novuhq/novu) keeps `isRead` on the server: `packages/js/src/notifications/helpers.ts`
`readAll` updates the cache optimistically, then calls `inboxService.readAll`, and
`packages/js/src/ws/socket.ts` pushes `notifications.unread_count_changed` so every open inbox
updates. tidebot has no global push channel (SSE is per run), so it uses a single watermark
instead of per-row flags (same model the bell already had, one row in `settings`), and catches up
on window focus — switching from the desktop window to a browser is exactly that event.

**Ideas for later**

1. A small global SSE stream (`/api/events`) for bell/badge changes, replacing the 1-minute poll.
2. Per-row "mark read" (Novu's row action) would need a read flag per notification; only worth it
   if users ask — clear (×) already covers "get rid of this one".
3. The tray menu could show the unread failure count from the same mark.

## 2026-10-31 (12:00): edit runs show the files they changed — per file diff, patch to download

Category: features. Idea 3 of the 2026-10-30 (17:45) Run dialog entry: after a "Can edit" run the
run page said nothing about what the agent changed in your folder; you had to open a terminal and
`git diff`, which also mixed in changes you had made before the run.

**Done**

- `internal/gitsnap`: snapshot a git work tree **without writing to the repo**. Start copies the
  repo's index into tidebot's `data/runsnap/<run>/`, runs `git add -A -- .` + `git write-tree` on
  that copy with `GIT_INDEX_FILE`, `GIT_OBJECT_DIRECTORY` (new objects go to the scratch) and the
  repo's objects as `GIT_ALTERNATE_OBJECT_DIRECTORIES`; Finish does it again on the scratch index
  (only stat-changed files are re-hashed) and diffs the two trees with `diff-tree --relative`, so
  a subfolder of a bigger repo only reports itself. Hooks, fsmonitor, untracked cache, split
  index, auto gc and every configured filter driver (git-lfs etc.) are switched off for these
  calls; `GIT_*` variables from the environment are dropped. Up to 300 files listed (totals count
  all), patch capped at 512 KB (git is stopped once the cap is hit), 60 s per git call.
- Edit runs only: the "before" snapshot is taken right before Claude Code starts (runner
  `AtStart`, after any wait for a slot — RunPromptEx now chains a caller's `AtStart` after the
  budget hold), the "after" one in the new runner hook `AfterExit`, which runs before the run row
  is marked finished, so the page that refreshes on "end" already has the result. Saved in
  migration 023 `runs.file_changes` (JSON list) and `runs.file_patch`; the log gets
  "files changed: N (+a -d)". Not a git repo / git missing / a git error: nothing recorded, the run
  is never affected. Leftover snapshots are removed at startup.
- Run page: "Changed files" card under the answer — count, +/−, one row per file with
  added/modified/removed pill and counts; a row opens its diff in place (fetched once from
  `GET /api/runs/{id}/changes`, session-only like every API route), file header sticks while
  scrolling a long diff, the list scrolls inside the card (fits 1024×655). Copy patch and download
  `<run>.diff` (works with `git apply`). No changes → one quiet "No files changed" line.
  Changes you had uncommitted before the run are not counted (tooltip says so).
- Tests: gitsnap (pre-existing edits excluded, untracked/ignored/binary/deleted/CJK paths, `.git`
  byte-for-byte unchanged, subfolder scope, no-change, not a repo, file and patch caps, a failing
  `required` filter doesn't run, raw/numstat parser), app (edit run records only its file, before
  the run ends, scratch removed, repo index untouched, log line; read runs and plain folders record
  nothing; startup purge), webui (`ParsePatch` incl. CRLF, no-newline marker, binary, mode-only,
  caps; API detail/changes/404/POST/no session; UI wiring, CSS, both languages, escaping under node).

**Learned** — Cline (cline/cline, `sdk/packages/core/src/hooks/checkpoint-hooks.ts`) keeps a
per-session `GIT_INDEX_FILE` under its own data dir so unchanged untracked files aren't re-hashed
every turn, but it still writes stash refs/objects into the user's repo;
`sdk/packages/core/src/session/checkpoint-diff.ts` caps blob sizes and refuses paths escaping the
workspace. With `GIT_OBJECT_DIRECTORY` + alternates the whole snapshot lives outside `.git`.
Gotchas: an embedded `bytes.Buffer` gives a writer `ReadFrom`, so `io.Copy` (what `exec.Cmd`
uses for stdout) bypasses a size-limiting `Write` — keep the buffer as a field; a `table-layout:
fixed` diff table takes its column widths from the first row, which is a colspan hunk header
here — use a `<colgroup>`.

**Ideas for later**

1. "Undo this run's changes": apply the patch in reverse (`git apply -R --check` first), with the
   in-app confirm; only when the files still match the "after" snapshot.
2. Same card for scheduled tasks whose workspace is a git repo (opt-in per task).
3. Non-git folders: a size-capped file-hash snapshot (mtime+size first) to list changed files.
4. Show the changed-file count in the runs list and in the success notice ("changed 4 files").

## 2026-10-31 (16:00): runs list shows how much an edit run changed — files and +/− beside the title

Category: UX / interaction (recent rounds: features, correctness, resource usage, UI polish).
Idea 4 of the 12:00 entry: the "Changed files" card only showed on the run page, so in the runs
list (and Home's recent runs) every "Can edit" run looked the same — you had to open each one to
see whether it touched 1 file or 40.

**Done**

- `runDTO.changes` `{files, add, del}`: read in the list query with `json_valid` /
  `json_extract` on `runs.file_changes` (edit runs only), so lists never load the file list or
  the patch; absent when nothing was recorded (read runs, not a git tree, corrupt record), `files:
  0` when the run changed nothing.
- Runs list / Home recent: a small pill beside the title — git icon, file count, `+add` green,
  `−del` red; a side with no lines is left out, a run that changed nothing shows no pill (the run
  page still says "No files changed"). Tooltip and `aria-label` spell it out ("changed 4 files:
  26 lines added, 4 removed · click to see the changes"). Clicking opens the run scrolled to its
  "Changed files" card, landing below the sticky top bar (`scroll-margin-top`).
- Runs export: CSV gets "Files changed / Lines added / Lines removed" (empty cells = not
  recorded, 0 = ran and changed nothing); JSONL gets `changes`.
- Tests: `run_chg_badge_test.go` (list sums, none for read/plain/corrupt, file paths never in the
  list, CSV cells, JSONL), UI wiring/CSS/i18n; export column indexes updated.
- Shot: `/workspace/tidebot-shots/2026-10-31-1600-runs-change-badge-1024x655.png` (+ `-en`).

**Learned** — siteboon/claudecodeui `src/modules/chat/tools/DiffStatsBadge.tsx`: `+12 -3` in the
git panel's green/red on every collapsed edit (and a total on a collapsed group in
`src/modules/chat/transcript/ToolGroupContainer.tsx`), omitting a zero side and rendering nothing
for `+0 -0` — so the size of a change reads without expanding it. tidebot applies the same rule
to a whole run, and keeps the per-file list on the run page. Reading the three numbers with
`json_extract` costs nothing at 50 rows and avoids a migration.

**Ideas for later**

1. Runs list filter chip "Changed files" (`file_changes` count > 0) for edit runs.
2. Same pill in the command palette's run results and the bell's "run finished" notice.
3. "Undo this run's changes" from the card (idea 1 of the 12:00 entry), with the in-app confirm.

## 2026-10-31 (20:00): edit runs can be undone — the run's own changes back out, and put back

Category: features / correctness (recent rounds: UX, features, correctness, resource usage).
Idea 1 of the 12:00 entry (and 3 of 16:00): the run page showed what a "Can edit" run changed,
but taking it back meant a terminal and `git checkout` / `git apply -R` by hand — and
`git checkout` would also throw away edits you made before or after the run.

**Done**

- `gitsnap.Apply(dir, patch, reverse)`: `git apply [-R] -` with the patch on stdin, hooks /
  fsmonitor / filter programs off like the snapshots, `GIT_*` dropped. git apply checks every
  hunk before writing anything, so a file changed since the run refuses the whole undo with
  nothing touched (`*ErrConflict` carries git's first lines). Run from the work-tree top with
  `--directory=<prefix>`: started in a subfolder, git apply reads paths from the top and
  **quietly skips** them (caught by a test). Paths escaping the folder are refused (git default).
  Only the work tree is written — no index, ref, object or stash.
- Patches now carry binary data (`diff-tree --binary`), so runs that change images can be undone
  too; older runs' "Binary files … differ" patches are refused with their own reason.
- App: `undoRunChanges(run, redo)` — edit runs only, finished only, patch not cut, re-checks the
  folder with `guard.CheckRunDir` (sensitive folders refused) and holds it like an edit run (an
  edit run going there = busy, and no edit run can start mid-undo). Migration 024
  `runs.changes_undone_at` ('' after put back).
- API `POST /api/runs/{id}/undo-changes {"redo": bool}` (CSRF, 1 KB body); refusals are 409
  `{code, detail}` (none / running / cut / binary / state / dir / busy / conflict). Run detail
  returns `changes_undone_at`; list rows' `changes.undone`.
- Run page: "Undo changes" button in the Changed files card (disabled with the reason in the
  tooltip while running or when the patch was cut), in-app danger confirm naming the folder; then
  an "Undone" pill (time in the tooltip), the file list dimmed, the button becomes "Put back", and
  the toast offers "Put back" for 10 s. A conflict names the files git refused. Runs list badge is
  dashed / struck through with "Changes undone" in its tooltip.
- Tests: gitsnap (byte-for-byte undo + redo incl. binary, CJK path, deleted file, emptied folder
  removed, earlier uncommitted edit kept, `.git` unchanged; conflict touches nothing; subfolder;
  escaping path), app (undo, double undo, redo, hand edit → conflict, busy folder, unknown run,
  none/running/cut/binary refusals), webui (API codes, 404/400/503, no-CSRF 403, detail and list
  state; UI under node: buttons, disabled reasons, undone state, conflict file names, escaping).
- Shots: `/workspace/tidebot-shots/2026-10-31-2000-undo-changes-1024x655.png` (+ `-confirm`).

**Learned** — cline/cline `sdk/packages/core/src/session/checkpoint-restore.ts`
(`beginWorktreeRestoreTransaction`): its restore is `reset --hard` + `clean -fd`, which wipes
everything since the checkpoint, so it first stashes the whole tree (`stash push
--include-untracked`, moved to a private ref) to be able to roll back. Reversing only the run's
hunks needs no safety copy — git apply is all-or-nothing — and leaves edits made around the run
alone. Their CLI's `apps/cli/src/tui/components/dialogs/checkpoint-confirm.tsx` spells out
"rewind conversation and reset files" before acting; tidebot's confirm names the folder and says
nothing is touched on a conflict.

**Ideas for later**

1. Undo a single file from its row (filter the patch to that file's section).
2. Scheduled tasks with a git workspace: record changes (opt-in) so they get the same undo.
3. A "changed since" hint before the confirm: dry-run `git apply --check` when the card opens.

## 2026-11-01 (00:00): every palette passes a contrast check — tags, danger button, muted text readable in all six

Category: UI polish / accessibility (recent rounds: features, UX, correctness, resource usage).
Idea 3 of the 2026-10-30 (12:30) palette entry: nothing checked the six palettes (three themes ×
light / dark), and a quick count found the danger button's white label at 2.8–3.1:1 in every dark
palette (the in-app confirm for delete / undo), tag text at 3.5–4.2:1 on its tint (light themes),
Tide light muted text at 4.1:1 on sunk areas, Midnight light amber links at 3.9:1.

**Done**

- `internal/webui/contrast_test.go` (`TestThemeContrast`): parses the generated theme blocks in
  `styles.css` and checks 209 real foreground / background pairs per palette with the WCAG 2 formula —
  4.5:1 for text (primary / secondary / muted text on every surface, links, status text on its tint,
  button labels, tooltips, failed toast, sidebar, search marks), 3:1 for coloured icons on every
  surface incl. the sidebar's active item. Translucent tiles are composited over the surface first.
  Failures name the palette, both tokens, their hex values and the ratio.
- `TestContrastInksUsed`: text on a hue tile must use `--hue-*-fg` (icon tiles, selectors naming
  `.ico`, may keep the plain hue), and no white text on a theme fill.
- `gen-themes.py`: new derived tokens — `--hue-*-fg` (the hue moved toward black / white in 1% steps
  until it reads 4.5:1 on its tile in that palette) and `--on-fill` (white in light palettes, the page
  background in dark ones). Icons keep the vivid hues (they only need 3:1), so colourful icons stay.
- Fixed tokens (small shifts, same hues): Graphite light `info`; Tide light `text-3`, `accent`, `ok`,
  `warn`, `danger`; Midnight light `accent`, `ok`, `warn`, `danger`, `info`; Midnight dark `text-3`.
- CSS: tags, the log's tool chip / tool lines and the "AI generated" pill use `--hue-*-fg`; the danger
  button, finished AI step and avatar use `--on-fill`.
- Shots: `/workspace/tidebot-shots/2026-11-01-0000-contrast-tide-tags-1024x655.png`,
  `…-midnight-dark-confirm-1024x655.png` (dark danger button now dark text on red).

**Learned** — primer/primitives `scripts/colorContrast.config.ts` lists required pairs per role
(`fgColor-muted` on `bgColor-default` / `-muted` / `-inset`, button fg on its bg…) at 4.5 for text and
3 for borders, and `scripts/colorContrast.ts` flattens alpha colours over their background before
measuring (`getOpaqueColor`); CI (`.github/workflows/a11y-contrast.yml`) posts the failing table.
tidebot keeps the same idea as a plain Go test, so it runs on all three OSes with no extra tooling.
The shared light hues were fine as icons but too light as 12px tag text on a 14% tint — splitting
"icon hue" and "text ink" fixes legibility without dulling the icons.

**Ideas for later**

1. High-contrast variant per theme (7:1 text, like Primer's high-contrast rules) as a 4th mode.
2. Check `border-strong` (form fields, 3:1 per 1.4.11) — inputs currently rely on it.
3. Brand-coloured provider avatars (`.pv-av`, `.ap-logo`) pick white text on any brand colour;
   choose black / white per colour by contrast.

## 2026-11-01 (04:00): skip one run — the schedule stays on, the run comes back with one click

Category: features / UX (recent rounds: UI polish, features, UX, correctness). Idea 4 of the
2026-10-26 (20:00) entry: to leave out one run (a day off, or a run already done by hand) you had
to pause the task and remember to resume it — and a pause by hand catches up missed runs on resume.

**Done**

- Migration 025 `tasks.skip_runs` (JSON array of RFC 3339 UTC fire times, '' = none, max 20).
  `next_run_at` always points past them, so every reader of the next run (lists, due query,
  "pause all" hold check) needs nothing extra.
- `scheduler`: `ParseSkips` / `FormatSkips` / `FutureSkips`, `NextSkipping` (NextRun hopping over
  skipped times), `IsFireTime` (`NextRun(at-1s) == at` within a horizon). `advanceSchedule` hops
  over skips and forgets the ones behind it; `missedTimes` doesn't count skipped times as owed;
  `Realign` (start-up / timezone change) keeps a skip.
- `tasksvc.SkipRun(id, at, undo)`: at zero = the next run; only an active scheduled task, only a
  real upcoming fire time within 31 days; undo of a time before the current next makes it next
  again; both idempotent. Saving the form with the same cron keeps the skips (next hops over
  them), a new cron drops them; a snooze waking up hops over them too.
- Ext RPC `task.skip_run {"id","at"?,"undo"?}` (WebUI through `/api/rpc/`, CSRF + owner session).
  Task answer `skip_runs` (future only, omitted when none); `upcoming` marks `skipped` and keeps the
  run listed.
- WebUI: task page Pause menu gets "跳过下一次 · 今天 9:00 不运行，之后照常" on top, then "或暂停"
  and the lengths; Overview schedule shows the run after, plus a dashed "已跳过 1 次" chip (times in
  the tooltip, click → menu to put one back). Home › next 24 hours: each row has a skip button
  (hover / focus, always on touch and on skipped rows); a skipped row stays, struck through and
  dimmed, with "· 已跳过" and an undo button; updated in place, focus kept. Task list: a small
  skip icon after "下次 …" with the skipped times in the tooltip. Toasts with Undo, errors
  translated, no native dialogs, zh-CN + en.
- Tests: `scheduler/skip_test.go` (format, hop, fire time, due task advances + prunes, skipped not
  owed, Realign keeps it), `tasksvc/skip_test.go` (next / later / twice / undo / bad times / cap /
  paused / manual / same vs new cron / snooze), `app/taskskip_test.go` (RPC), `webui/skipnext_test.go`
  (DTO, upcoming flag, UI wiring, CSS, i18n keys, node: rows, chip, escaping, error mapping).
- Shots: `/workspace/tidebot-shots/2026-11-01-0400-skip-run-home-1024x655.png` (+ `-menu`, `-task`,
  `-home-en`).

**Learned** — scaleapi/scale-agentex `agentex/src/adapters/temporal/adapter_temporal.py`
(`skip_schedule_action`: a one-off exclusion, refused unless the time is one of the schedule's
upcoming action times; `unskip_schedule_action` removes it) and
`agentex-ui/components/scheduled-tasks/all-schedules-list.tsx` ("Skip next run" / "Unskip run" in
the schedule's menu, disabled while paused). Keeping skipped times on the task and moving
`next_run_at` past them means the scheduler, Realign and every "next run" label stay correct
without special cases; the cron-based Home list is the only place that has to read the skips.

**Ideas for later**

1. Skip from the task list row (j/k cursor `s` key) and the command palette ("跳过下一次：Daily Report").
2. Skip a whole date range (holiday) — Uptime Kuma recurring maintenance windows.
3. Show skipped runs in the runs history as "跳过（手动）" rows so the gap is explained later.

## 2026-11-01 (08:00): undo one file of an edit run — the rest stays as the run left it

Category: UX / features (recent rounds: features / UX, UI polish, features / correctness, UX).
Idea 1 of the 2026-10-31 (20:00) entry: "Undo changes" was all or nothing — when a run got three
files right and one wrong, keeping the good ones meant undoing everything and redoing by hand.

**Done**

- `gitsnap.FilePatch(patch, paths)` / `PatchWithout(patch, paths)`: pick a run's patch sections by
  the exact header git writes for the path (`diff --git a/P b/P`, or C-quoted like git's
  `quote_c_style` when P has a quote, backslash or control char) — never parsed, so "a" can't match
  "a b"; a type change (two sections for one path) goes together; CRLF-tolerant.
- Migration 026 `runs.changes_undone_files` (JSON array of paths taken back one by one).
  `undoRunChanges(ctx, id, redo, path)`: with a path only that file's sections are applied
  (refused: `file` not one of the run's files, `state` already in that state, `many` when more files
  changed than are listed, plus the old codes). Without a path, "Undo" takes back what's still in
  place, "Put back" puts back every undone file. Once every file is out the run counts as undone
  (`changes_undone_at`); a single file can be put back from a wholly undone run (the others stay
  undone). git apply still checks first and writes nothing on a conflict; folder re-checked and held.
- API: `POST /api/runs/{id}/undo-changes {"redo", "path"?}` (CSRF, 8 KB body, path ≤ 4096 bytes,
  no NUL) → `changes_undone_at` + `changes_undone_files`; run detail returns
  `changes_undone_files`; list rows `changes.undone_n` (counted in SQL with `json_array_length`).
- Run page: each file row gets an undo icon (hover / focus, always on touch and on undone rows;
  clicking doesn't open the diff), in-app danger confirm naming the file and folder; an undone row is
  struck through with an "已撤销" pill and a put-back icon; header shows "已撤销 1/4" and the main
  button becomes "撤销其余"; toast with "恢复改动". Not offered while running, for a cut patch, or
  over the 300-file list cap. Runs list badge is dashed with "已单独撤销 N 个文件" in its tooltip.
  zh-CN + en, all three themes.
- Tests: `gitsnap/sections_test.go` (headers incl. quoted, type change, prefix paths, CRLF; real
  repo: one file out with a quote / CJK name, rest out without it, one file back), `app/undofile_test.go`
  (one out / twice / back, unknown file, one + rest → whole, one back from whole, put back all,
  one by one → whole, over cap), `webui/undo_file_test.go` (API path, answer, detail, `undone_n`,
  long / NUL path 400 before the app; UI under node: row buttons, partial state, hidden cases,
  escaping, badge).
- Shots: `/workspace/tidebot-shots/2026-11-01-0800-undo-one-file-1024x655.png` (+ `-confirm`,
  `-midnight-dark`).

**Learned** — siteboon/claudecodeui `server/modules/git/git.routes.ts` (`POST /discard`: per file,
`git restore` for M/D, delete for untracked, from HEAD) and
`src/modules/git-panel/changes/FileChangeItem.tsx` (a discard icon on each changed file's row).
Restoring from HEAD also drops edits made before the agent ran; filtering the run's own patch to one
file keeps them, and git apply's all-or-nothing check still guards against later edits.

**Ideas for later**

1. Undo a single hunk from the open diff (split the file section at `@@` headers).
2. Dry-run `git apply --check -R` when the card opens and mark rows that can no longer be undone.
3. Keyboard: `u` on a focused file row to undo / put back it.

## 2026-11-01 (12:00): quiet hours — scheduled runs wait out the night and go once when it ends

Category: features / resource usage (recent rounds: UX / features, UI polish, features, UX).
Idea 3 of the 2026-10-26 (12:00) entry: the only way to keep a laptop from spinning up Claude
Code at night was "pause all" by hand every evening, and an hourly task paused overnight then
either ran up to 8 times in the morning (run_all) or was dropped (past the 6 h catch-up window).

**Done**

- `scheduler/quiet.go`: `Quiet{On, From, To, Days}` (HH:MM in the scheduling timezone; To before
  From = ends the next day; Days = weekdays the window starts on, empty = every day). `Normalize`
  (format, start ≠ end, days 0–6, all seven → empty), `At(t)` (window that started today or
  yesterday; the end is a wall-clock time so a DST night still ends at 07:00), `NextStart`,
  `LastEnd`. Scheduler `SetQuiet` / `QuietState`; `poll` returns early in the window (Wake still
  runs, transitions logged once). `deferQuiet`: missed slots inside a window that has ended move
  to its end and fold into one, so every task runs once when quiet hours end and the catch-up
  window counts from then ("skip" still means: only if tidebot was there at the end).
- `app/quiet.go`: setting `scheduler.quiet` (JSON, off by default, restored at start), RPC
  `scheduler.quiet.get` / `.set` (WebUI through `/api/rpc/`, CSRF + owner session; agentctl
  `call`). `QuietView` adds active / until / next_start / due / timezone. The "pause all" brief
  carries `quiet_until` (+ due) when quiet hours hold runs and nothing is paused. Runs held back on
  battery wait through quiet hours too, their catch-up window counting from the end.
- WebUI: Settings › General › 免打扰时段 card (between Power and the danger zone): switch in the
  head, state pill (生效中 · 07:00 结束 / 下次 明天 23:00 开始, details in its tooltip), time range
  with two `type="time"` fields, Mon…Sun chips (at least one), summary line "23:00 – 次日 07:00 ·
  工作日"; saves on each change with the saved mark, toast on switch. Sidebar: a calm grey
  "免打扰时段 · 今天 19:00 恢复" pill that opens the card (`#/settings/general/quiet`). Home ›
  next 24 hours: runs inside the window get a hollow dot and "☾ 07:00 运行" in place of the cron
  text (cron and the reason in the tooltip). zh-CN + en, all three themes via tokens only.
- Tests: `scheduler/quiet_test.go` (normalize, overnight / weekday / midday windows, DST night,
  held and fired, fold + run_once / run_all / skip after a window), `app/quiet_test.go` (default,
  validation, restart, RPC, active view + due count, pause brief, power catch-up held),
  `webui/quiet_ui_test.go` (`quiet_until` on upcoming, UI wiring, i18n keys, CSS, node: summary,
  seven chips Monday first, quiet row, escaping).
- Shots: `/workspace/tidebot-shots/2026-11-01-1200-quiet-hours-settings-1024x655.png`,
  `…-home-1024x655.png`.

**Learned** — louislam/uptime-kuma `server/model/maintenance.js` (`calcDuration` adds 24 h when the
end is before the start; `generateCron` "recurring-weekday" fires on the listed weekdays at the
start time; `getRunningTimeslot` = the window that started within the last duration) and
`src/pages/EditMaintenance.vue` (time range + Mon…Sun weekday picker). Uptime Kuma keeps a fixed
duration, which drifts an hour across DST; computing the end as a wall-clock time on the right day
avoids that. Holding at the scheduler (task stays due) reuses the missed-run path, so the only new
rule is "slots of one window count as one, timed at its end".

**Ideas for later**

1. Per-task "ignore quiet hours" (urgent tasks), like the power priority.
2. Show the window in the tray tooltip and as a shaded band in Home's timeline.
3. Notification quiet hours (`notify.quiet`, today agentctl only) in the same card, sharing the
   time-range control.
4. Task list "下次" hint when the next run falls in quiet hours.

## 2026-11-01 (16:00): runs list opens instantly with a long history — page first, then join

Category: performance (recent rounds: features / resource usage, UX / features, features / UX,
UI polish; the last performance round was 10-29 00:05). Measured on the demo server with 50 000
runs (prompts ~1.2 KB, answers ~1.4 KB, 8 % failed): the runs page — the most opened list — took
170 ms unfiltered, 370 ms for "成功", 290 ms for page 41, 40 ms for "失败"; the Run dialog's
`/api/runs/defaults` 116 ms and `/api/runs/recent-prompts` 51 ms. The time-range filter and the
task list were already ~2 ms, which pointed at the plan rather than the data size.

**Done**

- Cause: the list's order is `created_at DESC, id DESC` but the index was `runs(created_at)`
  alone, so with the tasks / versions / skills joins SQLite picked another index and sorted every
  run, prompt included, to keep 50.
- Migration 027: `idx_runs_created_id (created_at, id)` and `idx_runs_status_created (status,
  created_at, id)` replace their prefixes `idx_runs_created` / `idx_runs_status`; partial indexes
  `idx_runs_quick_created … WHERE trigger_kind = 'quick'` (Run dialog's last folder / recent
  folders) and `idx_runs_notask_created … WHERE task_id IS NULL OR task_id = ''` (recent prompts).
  50 000 runs: +3.4 MB, built in well under a second at start-up.
- `handleRuns` pages first (`runsPageWhere`): `WHERE r.rowid IN (SELECT r.rowid FROM runs r
  <filter> ORDER BY … LIMIT ? OFFSET ?) ORDER BY …`; the inner query joins tasks only when search
  text needs the task name, so status / time / task filters page from an index alone ("失败" =
  two statuses, sorted from the covering index without touching the table).
- `RecentQuickPrompts` walks the no-task runs newest first (`INDEXED BY` the partial index — an
  empty table's plan otherwise picks an OR of two lookups plus a sort) and stops at the 6th
  distinct prompt instead of `GROUP BY prompt` over all of them; equal times: later id is newer.
- After: unfiltered / 成功 / 失败 / 已停止 / page 41 ≈ 2 ms each, sort by cost or duration
  200 → 75 ms, `/api/runs/defaults` 116 → 18 ms, recent prompts 51 → 17 ms.
- Tests: `webui/runs_page_test.go` (`TestRunsPageSameRows`: 24 combinations of filter, sort,
  search, offset and cursor give exactly the rows of the one-pass query, in order;
  `TestRunsPagePlan`: inner plans use the new indexes with no temp B-tree, the page is fetched by
  rowid; `TestRunDefaultsUseQuickIndex`), `db/recentprompts_test.go` (indexes present / old ones
  gone, plan, ties, many repeats of one prompt).
- Also fixed `TestSchedulerPreviewDSTNote`: in the days right after New York's fall-back night
  the next one is more than the preview's year away, so the test failed from 2026-11-01 on; it now
  checks the fold only when the next one is within reach.
- No UI change, no new strings.

**Learned** — n8n-io/n8n `packages/@n8n/db/src/repositories/execution.repository.ts`
(`toQueryBuilderWithAnnotations`: the page of executions is a subquery with its LIMIT, the
annotation / tag joins go onto that page, and the result is sorted again because a join doesn't
keep the order). In SQLite an index that holds the whole ORDER BY key (tie-breaker included) is
what lets `LIMIT` stop early; one that matches only the first term turns into "sort everything"
as soon as joins make another index look cheaper. A partial index is only used when the query's
WHERE repeats its condition word for word.

**Ideas for later**

1. Sort by cost / duration still reads every row (75 ms at 50 000): an expression index on
   `COALESCE(duration_ms,0)` or a stored `cost_display` column would make them index reads too.
2. Search (`q=`, ~180 ms with no hits) still scans prompts — FTS5 trigram (idea 1 of 10-29 00:05),
   weighed against index size since scheduled prompts repeat on every run.
3. Keep `result_text` / `file_patch` in a side table (like n8n's `execution_data`) so the runs
   table stays narrow and full scans (export, retention) touch fewer pages.
4. A `scripts/bench-history.sh` that seeds the demo server and prints these timings (carried
   over), so a regression shows before the weekly release.

## 2026-11-01 (20:00): undo buttons know beforehand — a file edited since the run is marked, its button off

Category: correctness / UX (recent rounds: performance, features / resource usage, features,
features / UX). Idea 2 of the 2026-11-01 (08:00) entry: "Undo changes" and each file's undo only
found out on click that a file had been edited after the run — the confirm dialog came up, then a
red toast "已取消，没有改动任何文件". Nothing said beforehand which file was the problem or that
the other files could still go one by one.

**Done**

- `gitsnap.Check(ctx, dir, patch, reverse)`: the same `git apply` as `Apply` (work-tree top +
  `--directory`, hooks / fsmonitor / filter programs off) with `--check`, so nothing is written.
- `app/undocheck.go` `checkRunUndo`: reads the run like the undo does (`loadUndo`, shared with
  `undoRunChanges` now), checks the folder again (sensitive / gone → `dir`), reports `busy` while
  an edit run holds the folder (peeks the lock, never holds it), old binary stubs → `binary`.
  Two groups — files whose own action is "undo" (reverse) and those already taken back ("put
  back", forward) — are each checked in one go; only a failing group is checked file by file to
  name the files (≤ 200 single checks, 8 s budget; files left out stay "unknown" and their button
  on, the real undo still checks everything). Whole = the main button's action (undo the rest, or
  put all back for a wholly undone run). Over the 300-file list cap no per-file answers.
- API: `GET /api/runs/{id}/undo-check` → `{code?, whole, whole_files, files: {path: {ok,
  detail}}}`, `Cache-Control: no-store`, signed-in only, read-only (no CSRF needed, nothing changes).
- Run page › 改动的文件: asked when the card is drawn and again when the window comes back to the
  front (focus / visibilitychange, at most every 2 s, listener dropped once the card is gone; SWR
  cache bypassed with `fresh`). A file edited since gets a "已改动" pill (git's reason in its
  tooltip), its undo / put-back button is turned off with `aria-disabled` (still focusable, so the
  reason's tooltip shows on keyboard focus too) and the main button says which files block it and
  that the others can go one by one. A later clean answer restores the original tooltips. Off
  buttons are greyed by colour, not opacity, so their tooltip stays readable. Card-head tooltips
  open downwards (no clash with the top bar); a list that doesn't scroll lets row tooltips out of
  its box (`.fits`), a scrolling one opens its first row's downwards. zh-CN + en, tokens only.
- Tests: `gitsnap/check_test.go` (fits / conflict both ways, CJK path, one file alone, folder and
  .git untouched), `app/undocheck_test.go` (clean, hand edit names the file and keeps the others,
  partly undone checks put back, put back over a new file, wholly undone, busy, running / read-only
  / unknown, over the cap), `webui/undo_check_test.go` (API shape, no-store, 404, 401; UI under node
  with a tiny DOM: marks, off / back on, no doubled mark, busy, codes the page handles itself).
- Shots: `/workspace/tidebot-shots/2026-11-01-2000-undo-check-1024x655.png` (+ `-main-tip`).

**Learned** — cline/cline `apps/vscode/webview-ui/src/components/chat/UserMessage.tsx` with
`apps/vscode/src/core/controller/checkpoints/checkpointExistsForMessage.ts`: whether "Restore" can
work is asked when the user gets to it (pending → available / unavailable, the reason in the
tooltip), not trusted from when the turn ended. `git apply --check` is cheap (≈ 20 ms for the
demo run's four files incl. the per-file pass), so asking on every window focus is fine; a
subset of a patch that passes as a whole always passes, so the per-file pass is only needed when
the group fails. CSS `opacity` on a disabled button also fades its `::after` tooltip.

**Ideas for later**

1. Undo a single hunk from the open diff (carried over); the check could then mark hunks.
2. Show "已改动" on the runs list badge too (needs a cheap batch check, maybe only for the page).
3. Offer "download this file's patch" right in the off button's place for a stale file.

## 2026-11-02 (00:00): one change stream instead of polls — bell and status follow within a second, an idle window asks nothing

Category: resource usage (network, server + browser) / cross-platform (recent rounds: correctness /
UX, performance, features, features, UI polish). Idea 1 of the 2026-10-31 (08:00) entry and idea 3
of the 10-22 change-gate entry: every open page asked `/api/rev` every 5–15 s, the sidebar status
every 30 s and the bell every 60 s, so a failed run showed its red dot up to a minute late and a
runs list with nothing running never showed a newly started run. Measured on the demo server,
three tabs (Home, Runs, Tasks), 60 s idle: 25 requests before (12 × `/api/rev`, 6 × status,
3 × bell, 4 × Home reload), 4 after (the minute turnover reloading Home and Runs). A run that
fails: the bell dot came 57 s later before, 0.9 s now; the run appeared in the open runs list
never before (until you navigated), 1.1 s now.

**Done**

- `GET /api/events` (`webui/events.go`): an SSE stream whose every message is the whole state as
  three tokens — `rev` (the `/api/rev` token), `notif` (hash of shown notifications, pending
  confirmations, failing channels and the read mark) and `busy` (queued + running runs). It is a
  doorbell, never data a GET couldn't return. Signed-in only, GET only (no CSRF needed),
  `no-store`, not gzipped.
- One shared watcher per server, running only while a stream is open: `total_changes()` once a
  second (in-memory counter), the four small counts only when it moved (index-backed: shown
  notifications, `idx_runs_status_created`), a broadcast only when a token changed.
- Heartbeat every 25 s repeats the state (the page can't see SSE comments and must notice a dead
  connection after sleep); it also re-checks the session read-only (`GetSession` would write
  `last_seen_at` and move rev), so a device signed out in Settings › Security loses its stream.
  A failed write ends the stream (in-process webview bridges may not cancel the request). Max 16
  streams, the 17th gets 429 and that page keeps polling. `RegisterOnShutdown` ends all streams, so
  turning the WebUI off doesn't wait out the 3 s shutdown timeout.
- Page: tabs of one browser share one stream — the tab holding the Web Lock `tb-events` opens it
  and relays messages over `BroadcastChannel("tb-events")`; a late tab asks "hello" and gets the
  state; closing the holder hands the lock (and the stream) to the next tab. No locks /
  BroadcastChannel → each tab opens its own. Refused stream (401 / 429 / server off) backs off
  1 s doubling to 60 s; no message for 60 s (laptop slept) → reconnect, checked every 30 s and on
  window return. Sign-out closes it and releases the lock.
- While the stream is live: `revGate` takes rev from it (no `/api/rev` request), `liveEvery` is 2 s
  (a check is free, a reload still only happens when rev moved), the 60 s bell poll is skipped
  (a moved `notif` refetches the bell at once — the read mark from another window too), the 30 s
  status poll stretches to 2 min (a moved `busy` refreshes it at once), and the runs list keeps
  checking when nothing runs. Whenever it isn't live everything polls exactly as before.
- Desktop: macOS / Linux in-process handler streams like the browser (test), Windows already uses
  the loopback bridge for SSE. No UI change, no new strings.
- Tests: `webui/events_test.go` — reads send nothing, a notification moves notif + rev, a run
  moves busy only, the read mark moves notif, the watcher stops with the last stream; 401 anon,
  429 over the cap, heartbeat, stream ends after the session is deleted; Stop ends streams in
  well under its timeout; desktop handler; the client under node with two tabs (one stream, relay,
  bell / status refresh only on their own token, bad JSON ignored, backoff 1 s → 2 s, stale →
  reconnect, sign-out hands the lock on). `rev_test.go` follows the new runs-list poll.

**Learned** — n8n-io/n8n `packages/cli/src/push/sse.push.ts` + `abstract.push.ts` (one push
connection per browser session, a newer one replaces the old, `closeAllConnections` on shutdown,
pings on a timer) and `packages/frontend/editor-ui/src/app/push-connection/useEventSourceClient.ts`
+ `useReconnectTimer.ts` (let the browser retry transient drops itself; only a terminal
`readyState === CLOSED` needs an own exponential timer, 1 s doubling to a cap). HTTP/1.1 allows
about six connections per origin, so a stream per tab would starve fetches with a few tabs open —
a Web Lock elects one tab to hold it and BroadcastChannel fans it out. `http.Server.Shutdown`
waits for open streams unless a `RegisterOnShutdown` hook ends them.

**Ideas for later**

1. Carry the run-log "new output" bell on the same stream (one connection on a run page too).
2. Let the tasks page and a task's page follow rev as well (today only Home and Runs are live).
3. Tray menu: unread failures from the same `notif` watcher, without the WebUI open.
4. Push the run detail's live stats (5 s poll) from the stream's `busy` / rev instead.

## 2026-11-02 (04:00): task list and task page follow changes — without stepping on what you're doing

Category: UX / correctness (recent rounds: resource usage, correctness / UX, performance,
features, features). Idea 2 of the 2026-11-02 (00:00) entry: only Home and the runs list were
live. The task list and a task's page showed what they had when opened — a run that started or
finished, a task paused by its failure streak, a pause / edit / delete from another window or the
desktop app only appeared after navigating away and back.

**Done**

- `liveFollow(load, shown, apply, quiet)`: a check for `livePoll` built on `revGate` — when rev
  moved it loads the page's data, compares it with what is on screen (JSON) and repaints only if
  it differs. While the user is busy (`quiet()` false) the new data is held and painted at the
  first quiet check, without another request; a newer change is fetched after that.
- `liveQuiet(box)`: no dialog, drawer or menu open, no focus in a field / inline edit inside the
  page, no text selected there. `keepFocus(box, paint)` puts the focus back on the same row,
  checkbox or ▶ after a repaint (matched by `data-href` / `data-pick` / `data-runnow`), so j / k,
  x and Tab carry on.
- Task list: only `#tbody` repaints — search text (even while typing in it), status chip, skill /
  tag menus, sort, ticked rows (vanished ones dropped) and scroll stay; the count in the head and
  the Export button follow. A new skill or tag redraws the page (menus) only when no rows are ticked
  and the toolbar isn't in use. `livePoll` takes an optional "still this page" test so the list's
  own filter `replaceState` no longer ends its poll.
- Task page: redraws in place from the data just fetched (`swrPut` then `refresh()`, no second
  request, scroll kept) but not while amendments are ticked, the composer holds text, the thread is
  scrolled up, or the user is typing / editing inline. The schedule's "next run" line is shown
  again at once (`ovKeep`) instead of blinking empty until its preview returns. A task deleted
  elsewhere (reads back as archived) → toast "这个任务已在别处删除。" and the list; deleting it here
  stops the follow first so there is no double toast.
- Cadence: every 2 s with the change stream up (a check is free, rev comes from the stream);
  without the stream only while a task's newest run is queued / running — an idle list without
  the stream sends nothing, as before.
- New strings: `td.gone` (zh-CN + en). Tests: `webui/live_follow_test.go` — two reads with nothing
  changed are byte-identical for all five endpoints (no clock-derived fields that would repaint
  every minute), a pause changes list and task, a deleted task reads archived and leaves the list;
  wiring; under node: same data no repaint, unchanged rev no fetch, held while busy and painted
  once without refetch, retry after a failed load, `liveQuiet` cases, focus restored.
- Checked in Chrome at 1024×655 against the demo server: list followed a pause in 0.5 s with the
  search text and the tick kept (one `/api/tasks` request), the running beat appeared, the task
  page showed two new runs, kept a typed composer draft and painted the pause once it was emptied
  and blurred, and a delete from another client went back to the list with the toast.
  Shots: `/workspace/tidebot-shots/2026-11-02-0400-tasks-live-1024x655.png`, `…-task-live-…`.

**Learned** — louislam/uptime-kuma `src/mixins/socket.js` (`updateMonitorIntoList` /
`deleteMonitorFromList` patch the list in place) with `src/components/MonitorList.vue` (search
text and `selectedMonitors` live in the component, so updates never touch them): keep view state
outside the data and repaint only the data part. Our `/api/tasks` and task endpoints were already
stable between reads, so comparing JSON is enough to avoid needless repaints; GET of a deleted task
answers 200 with `archived`, not 404.

**Ideas for later**

1. Skills list / skill page and Spend could use the same `liveFollow` (a new version from the
   optimizer, today's cost while a run goes).
2. A subtle "updated" flash on the rows that changed (Linear-style), honouring reduced motion.
3. When a repaint is held for long (draft in the composer), a small "有更新" hint in the tab bar.

## 2026-11-02 (08:00): Settings › Tags — rename, merge or delete a tag on every task at once

Category: settings UX / features (recent rounds: resource usage, UX / correctness on runs and
tasks). Idea 3 of the 2026-10-29 (04:00) tags entry: a tag could only be changed task by task
(edit form) or by ticking tasks and using the batch bar. A typo ("日服" on six tasks), two
spellings of one group ("周报" / "日报") or a group that is no longer wanted meant opening every
task. The spend page's "by tag" tab and the list filter followed whatever was left.

**Done**

- Settings › Tags (`#/settings/tags`, new nav entry and palette item): every tag in use as a chip
  with "n 个任务" (links to the list filtered by it), rename ✎ and delete 🗑 per row; a filter box
  appears with more than 8 tags; empty state points to Tasks. The task list's tag menu gets a
  small ⚙ link to it ("管理标签").
- Rename dialog (in-app modal, ⌘/Ctrl+Enter works): the new name is checked while typing like the
  server does (trim, leading #, folded spaces, ≤24 characters, no commas); a name another tag
  already uses (case-insensitive) turns the button into 「合并」 and says 「X」已有 n 个任务在用，
  保存后「Y」会并入「X」, taking the existing spelling. Changing only the case is a rename.
- Delete goes through the in-app confirm ("将从 n 个任务上移除这个标签，任务本身不受影响").
- `POST /api/tasks/tags/rename {from,to}` / `delete {tag}`: one transaction over every task
  (archived ones too, so a restored task matches; only live ones are counted), names compared in
  Go with `strings.EqualFold` (SQLite `lower()` folds ASCII only); a task that had both names
  keeps one, in the earlier position. Both answer `before` (the affected tasks' tag lists);
  `restore {before}` writes exactly those back — the toast's 撤销 (10 s). Unknown tasks are
  skipped, lists are validated again, at most 5000 per restore. 404 for a tag no live task has.
  CSRF + session like every edit, parameterised SQL.
- No change to how tags are stored; spend "by tag", list filter and suggestions follow at once
  (the change stream sees the write).
- New strings `setnav.tags`, `tgm.*` (zh-CN + en). Tests: `webui/tag_manage_test.go` — rename
  (case-insensitive old name, archived task changed but not counted), merge (spelling, dedupe,
  order), case-only rename, delete, exact restore of each, refusals (unknown / archived-only /
  same / comma / too long / empty / bad restore / unknown op), unknown task skipped, GET and
  CSRF-less POST change nothing; wiring and no native dialogs; `tagNameCheck` under node.
- Checked in Chrome at 1024×655 against the demo server: six tags listed, merging 周报 into 日报
  shows the hint and 「合并」, the toast's undo brings 周报 back, delete + undo the same.
  Shots: `/workspace/tidebot-shots/2026-11-02-0800-tags-list-1024x655.png`, `…-tags-1024x655.png`.

**Learned** — louislam/uptime-kuma `src/components/settings/Tags.vue` (one settings list, count of
monitors per tag, edit / delete per row with a confirm) and `src/components/TagEditDialog.vue`
(`validate()` checks the new name against `existingTags` and refuses a duplicate). For plain-word
tags refusing is the wrong answer — the user typed the existing name because they mean the same
group — so a duplicate becomes a merge, announced before saving. Returning the "before" state from
a bulk edit makes undo exact without a history table.

**Ideas for later**

1. Show each tag's spend this week beside its count (from the spend "by tag" query).
2. Multi-select in Settings › Tags to merge several tags into one in a single step.
3. `agentctl tags list|rename|delete` on the same endpoints for scripting.

## 2026-11 改造后性能与 BUG

本周（11-03 至 11-08）每轮只做 11-02 大改造（技能组合、可视化 DAG 工作流、依赖检查、上下文规划、前端拆分）之后的性能优化和 BUG 修复。

### 基线（2026-11-03 04:00，`8737c7f`）

环境：Linux amd64，8 核，Go 1.27.3。服务端用 `scripts/demo-webui.sh` 起的演示实例（mock Claude，5 个任务，1 个技能）。数字都是本机实测。

| 指标 | 数值 | 方法 |
| --- | ---: | --- |
| agentd 体积（`-trimpath -s -w`，CGO=0） | 20.03 MB（agentctl 4.26 MB） | `go build` 后 `ls -l` |
| 冷启动到 WebUI 首个应答 | 121–134 ms（5 次，中位 125 ms） | 每次新建 home，启动到 `curl /` 成功 |
| 空闲 RSS | 33.5 MB（重启后 20 s）；种完演示数据约 1 分钟时 40.6 MB | `/proc/<pid>/status` VmRSS，没有浏览器连着 |
| 空闲 CPU | 60 s 内 0.01 s（约 0.02%），13 个线程 | `/proc/<pid>/stat` utime+stime 差值 |
| WebUI 包 | app.js 743 KB / gzip 206 KB；styles.css 260 KB / 49 KB；i18n 各 124 KB / 40–42 KB | 仓库内文件，`gzip -9` |
| Docker 镜像（GHCR 0.2.0 linux/amd64） | 压缩后 117.6 MB（agentd 层 8.9 MB，其余是 node:22-slim 和 apt） | 读 registry manifest 的层大小；本机没有 docker，没法本地构建 |
| API 延迟（gzip，30 次） | overview p50 1.07 / p95 2.15 ms；tasks 0.84 / 1.08；runs 0.84 / 1.19；dashboard 1.08 / 1.38；settings 1.23 / 1.99；spend 1.01 / 1.26；skills 0.58 / 0.78；workflows 0.13 / 0.24；rev 0.10 / 0.22 ms | 本机 keep-alive 连接，Python `http.client` |
| `go test -race ./...` | 38 个包全部通过（webui 214 s，app 200 s） | `go test -race -count=1 -timeout 20m ./...` |
| 静态检查 | `go vet` 干净；staticcheck 只有测试辅助函数里一处没用到的 err（`version/service.go:344`） | staticcheck（关掉风格类规则） |

工作流实测：两步 DAG 跑完 7 s，状态顺序正确；中途停止后，父运行记为 canceled，子运行记为 canceled，还没开始的步骤记为「workflow stopped before this node started」。

### 发现（按优先级）

1. **P0 已修 · 打不开的页面一直显示骨架屏**：失败很快的请求（运行、任务、工作流、工作流执行被删掉或 id 不对时返回 404/400）会先显示错误，200 ms 后骨架屏定时器又把它盖掉。页面就一直停在骨架屏，`aria-busy=true`，也没有重试按钮。从通知或历史链接打开已删的工作流执行必然遇到。在 10/10 个场景（5 个路由 × 中英文）里复现。另外，已经离开的页面如果后来才失败，会把错误画到新页面上。
2. **P1 已修 · 工作流和技能组合的服务端报错没有翻译**：校验和执行时的错误文案都是 Go 里写死的英文，中文界面也直接显示原文，比如「workflow needs 1-32 nodes」「workflow stopped before this node started」，用户停止时正在跑的步骤显示「context canceled」。需要错误码加 i18n 映射。
3. **P1 已修 · 1024×655 下工作流编辑器的「步骤设置」在画布下面**：选中一个节点后要往下滚大约 700 px 才能编辑，画布和设置看不到同一屏。可以考虑窄屏下改成右侧抽屉或者跟画布并排（要先确认宽屏的样子，不改设计方向）。
4. **P1 已核实（不用改） · `#/skills/<不存在的 id>` 返回 400 而不是 404**：页面显示的是服务端原文，不是「找不到」。11-03 08:00 复查：页面显示的是前端自己的「找不到这个技能。」（中英文都对），有错误和「重试」。两个 400 来自 `skills.optimize_settings` 和 `skills.compare` 两个 RPC，前端已经 `catch` 掉，不影响页面。骨架屏那轮（#1）修好之后这一条就不再出现。
5. **P2 · WebUI 是单个 743 KB 的包**：工作流画布、依赖检查这些新代码每个页面都会加载，注释也一起发出去。可以在 `build-webui.py` 里去掉注释、压缩空白，对比 gzip 前后的大小，并确认 CSP 和测试不受影响。
6. **P2 · `workflow_runs` 和 `workflow_run_nodes` 不会清理**：每个节点的输出最多 128 KB，单次执行最多 32 个节点。工作流删除只是软删除，历史执行一直保留。要评估数据目录增长，看是否纳入「设置 › 数据」的清理统计。
7. **P1 已修 · Runner 的 `OnStart` 早于入队**：`startQuickRunAsync` 拿到 id 时，运行还没进等待队列，`QueuePos` 会短暂为 0。如果调度慢一拍，正好赶上空出来的槽位，就会跳过「排队后再检查」（`BeforeStart` 只在等过之后才执行）。CI 上 Go 1.27 两次偶发失败（`TestUserStopQueuedAndRunning` 报 queue pos 0，`TestQueuedRunSkippedWhenBudgetRanOut` 超时）都是这个原因。本轮先让两个测试等运行真正入队；产品上可以考虑在入队之后再调用 OnStart。
8. **P2 · Docker 镜像的大头是 node 基础镜像**：agentd 只占 8.9 MB，镜像压缩后 117.6 MB。这是为了跑 claude CLI 的取舍，先记录，不改。

### 本轮修复：页面加载失败时显示错误和重试，不再被骨架屏盖住

- `route()` 每次调用拿一个序号，失败统一交给 `routeFailed()` 处理：先 `mountSeq++`，让还没触发的骨架屏定时器失效；再去掉 `aria-busy`，画出错误和「重试」。只有最新的那次路由能画错误，已经离开的页面晚到的失败直接忽略。登录失效照旧交给登录页。
- 404 显示新增的 `err.not_found`（「找不到这项内容，可能已被删除。」/「Not found. It may have been deleted.」），其他错误照旧显示服务端原文。顶栏标题跟侧栏当前选中的分区一致，不再显示上一个页面（原来显示「首页」）。
- 测试：`webui/route_error_test.go` 检查 route() 的接线，并在 node 下跑：快速 404 后骨架屏定时器失效、aria-busy 去掉、重试已接好、顶栏分区正确；500 保留原文；离开后晚到的失败不覆盖新页面；登录错误不画。用改动前的 app.js 跑这个测试会失败。

| 指标 | 修复前 | 修复后 |
| --- | --- | --- |
| 5 个不存在的路由 × 中英文，3 s 后仍是骨架屏（aria-busy） | 10/10 | 0/10 |
| 同上，3 s 后能看到错误和「重试」 | 0/10（错误只出现约 100 ms 就被盖掉） | 10/10 |
| app.js | 743 KB / gzip 206.0 KB | 743.6 KB / gzip 206.4 KB（+0.4 KB） |

方法：headless Chrome，1024×655，每 100 ms 采样一次 `#page`，持续 3 s。修复前用 `8737c7f` 的构建跑在同一份演示数据的副本上。截图：`/workspace/tidebot-shots/2026-11-03-0400-route-error-{zh-CN,en}.png`。

**参考**：TanStack/query `packages/query-core/src/query.ts` 的 reducer 在 `error` 分支里把 `fetchStatus` 同时设回 `idle`，失败本身就结束加载态，不会出现「失败了但还在加载」的组合。tidebot 照这个思路做：失败时取消骨架屏定时器并去掉 aria-busy。

### 本轮修复：工作流和技能组合的报错按界面语言显示（#2）

- 新增 `internal/webui/errinfo.go`：一张锚定的正则表，把 workflow、skillstore、tasksvc 里的英文报错对上稳定的错误码和参数（步骤 ID、上限、引用名、状态等），共 82 个码。「node X: …」这类包装的报错会继续解析里层的原因（最多 3 层）。不认识的消息不加码，照旧显示原文。Go 里的报错文本一字没改，CLI、日志和旧页面不受影响。
- 工作流接口（保存、读取、运行、停止、执行列表和详情）和技能组合接口（保存、读取、导入）的报错在原来的 `error` 之外多返回一个 `error_info`。执行详情和执行列表给 run 和每个步骤的 `error` 也附上 `error_info`，**以前存下的执行记录也能翻译**，不用迁移数据库。
- 前端新增 `errInfoText()`：`api()` 收到带 `error_info` 的报错时，`e.message` 直接是当前语言的文案，所以工作流编辑器、运行弹窗、技能组合编辑器这些原本显示 `e.message` 的地方都不用改。执行页的 run 和步骤报错也改用它。状态参数会翻译成「失败 / 已取消」等，页面不认识的码退回原文。
- i18n 新增 82 个 `wfe.*` 键（中英文）。`sql: no rows in result set` 单独用一个中性的码，不会在「技能 X 不可用」里层被说成「找不到技能组合」。
- 测试：`errinfo_test.go`。①每个码中英文都有文案，文案里的占位符都是这个码实际带的参数，也没有孤立的 `wfe.*` 键；②直接调真实的 `workflow.Validate`、`tasksvc.NormalizeBindings`、`skillstore.ValidateSkillSetDetails` 造出 16 种工作流错误和 7 种组合错误，逐一检查码和参数。以后 Go 里改了措辞，这里会失败，不会悄悄又显示英文；③接口测试：校验报错、404、409 和失败执行里每个步骤的 `error_info`，同时确认英文 `error` 仍在；④在 node 下跑 `errInfoText`：嵌套原因、状态翻译、未知码回退、参数里的 `{node}` 不会被二次替换。

| 指标（演示实例，中文界面） | 修复前（`f931e5f`） | 修复后 |
| --- | --- | --- |
| 12 种工作流报错（7 种保存校验 + 404 + 停止已结束的执行 409 + 停止后 run 和 2 个步骤的报错），中文界面显示中文 | 0/12 | 12/12 |
| 5 种技能组合报错（少于两个技能、没有名称、技能重复、技能不存在、组合不存在） | 0/5 | 5/5 |
| 修复前存下的那次执行，换新版本后再打开 | 3 条英文 | 3 条中文（「已手动停止。」「执行中被停止。」「工作流停止时这个步骤还没开始。」） |
| `GET /api/workflow-runs/<id>`（2 个步骤，60 次取后 50 次） | p50 0.36 / p95 0.65 ms，556 B | p50 0.41 / p95 0.60 ms，583 B |
| `explainError` 单条消息 | — | 命中 1.6 µs；嵌套两层 12 µs；都不命中 3.3 µs、0 次分配。一页执行最多 33 条，不到 0.5 ms |
| app.js | 761.5 KB / gzip 211.3 KB | 762.3 KB / gzip 211.7 KB（+0.3 KB） |
| zh-CN.json / en.json（gzip） | 43.3 / 40.5 KB | 45.0 / 42.1 KB |

方法：同一份演示数据复制两份，分别用 `f931e5f` 和本轮的构建跑（端口 17432 / 17431）。用 headless Chrome 在 1024×655 下打开执行页和新建工作流页，读 `.notice.bad` 和 `#wf-error`。接口用 Python 脚本逐个触发，看有没有 `error_info`。截图：`/workspace/tidebot-shots/2026-11-03-0800-wf-errors-{zh-CN,en}.png`。

**参考**：langgenius/dify `api/libs/exception.py` 的 `BaseHTTPException`，响应体同时带稳定的 `code` 和面向人的 `message`，前端按 code 处理。tidebot 也是码和英文原文一起返回。不同的是 tidebot 不在每个报错的地方手写错误类，而是在展示层集中匹配，这样历史执行里早就存成英文的报错也能翻译。

**心得**：报错先存成文本、后面才要翻译时，在展示层集中做匹配，比回头去改每个 `fmt.Errorf` 成本低，还能顺带覆盖历史数据。代价是匹配依赖英文措辞，所以测试必须调真实的校验函数，不能手抄字符串。

**后续想法**：
- 技能组合评测（`x.error`）和依赖检查（`r.error`）的报错还是原文，可以按同样的方式补上码。
- 子运行失败时里层的 `detail` 是 Claude 或提供商的原文，比如限流、额度用完。可以复用 `policy.Classify` 的分类，给出「限流，稍后重试」这类本地化提示。
- 运行（runs）页的 `error_message` 也可以接入 `error_info`。

### 本轮优化：Git 技能仓库扫描和安装改成批量读文件（11-03 新功能 `0d64eaf`）

- 问题：`skillrepo` 每读一个文件就起一个 `git cat-file blob` 进程。扫描时每个 SKILL.md 一个，安装时技能里每个文件一个。每次 Git 调用结束后（以及运行中每秒）还要遍历整个仓库缓存目录算大小，只读命令也算。300 个文件的技能安装就要起 300 个 git 进程、遍历 300 次缓存目录。Windows 和 macOS 上起进程比 Linux 慢得多，差距会更大。
- 改法：新增 `readBlobs()`，用一个 `git cat-file --batch` 进程从 stdin 读 OID 列表，严格核对返回的 OID、类型和大小（缺失、大小不符、多出或截断的输出都按 `invalid_snapshot` 拒绝）。每批最多 8 MiB 内容，超过就分批，恶意仓库放很多大 SKILL.md 也不会一次占满内存。扫描先遍历目录树收集候选，再一次读出所有 SKILL.md。缓存大小检查只在 `init`、`fetch`、`update-ref` 这类会写缓存的命令上做，256 MiB 上限照旧。安全限制（协议白名单、环境变量清理、输出上限、文件模式和大小检查）都没动。
- 测试：`skillrepo/git_perf_test.go`。①40 个技能 × 30 个文件，扫描只起 1 个 cat-file，Git 进程总数不超过 6；安装一个 30 个文件的技能只起 3 个进程，内容逐字节一致；②4 个 3 MiB 文件分 2–3 批读出，内容一致；③6 种伪造的 cat-file 应答（missing、大小不符、OID 不符、类型不对、截断、多余输出）全部拒绝；④缓存超限时只读命令照常执行，写命令仍报 `cache_limit`。`go test -race -count=3` 通过。`TIDEBOT_PERF=1` 可以单独跑计时。

| 场景（本机 Linux，8 核，git 2.47；扫描时间已减去 fetch） | 优化前（`c878a5f`） | 优化后 |
| --- | ---: | ---: |
| 扫描 50 个技能 × 10 个文件 | 约 70 ms，cat-file 进程 50 个 | 约 10 ms，1 个 |
| 扫描 200 个技能 × 10 个文件 | 约 230 ms，200 个 | 约 24 ms，1 个 |
| 安装一个 300 个文件的技能 | 321–334 ms，300 个 | 12 ms，1 个 |
| 安装一个 10 个文件的技能 | 14–16 ms，10 个 | 4–7 ms，1 个 |

实际仓库：`TIDEBOT_TEST_SKILL_REPO_URL=https://github.com/anthropics/skills` 的联网测试照常通过（20 个候选）。

**参考**：go-gitea/gitea `modules/git/batch_reader.go` 用长驻的 `git cat-file --batch` 读对象，不再每个对象起一个进程。tidebot 的一次扫描或安装就是一批固定的 OID，所以没必要长驻，每次操作起一个就够了，用完就退出，不会留下常驻进程。

**心得**：外部进程的启动成本在 Linux 上只有约 1 ms，测试里看不出来，到了 Windows（杀毒软件还会扫描）就是每个几十毫秒。凡是按文件或按条目循环调外部命令的地方，都要先看能不能批量做。

**后续想法**：
- 扫描时 `summarize()` 对每个候选都遍历一遍整棵树，复杂度是候选数 × 条目数。`ls-tree -r -t` 的输出里同一目录下的条目是连续的，可以按区间切片，降到线性。
- 扫描的大头现在是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省很多流量，但要先确认服务端支持，以及失败时怎么回退。

### 本轮修复：1024×655 下工作流编辑器的「步骤设置」放回画布右侧（#3）

- 问题：窗口宽度不到 1250 px 时，`.wf-designer` 变成「技能库 160 px + 画布」两列，「步骤设置」单独占一整行，排到画布下面。1024×655 下选中节点后，名称输入框在页面 y=979 处，要往下滚约 700 px 才能编辑，画布和设置不在同一屏。画布上方的提示还写着「选择节点后可在右侧表单编辑依赖」，跟实际位置对不上。
- 改法：只改 CSS，只在 901–1250 px 生效。布局改成「画布 + 300 px 步骤设置」两列。技能库变成两列上方的一条横栏（标题、提示、技能、技能组合、流程控制排成一行，最高 112 px，技能多了就在栏内滚动，不会把画布往下推）。步骤设置 `position: sticky` 停在顶栏下方，最大高度是视口高度减去顶栏，内容多就在里面滚动。宽屏（>1250 px）的三列布局和窄屏（≤900 px，侧栏收起）的堆叠布局都不变，也没有改 JS 和文案。
- 测试：`webui/workflow_narrow_layout_test.go` 检查 901–1250 px 这段规则（两列、横栏、栏高上限、sticky），并确认后面没有别的 ≤1250 px 规则把它覆盖，≤900 px 的堆叠布局也还在。用改动前的 styles.css 跑会失败。`go test ./internal/webui` 全部通过。

| 指标（演示实例，新建工作流 → 载入示例 → 选中「结果是否为空」） | 修复前 | 修复后 |
| --- | ---: | ---: |
| 1024×655：步骤设置「名称」输入框的位置 | y=979（视口外，要往下滚约 700 px） | y=512；滚到画布顶部后是 y=284，画布和设置在同一屏 |
| 1024×655：页面总高度 | 1641 px | 960 px |
| 1024×655：画布可视区宽 × 高 | 601 × 406 px | 461 × 406 px（可以横向滚动，也能缩放） |
| 1100 / 1250 px 宽：名称输入框位置 | 都在 y≈978 | y=511，设置在右侧 |
| 1440×900、1280×655、900×655 | — | 跟修复前逐像素一致（三列 / 三列 / 堆叠） |
| 横向溢出（中英文，石墨 / 潮汐 / 午夜） | — | 都没有 |

方法：Playwright + Chrome，读 `getBoundingClientRect()`。截图：`/workspace/tidebot-shots/2026-11-03-1600-wf-editor-1024x655-{zh-CN,midnight,tide}.png`（午夜那张是英文界面）。

**参考**：langgenius/dify `web/app/components/workflow/panel/index.tsx`：选中节点后，`NodePanel` 放在一个 `absolute top-14 right-0 bottom-1` 的容器里，固定在画布右侧、顶栏下方，不随页面往下排。tidebot 保留现有的三列设计，只在中等宽度把技能库压成横栏，把右侧让给步骤设置，再用 sticky 达到同样的「设置面板一直在画布旁边」。

**心得**：断点不能只看视口宽度，要按内容区实际宽度算（1024 的窗口去掉侧栏只剩约 800 px）。三列放不下时，先把最不常用的那一列压扁，不要把最常用的编辑面板挤到最下面。

**后续想法**：
- 画布在 1024 下只能同时看到约 2.5 个节点。可以在选中节点时自动把它滚到可视区中间，或者默认缩放跟着画布宽度变。
- 工作流执行页运行中每 2 秒轮询，只要有变化就整页重新 `mount`，展开的输出和滚动位置可能被重置。可以改成只局部更新步骤卡片，或者接入现有的 SSE。


## 会话 + 能力包

方案：会话里让 tidebot 找、装、绑定能力包（技能、CLI、MCP、密钥），所有写操作只能通过服务端生成、用户点击的确认卡执行。分期：第一刀安全底座 → P0 会话（含运行续聊）→ P1 能力包核心和技能、确认卡、按绑定注入、扩展页 → P2 托管依赖和本地 MCP → P3 远程 MCP OAuth、Claude Code 插件包（hooks 不启用）、生命周期、手动「优化这个技能」。没做完的界面不进导航。

### 2026-11-03 第一刀：安全底座（对现有所有运行生效）

**Done**

- **所有运行都不能改 agent 配置。** 每次运行的 `--disallowedTools` 都追加一组规则（`guard.AgentConfigDeny`）：`Edit(//**/.claude/**)`、`.codex`、`.cursor`、`.gemini`、`.agents`、`.config/opencode`，以及 `.mcp.json`、`.claude.json`、`CLAUDE.md`、`CLAUDE.local.md`、`AGENTS.md`、`GEMINI.md`；外加 `claude mcp add*`、`claude mcp remove`、`claude plugin`、`npx skills`、`dws skill` 这些往 agent 目录装东西的命令（Bash 和 PowerShell 各一条）。`//**/` 从文件系统根开始匹配，所以工作目录、`--add-dir` 目录和家目录都覆盖到，Windows 上跨盘符也生效。只读模式原有的 deny 列表合并进同一个 `--disallowedTools`，不重复传参，也不改调用方共用的切片。可修改模式（直接改原目录）同样带这组规则。
- **护栏同步加了 `agent-config` 规则**（`guard.Check`）：Write/Edit 的路径落在上述目录或文件上、Bash 里出现这些安装命令或往这些路径重定向/tee/cp/mv/mkdir/sed -i，都拒绝。现在的运行都是 `--bare`，钩子不执行，这条主要给以后的非 bare 模式和单测兜底，真正起作用的是上面的 deny 规则。
- **所有运行都加 `--strict-mcp-config`**（调用方已经传了的不重复加），Claude Code 只用 tidebot 给的 MCP 配置。
- **插件 MCP 连接器只给绑定了它的运行。** 以前所有已启用插件的连接器写进全局 `<data>/mcp-plugins.json` 传给每次运行。现在按运行计算：运行的允许工具、提示词、系统提示文件、附带技能的 `SKILL.md` 里点名了 `mcp__<插件>__<连接器>[__工具]`（支持 `mcp__x__*` 通配），或技能 `tidebot.json` 里声明了 `mcp` 依赖，才算绑定。配置写到 `<data>/run-mcp/mcp-*.json`（0600），运行结束就删；启动时清掉残留和旧的全局文件（里面有连接器密钥）。dry run 照旧去掉有副作用的连接器。
  - 没有做「旧连接器迁移成默认绑定」：运行都是 `dontAsk`，没被允许的 MCP 工具本来就调用不了，只多启动进程、多占上下文、多暴露密钥。官方打包任务（如每日摘要）都在 `allowed_tools` 里点名了连接器工具，不受影响。
- 测试：`guard/agentconfig_test.go`（路径和命令的拦截/放行样例、deny 规则里不能有 `Write(path)` 和逗号）；`app/runmcp_test.go`（未绑定的运行拿不到连接器和密钥、按允许工具/通配/技能文本绑定、前缀相似的插件不误绑、调用方的 MCP 配置不被替换、deny 合并成一个参数、运行结束配置文件删除、旧全局文件清理）；`startrun_test` 改成检查可修改模式仍带 agent 配置规则。

**Learned**

- 用本机 Claude Code 2.1.301 + 本地假 Messages API（SSE，返回指定的 tool_use）实测：`--bare --permission-mode dontAsk` 下，`Edit` 写 `CLAUDE.md`、`sub/.claude/settings.json` 都被拒（「File is in a directory that is denied by your permission settings」，进 `permission_denials`），普通文件照常写；Bash `echo x > AGENTS.md` 和 `claude mcp add …` 被拒，`echo x > notes2.txt` 正常。`--bare` 下没有 Write 工具，Edit 用空 `old_string` 新建文件，同样受 Edit 规则约束。
- `--disallowedTools` 是可变参数，后面紧跟的位置参数会被当成工具名吞掉；tidebot 的提示词都跟在 `-p` 后面，不受影响，但新代码不要把提示词放在最后。
- 官方文档：`Write(path)`、`NotebookEdit(path)` 规则永远不会匹配，只能写 `Edit(path)`；Edit deny 也覆盖 Bash 里识别出的文件命令和重定向，但管不了脚本自己打开文件（要靠 sandbox，P4）。

**Ideas for later**

- P0 下一片：`sessions` 表 + `claude -p --resume`（会话轮次去掉 `--no-session-persistence`，转录只写 `<data>/claude-config`），先做后端和「验证 `~/.claude` 没有新文件」的测试，界面不进导航。
- 把「本次运行用了哪些连接器」记进运行元数据，运行详情里显示（P1 绑定可视化的前置）。
- 假 Messages API 可以做成 `testdata` 里的可选集成测试（本机有 claude 时才跑），持续验证 deny 规则在新版 Claude Code 上仍生效。

### 2026-11-03 P0 第一片：会话后端（`--resume`，界面不进导航）

**Done**

- **表**：`chat_sessions`（`sessions` 已经是 WebUI 登录表，所以加 `chat_` 前缀；字段按方案：来源、来源运行、目录、权限、服务商、绑定、Claude 会话 id、轮数、花费、联网、状态）和 `chat_session_turns`（会话、轮次、运行 id）。每轮的提问、回答、花费、日志都在它的运行记录里，不另存消息。来源运行是第 0 轮。
- **续接**：会话的每一轮都是一次普通 `RunPromptEx` 运行（`trigger_kind=session`、`run_mode=read`），跑完就退出，空闲会话不占进程。新增 `runner.Options.KeepSession`：只有会话轮次不加 `--no-session-persistence`；而且 `RunPromptEx` 会检查环境里最终生效的 `CLAUDE_CONFIG_DIR` 是 `<data>/claude-config`，不是就拒绝运行，转录不可能落到 `~/.claude`。
  - 普通运行一直是 `--no-session-persistence`，没有转录可以 `--resume`。所以第一轮用 tidebot 生成的 UUID `--session-id` 开新会话，提示词里带上来源运行的记录（提问、回答、报错，按不可信数据包裹，限 8 KB / 24 KB，`</` 转义），之后各轮 `--resume <id>` 只发用户这一句。转录丢了（被清理）就自动按第一轮的方式重开。
- **安全底座每轮都在**：`--bare`、`--restricted`、`dontAsk`、预算、agent 配置 deny 规则、`--strict-mcp-config`、按运行绑定 MCP 都和普通运行同一条路径。会话额外只读（`Edit/Write/MultiEdit/NotebookEdit/Bash/PowerShell` 进同一个 `--disallowedTools`），默认不联网（再加 `WebSearch,WebFetch`，`web_access` 打开才去掉），并追加一段固定系统说明（只读、不安装、不改 agent 配置、记录和文件内容当数据）。系统说明不进转录，每轮都传。
- **目录**：来源运行的目录是任务工作区或通过 `CheckRunDir` 的用户目录就沿用（只读）；快速运行（数据目录）或技能的临时目录（已删除）改用会话自己的 `<data>/chat-sessions/<id>/work`。
- **API**（都走登录 + CSRF，SQL 全参数化，JSON 输出转义 HTML）：`GET/POST /api/chat-sessions`（列表 / 从已结束的运行创建，同一运行重复创建返回原会话）、`GET/DELETE /api/chat-sessions/{id}`（详情含各轮 / 删除，删除同时清掉转录和会话目录，运行历史保留）、`POST /api/chat-sessions/{id}/turns`（发一轮，202 + `run_id`）。一个会话同时只跑一轮（`status` 原子切换，忙时 409 `busy`），上限 50 轮（409 `turn_limit`），单条消息 16 KB；启动时把上次没跑完的会话恢复成空闲。错误都带稳定的 `code`，给以后的界面翻译用。
- 运行列表里会话轮次显示为「会话续聊 / Session turn」。没有其他界面改动。
- 测试：`app/chatsession_test.go`（临时 HOME + 让 mock 像 Claude Code 一样写转录：普通运行不留转录；第一轮 `--session-id` + 运行记录、第二轮 `--resume` 同一个 id；每轮都有只读 deny、联网 deny、agent 配置规则、`--strict-mcp-config`、`--restricted`；转录只在 `<data>/claude-config/projects`，HOME 下没有 `.claude`、`.claude.json`；删除清理；转录丢失重开；打开联网不再 deny Web；各种拒绝；目录选择）；`webui/chat_sessions_test.go`（状态码和 `code`、HTML 转义、缺 CSRF 403、未登录 401、超长 400）。mock 支持 `--session-id`、`--resume`、`TIDEBOT_MOCK_TRANSCRIPTS=1`，提示词带引号时结果 JSON 不再坏。

**Learned**

- 用本机 Claude Code 2.1.301 + 本地假 Messages API 实测：`CLAUDE_CONFIG_DIR` 指向别处时，转录写在 `<dir>/projects/<目录名转义>/<id>.jsonl`，HOME 下什么都不写（连 `.claude.json` 也在 `<dir>` 里）。`--resume <id>` **在别的工作目录也能找到**并追加到原文件；`--session-id <uuid>` 能指定新会话的 id；`--resume` 时 `--disallowedTools` 照样生效（请求里只剩 `Read`）；找不到会话时 stdout 仍是一条 `is_error` 的 result，退出码 0，stderr 是「No conversation found with session ID」。`--append-system-prompt` 不进转录，要每轮重传。
- `--bare` 下内置工具只有 `Bash`、`Edit`、`Read`，`--restricted` 再去掉 `Bash`；所以会话现在实际只有 `Read`（没有 Glob/Grep），够看文件但不方便搜，后面要评估要不要显式 `--tools Read,Glob,Grep`。

**Ideas for later**

- **P0 下一片：运行页「继续对话」**：运行详情底部输入框（运行结束后出现），发送即 `POST /api/chat-sessions` + `/turns`，同页按轮显示提问、回答（复用运行日志和实时流组件）、每轮花费；忙时禁用发送；中英文、三套主题、1024×655，截图。
- 再下一片：会话页（列表、新建空白会话 `origin=chat`、标签栏、轮数和花费上限显示、删除确认用应用内弹窗），会话作为绑定对象。
- 来源运行带技能时，后续轮次没有重新挂技能（只读场景够用，但技能自带的参考文件读不到）；需要时按来源运行的 `skill_version_id` 重新 stage。
- 会话轮次现在和快速运行一样会发「运行完成」通知；有了会话页后改成只在页面不在前台时通知。
- 假 Messages API 做成可选集成测试（本机有 claude 才跑），持续验证 `--resume` + deny 规则在新版 Claude Code 上的行为。

### 2026-11-03 P0 第二片：运行页「继续对话」

**Done**

- **运行详情底部的续聊框。** 运行结束（成功、失败、超时、已停止）后，回答和日志下面出现一个输入框。第一次发送先 `POST /api/chat-sessions`（同一个运行重复创建返回原会话），再 `POST /api/chat-sessions/{id}/turns`；以后直接发 turns。输入框随内容长高（最高 40% 视口），草稿按运行存在 sessionStorage，页面刷新、软刷新都不丢；发送不加快捷键，只点「发送」。
- **同页按轮显示。** 分隔线「继续对话」下按顺序列出各轮：右侧是提问气泡（悬停看时间），下面是回答卡（Markdown、复制、本轮花费、打开这一轮的运行看完整日志）。正在回答的一轮显示「正在回答 · N 秒」、停止按钮，以及这一轮运行事件流的实时行（和运行日志同样的分类和颜色，工具调用只显示命令/路径预览，最多留 200 行，在卡内滚动）。失败的一轮显示状态和翻译过的错误。
- **不闪。** 打开有会话的运行时，会话详情在挂载前一起取回，轮次和页面一次画出，没有骨架屏；轮询时按轮比较 HTML，只重画变了的那一轮，正在回答那一轮的实时行不会被冲掉。忙时每 1.5 秒轮询（页面隐藏时暂停），答完停止。
- **状态。** 一轮在跑（或 409 `busy`）时禁用发送，提示「正在回答上一条」；到 50 轮（新增 `turn_max` 字段）时输入框禁用、显示「已达上限」。轮数和续聊合计花费在 `2/50 轮` 的悬停提示里。所有错误 `code`（`busy`、`turn_limit`、`run_not_finished`、`run_not_found`、`not_found`、`invalid`、`too_long`）都有中英文。「只读」「不联网」是输入框下面两个 11 px 的小标签，说明在悬停提示里；会话开了联网就不显示「不联网」。
- **会话的后续轮次自己的运行页**：标题行多一个「会话第 N 轮」小标签，链回来源运行看完整对话；标题用「会话续聊 #xxxx」；隐藏「重跑」「编辑后重跑」「存为任务」（脱离会话的单条消息没有意义）。运行详情接口新增 `chat_session {id, turn, origin_run_id}`。
- **修复**：会话和每轮的 `cost_usd` 原来是真美元，运行的 `cost_usd` 是显示币种；显示币种设成人民币时，同一页上两种金额对不上。现在会话、轮次、列表都换算成显示币种。
- 入口直接可见（就是原来的「运行续聊」需求）；单独的会话页和导航仍然不加。
- 测试：`webui/run_chat_test.go`：运行详情的 `chat_session`（来源运行是第 0 轮、续聊轮次、无会话、未接入时都不返回）；用 node 跑 `src/run-chat.js`：什么时候出现输入框、预取的轮次直接画出且不重复来源运行、提问和错误转义、运行中/排队/失败/记录已删除各状态、错误码翻译和兜底、实时行的工具预览和转义、不用原生对话框、不绕过 `api()`；chat_sessions.go 里每个错误码在两种语言里都有文案。`app/chatsession_test.go`：`turn_max`，显示币种换成人民币后会话、轮次、列表的金额都按汇率换算。mock 的会话第一轮只回答追问本身，新增 `TIDEBOT_MOCK_REPLY_MAP`（按提示词里的文字返回指定回答，截图用）。

截图：`/workspace/tidebot-shots/2026-11-03-run-continue-chat-graphite-1024x655.png`（石墨，1024×655，两轮续聊 + 输入框）。另外在潮汐、午夜（英文）、石墨深色下检查过，1024 宽没有横向溢出。

**参考**：siteboon/claudecodeui `src/modules/chat/composer/ActivityIndicator.tsx`：回合进行中时，在输入区上方用一行「动作 · 已用秒数 · 中断」代替大块 loading；`QueuedMessageCard.tsx`：输入区自己说明现在为什么不能直接发。tidebot 借了「正在回答 · N 秒 · 停止」这一行，没有做排队（一个会话同时只跑一轮，忙时直接禁用并说明原因）。

**Learned**

- 运行页的 `logView` 用固定 id 和全局 `state.es`，同一页放第二个会把主日志的流关掉。续聊的实时行用自己的 EventSource（路由切换时和主日志一起关），只复用 `classifyLog` 和日志行样式。
- SWR 缓存的 GET 在后台刷新后数据变了会整页软刷新；轮询会话必须用 `fresh`，不然每次轮询都可能把页面重挂一遍。

**Ideas for later**

- **P0 下一片：会话页**：导航「会话」、列表（标题、来源、轮数、花费、最近活动）、新建空白会话（`origin=chat`）、会话详情复用本片的对话组件、删除用应用内确认弹窗；运行页的分隔线旁加「在会话中打开」。
- 打开联网的开关（会话级，确认卡说明会联网）；现在 API 支持 `web_access`，界面还没有入口。
- 订阅套餐的轮次花费总是 $0.0000，可以像运行页一样显示「订阅套餐」标记，并把 token 数放进悬停提示。
- 续聊轮次完成后的「运行完成」通知：用户就在这一页时不必再弹。
- 长会话（几十轮）时只先画最近 10 轮，往上滚再加载更早的。

### 2026-11-03 P0 第三片：会话页（导航「会话」）

**Done**

- **导航加「会话」**（首页下面，青色图标），路由 `#/chat`、`#/chat/<id>`。左边 168 px 会话列表（最近活动在前；标题一行、「今天 · N 轮」一行，来自运行的带运行图标，正在回答的带小圆点；最近活动、轮数、花费在悬停提示里），右边是标题行 + 对话流 + 输入框，对话流在两者之间单独滚动，整页不滚，1024×655 下放得下两轮回答。
- **新建空白会话**：`#/chat` 就是新会话（空状态说明只读、不联网、每条消息都花钱）。第一条消息先 `POST /api/chat-sessions {"origin":"chat"}` 再发 turns，成功后跳到 `#/chat/<id>`；第一条没发出去就把刚建的空会话删掉，列表里不留「新会话」空壳。后端：`origin=chat` 不需要 `run_id`，目录用会话自己的 `<data>/chat-sessions/<id>/work`，服务商固定为创建时的默认服务商，标题为空时取第一条消息（`UPDATE … CASE WHEN title=''`，和切换 running 同一条语句）。系统说明改成通用的（不再假定「接着一次运行」）。`origin` 只接受空、`run`、`chat`，其他 400 `invalid`。
- **会话详情**：来自运行的会话，那次运行显示为第一轮（提问气泡限高 120 px 可滚动），标题旁「来自运行」链回运行页；每轮、实时行、停止、复制、轮数和花费、忙时禁用发送、到上限禁用，全部复用运行页的续聊组件。输入框下多一个目录标签（目录名，完整路径在悬停提示里；没有目录的显示「空目录」）。
- **删除**：标题行垃圾桶 → 应用内确认弹窗（说明每轮的运行记录仍保留）→ `DELETE`（后端清转录和会话目录）→ 回到新会话；正在回答时 409 `busy` 用翻译过的提示。
- **运行页**：「继续对话」分隔线右边加「在会话中打开」，有会话后才出现（第一次发送后即时出现）。
- **重构**：`bindRunChat` 拆出通用的 `bindChat(sec, o)`（会话 id、草稿键、预取、显示哪些轮、创建函数、`onPaint`/`onGone`/`onSent` 钩子、占位和发送提示文案）和 `rcBoxHtml(o)`，运行页行为不变（原有 node 测试全过）。会话页只在列表里替换当前那一行（忙碌点、轮数、标题），不重画列表；对话在底部时新内容自动贴底，往上翻时不打扰。
- 测试：`app/chatsession_test.go TestChatSessionBlank`（空白会话的字段、两个空白会话不合并、第一轮 `--session-id` 且提示词里没有运行记录、只读/联网/agent 配置 deny、标题取第一条消息且之后不变、第二轮 `--resume`、HOME 下没有 `.claude`、删除清目录）；`webui/chat_sessions_test.go` 加空白创建和非法 `origin`；新增 `webui/chat_page_test.go`（node 跑 `chat-page.js` + `run-chat.js`：列表转义、忙碌点、来自运行、复数、目录标签含 Windows 路径、新会话/已有会话/空列表、来自运行的链接防注入、运行页输入框不变、「在会话中打开」链接；bundle 里导航、路由、空白创建、应用内确认弹窗）。
- 用 mock + 无头 Chrome 走了一遍：导航进入 → 发第一条 → 跳到会话页、列表小圆点和实时行出现、发送禁用 → 答完圆点消失、标题是第一条消息 → 应用内弹窗删除 → 运行页「在会话中打开」链接正确；没有原生对话框、没有页面错误。石墨浅/深、潮汐、午夜、英文在 1024×655 下都没有溢出。

截图：`/workspace/tidebot-shots/2026-11-03-chat-sessions-page-graphite-1024x655.png`。

**参考**：已批准线框 `wire-session-confirm.png`（168 px 列表 + 对话流 + 输入框下的标签行）；siteboon/claudecodeui `src/modules/sidebar/SidebarSessionItem.tsx`（会话列表每项只有标题一行 + 相对时间一行，正在运行的会话在列表里打标记）。

**Learned**

- 会话轮数在一轮答完时才 +1，所以正在回答的第一轮显示「0/50 轮」；够用，但以后可以把「正在回答」的那轮算进显示。
- 演示脚本重启 agentd 时，旧进程如果还占着端口，新进程会直接退出，截图会拿到旧界面；重启前先确认端口释放。

**Ideas for later**

- **P0 下一片：会话作为绑定对象**（`bindings_json` 进运行时，P1 能力包按会话绑定的前置），会话页标签行加「能力 N」。
- 会话级联网开关（确认弹窗说明联网的风险），API 已支持 `web_access`。
- 新会话可选目录（复用运行对话框的目录选择和敏感目录拒绝），现在空白会话只能读自己的空目录。
- 会话改名（标题行点击编辑）；列表搜索；会话很多时分页。
- 正在回答时列表行的「0 轮」改成「回答中」。

### 2026-11-03 P0 第四片：会话作为绑定对象（P0 完成）

**Done**

- **会话可以绑定技能和能力包**：`chat_sessions.bindings_json` 改成 `{"skills":[…],"capabilities":[…]}`（旧的 `[]` 当空），新增 `PUT /api/chat-sessions/{id}/bindings`（登录 + CSRF，未知的技能/能力包 400 `invalid`，各最多 16 个）。会话详情和列表多一个 `bindings`（名称；已删除的标 `missing`，不参与运行）。从下一轮起生效。
- **每轮按绑定挂技能**：来源运行用过的技能（按那次运行记录的版本，pinned）+ 会话绑定的技能（follow，当前版本）+ 能力包里的技能，按运行一样 stage 到 `<data>/skillstage/run-*`，用 `--plugin-dir`、`--add-dir` 和 `--append-system-prompt-file` 加载，这一轮结束就删；这一轮的运行记下用到的技能版本。来源运行的旧版本已被删时不挡这一轮：只挂会话自己的，再不行就不挂并记日志。系统说明追加一句「技能只供参考，这个会话不能执行它们的命令」。**会话仍然只读**：绑定不放开任何写或执行的工具（测试里核对绑定后 deny 列表不变）。
- **会话能找文件、搜内容了**：`--bare` 下内置工具只有 Bash/Edit/Read，`--tools Read,Glob,Grep` 在 bare 下不生效（实测 2.1.301，请求里只剩 Read）。所以给每轮加一个 tidebot 自己的只读 MCP 服务器 `tidebot`（`agentd __session-tools`，新包 `internal/sessiontools`）：`find_files`（glob，`**`、`{a,b}`）、`search_files`（RE2，可选目录和文件过滤），只在这一轮能读的目录（会话目录 + 本轮 stage 的技能）里找，不跟随符号链接、跳过 `.git` 和二进制文件，有条数、文件大小和总读取量上限，返回可以直接交给 Read 的绝对路径。`--allowedTools mcp__tidebot`。用本机 Claude Code 2.1.301 + 假 Messages API 实测：工具出现在请求里，`dontAsk` 下能调用并拿到结果。
- **运行的 MCP 配置合并**：`runner.Options.MCPServers` 是 tidebot 自己加的服务器，和绑定的插件连接器写进同一个 0600 文件（`--strict-mcp-config` 不变），运行结束删除。
- **通知**：会话轮次 60 秒内答完就不发「运行完成」通知（人一般正看着会话页）；更久的、或者没能启动的照常通知。
- **「0 轮」**：正在回答的会话在列表里显示「正在回答」，不再显示「0 轮」。
- **界面**：会话页输入框下多一个「能力 N」标签（紫色图标，悬停看绑定了什么），点开是应用内对话框：能力包和技能两组勾选，保存后从下一轮起生效。新会话发出第一条之前不显示。
- 测试：`app/chatbind_test.go`（未知技能/能力包被拒、去重、绑定后这一轮有 `--plugin-dir` 和技能说明、deny 不变、`--allowedTools mcp__tidebot`、MCP 配置里 `tidebot` 服务器的命令和目录、stage 用完即删、HOME 下没有 `.claude`、运行记下技能版本、快速轮次不发通知、解绑后下一轮不挂；续聊接着带技能的运行时重新挂上那个技能）；`sessiontools/files_test.go`（glob、子目录、`..` 和外部绝对路径被拒、符号链接不跟随、`.git` 和二进制不读、正则错误）；`webui/chat_sessions_test.go`（绑定接口、转义、缺 CSRF 403）；`webui/chat_page_test.go`（「能力 N」计数、转义、已删除的不算、新会话没有、「正在回答」）。mock 新增 `TIDEBOT_MOCK_MCP_FILE`（复制本次的 `--mcp-config`）。

**Learned**

- 实测 `--append-system-prompt` 和 `--append-system-prompt-file` 可以同时用，两段都进系统提示；`--resume` 时系统提示每次按这次传的重新生成（2.1.301 帮助里的 `--system-prompt-snapshot` 默认会记录第一次的系统提示，但这个版本还没启用）。以后启用了要给会话轮次加 `--system-prompt-snapshot off`，否则后绑的技能不生效。

**参考**：方案 §5.1（会话也是绑定对象）；Claude Code 文档 `--tools`、`--allowedTools mcp__<server>`；工具的 glob/grep 语义参考 Claude Code 自带的 Glob/Grep 工具说明（只借语义，没有代码）。


### 2026-11-06：Runner 的 OnStart 改到入队（或拿到槽位）之后（#7）

**Done**

- **产品修复竞态**：`RunOnce` 以前在写入运行行之后、`slots.acquire` 之前就调用 `OnStart`。`startQuickRunAsync` / `launch()` 拿到 id 时，运行还没进等待队列，`QueuePos` 会短暂为 0；若此时前一个运行刚好腾出槽位，新运行会直接拿到槽、`waited=false`，跳过只在等过之后才跑的 `BeforeStart`（预算/任务是否仍可跑的二次检查）。CI 上 Go 1.27 偶发的 `TestUserStopQueuedAndRunning`（queue pos 0）和 `TestQueuedRunSkippedWhenBudgetRanOut`（等不到 skipped）都来自这个窗口。
- 现在 `OnStart` 只在两种时机触发一次：①已经追加进 `waiting[]`（`onQueued` 回调里，此时 `QueuePos > 0`）；②直接拿到空闲槽（`acquire` 成功返回后）。入队后被取消/退出时仍会把 id 交给 `launch()`（错误路径补一次）。`Options.OnStart` 注释同步说明。
- 测试：新增 `runner/queue_test.go TestOnStartAfterEnqueueOrSlot`（排队时 OnStart 里 `QueuePos==1`；空闲槽时 `QueuePos==0` 且仍回调）。`stoprun_test` / `recheck_test` 注释改成与新语义一致；保留短等待作兜底。

| 指标 | 修复前 | 修复后 |
| --- | --- | --- |
| 排队运行在 OnStart 回调里读到的 `QueuePos` | 常为 0（随后才入队） | 恒为 ≥1 |
| `TestUserStopQueuedAndRunning` / `TestQueuedRunSkippedWhenBudgetRanOut` 对 QueuePos 的等待 | 依赖轮询，CI 偶发超时/断言 0 | OnStart 返回时已入队；测试立即可见 pos |

**Learned**

- 把「行已写入」和「已对调度器可见」拆开很重要：API 用 OnStart 交 id 时，调用方会立刻查 `QueuePos` / 停排队中的运行；id 早于入队等于把内部调度缝隙暴露成产品行为。
- `BeforeStart` 只在 `waited` 时跑是有意的（没排队就不必按「等的时候情况变了」再查）；真正要修的是别在入队前把 id 交出去，让本该排队的运行被误判成「没等过」。

**参考**：n8n `packages/cli/src/active-executions.ts` 里执行先进入 active/ throttled 集合，再对外暴露状态；对外可见时机落在调度登记之后。tidebot 的 OnStart 对齐「对队列可见」这一刻。

**Ideas for later**

- WebUI 单包去注释/压空白（发现 #5）：`build-webui.py`，量 gzip 前后。
- 工作流执行清理是否跟「设置 › 数据」的保留天数挂钩（现在是固定 90 / 软删 7 天）。软删工作流的 `workflow_versions` 已在 2026-11-07 回收。

### 2026-11-06（续）：清理过期的工作流执行记录（发现 #6）

**Done**

- **问题**：`workflow_runs` / `workflow_run_nodes` 从不清理。每个节点输出最多 128 KB、一次最多 32 个节点；工作流只软删除，历史执行一直堆在 SQLite 里，数据库只涨不缩。任务运行行和花费照旧保留。
- **改法**：纳入现有的 `pruneRows`（每 6 小时和「设置 › 数据 › 立即清理」一起跑，计入 `deleted_rows`）：
  1. 已结束的执行（非 `queued`/`running`）超过 **90 天**删除；
  2. 所属工作流已软删的，已结束执行超过 **7 天**就删（列表里本来也看不到）。
  `workflow_run_nodes` 靠 `ON DELETE CASCADE` 一起清。排队中/进行中的不动。任务 `runs` 行、花费、子运行记录都不动。
- 测试：`TestPruneRowsKeepsRecentAndQueued` 覆盖新旧/排队/软删；`TestPruneQueriesUseIndexes` 确认走 `idx_workflow_runs_created`；新增 `TestPruneWorkflowRunsReclaimsNodeOutput`（20 次执行 × 8 节点 × 128 KB）。

| 指标（本机 Linux，测试夹具） | 清理前 | 清理后（含 VACUUM） |
| --- | ---: | ---: |
| 节点 output 合计 | 20 480 KB | 0 |
| 数据库文件 | 21 272 KB | 712 KB（约 −20 560 KB） |
| 删除的 `workflow_runs` 行 | — | 20（节点经 CASCADE） |

**Learned**

- 软删只藏定义、不碰历史时，大字段（节点 output、`snapshot_json`）会变成「看不见但占盘」的债；对这类表要单独设比「还在用的历史」更短的保留期。
- SQLite 删除后空间进 freelist，设置里的「压缩数据库」/ `VACUUM` 才会真正把文件变小；清理记录里的 `deleted_rows` 已经能提示这次清了多少行。

**参考**：Uptime Kuma `server/jobs/clear-old-data.js`（按保留期删 heartbeat，再 `PRAGMA optimize`）；tidebot 原有 `rowprune.go` 批删模式。n8n 对 execution data 也有按时间清理。

**Ideas for later**

- WebUI 单包去注释/压空白（发现 #5）。
- 工作流执行保留天数改成跟「设置 › 数据」可配。

### 2026-11-07：软删工作流的版本定义与空壳一并回收

**Done**

- **问题**：上一轮清了过期的 `workflow_runs`，但软删工作流的 `workflow_versions.definition_json` 和空壳行一直留着。能力包卸载时会扫全部 `definition_json` 做引用检查（`capability/uninstall_cleanup.go`），软删历史越多越慢，数据库也只涨不缩。上一轮 CI 还因 `rowprune_test.go` 未 `gofmt` 红了。
- **改法**：同一套 `pruneRows`（7 天宽限期，且该工作流已无任何 `workflow_runs`）再清三样：
  1. `workflow_versions`（大头）；
  2. 指向其节点的 `capability_bindings`（`owner_kind=workflow_node`，`owner_id` 前缀精确匹配 `wf…:`）；
  3. 已无版本、无执行的软删 `workflows` 空壳。
  仍有近期执行、或软删未满 7 天的不动；未软删的工作流不动。顺带 `gofmt` 修好上一轮测试文件，让 CI 的 i18n/gofmt 关口通过。
- 测试：新增 `TestPruneSoftDeletedWorkflowVersionsReclaimsDefinition`（两版大 definition、节点绑定、仍有执行/未满 7 天/活着的对照）；原有 keep/index 测试仍过。

| 指标（本机 Linux，测试夹具） | 清理前 | 清理后（含 VACUUM） |
| --- | ---: | ---: |
| 软删工作流 definition_json | 207 KB（2 个版本） | 0 |
| 数据库文件 | 920 KB | 712 KB（约 −208 KB） |
| 删除行 | — | 2 versions + 1 binding + 1 workflow stub |

**Learned**

- 软删「列表不可见」不等于「引用检查不可见」：卸载路径仍会扫历史 definition；回收策略要和引用扫描的范围对齐，否则磁盘和 CPU 一起漏。
- 绑定 `owner_id` 用 `substr` 前缀相等，不用 `LIKE`，避免 id 里万一出现 `_`/`%` 误匹配。

**参考**：承接上一轮 Uptime Kuma / n8n 的按保留期清历史；本轮把「定义」和「执行」拆开回收，执行先走、定义在无执行后再走。

**Ideas for later**

- WebUI 单包去注释/压空白（发现 #5）。
- 工作流执行保留天数跟「设置 › 数据」可配。
- ~~能力包卸载时的 definition 扫描可改成按 skill/capability id 的定向查询，避免全表读 JSON。~~ → 见下一轮（一次扫描 + Contains 门闩）。
- 会话转录（`<data>/claude-config/projects`）是否纳入保留策略：仅删会话时清理，长期闲置会话会一直占盘。

### 2026-11-06：能力包卸载的历史引用改成一次扫描（资源占用）

**Done**

- **问题**：卸载时 `skillRegistrationRetention` 对每个自有技能都全表读并 JSON 解析 `versions`（task/skill_set）、`workflow_versions`、`workflow_runs`、`chat_sessions`、`capability_proposals`。能力包多技能 × 软删/历史 definition 堆积时是 O(技能数 × 行数) 的解析，上一轮回收软删版本后卸载路径仍会扫还活着的历史版本。
- **改法**：
  1. 卸载前对全部候选技能 id **只扫一遍**历史表（`skillsReferencedInHistory`）；
  2. 每行先用 `strings.Contains` 做门闩，不含任何剩余候选 id 的大 JSON **不解析**；
  3. 命中后再 `markReferencedSkills` 按 JSON 字符串叶子精确匹配（子串假阳性不保留）；畸形非空且含候选 id 子串仍失败关闭。
  语义与原来一致：历史 task/workflow/session/proposal 引用仍会保留技能；只是不再对每个技能重复解析无关 definition。
- 测试：原有卸载保留/回滚用例仍过；新增无关 definition 堆积下的保留与删除、子串假阳性、以及 8 技能 × 80×32KB 的前后对比。

| 指标（本机 Linux，测试夹具） | 优化前 | 优化后 |
| --- | ---: | ---: |
| 8 个候选技能 × 80 条无关 32KB definition | 51 ms；640 次行读；约 20 523 KB 进入 Go 并 JSON 解析 | 3.1 ms；各表各扫 1 遍；无关行 0 次 JSON 解析（约 **16×**） |
| 单技能卸载（80 条无关 definition，含一次历史 task 引用） | — | 约 9–10 ms，技能正确保留 |

**Learned**

- 「按 id 定向」若做成多条 `instr(... ) OR …`，在零命中时 SQLite 仍会对每个候选做全表 instr，多技能反而更慢；**一次读出 + Contains 门闩**更稳，真正省掉的是重复的 Go 侧拷贝和 JSON 解析。
- 失败关闭不必「任意畸形行就保留所有技能」：不含该技能 id 子串的畸形行不可能引用它；门闩后再对命中行失败关闭更准。

**参考**：承接 backlog「能力包卸载时的 definition 扫描」后续想法；Uptime Kuma / 上一轮 rowprune 的「大 JSON 历史要单独对待」。一次扫描 + 子串门闩的思路接近常见的「先 cheap filter 再 expensive parse」。

**Ideas for later**

- WebUI 单包去注释/压空白（发现 #5）：`build-webui.py`，量 gzip 前后（粗估 raw 901→787 KB，gzip 246→207 KB）。
- 工作流执行保留天数跟「设置 › 数据」可配。
- ~~会话转录（`<data>/claude-config/projects`）是否纳入保留策略：仅删会话时清理，长期闲置会话会一直占盘。~~ → 见下一轮。
- `cleanupSkillRegistrations` 里对 `capability_versions` 的 lock 全表读也可按 capability_id 收窄（共享检测仍需看其他能力包）。

### 2026-11-07：会话转录纳入保留策略（资源占用）

**Done**

- **问题**：Claude Code 会话转录只在「删除会话」时清理（`<data>/claude-config/projects/<folder>/<uuid>.jsonl` 及同名 sidecar）。长期闲置的会话、以及删会话失败/崩溃留下的孤儿转录会一直占盘；设置 › 数据的清理预览也不包含它们。
- **改法**：挂进现有 `ApplyRetention` / `planRetention`（每 6 小时和「立即清理」）：
  1. **孤儿**（没有任何 `chat_sessions.claude_session_id` 指向）一律删；
  2. **闲置**超过「运行日志保留天数」`LogDays`（默认 30，设 0 则不按龄删）的会话转录删除；
  3. 正在回答（`status=running`）的不动；`chat_sessions` 行和轮次历史不动。
  顺带清空的 `projects/<folder>`。丢转录后下一轮走已有的 lost-transcript 路径（`--session-id` 重开），不改产品语义。
- 测试：`TestChatTranscriptRetentionOrphansAndIdle`（孤儿/闲置删、新鲜/运行中/非 UUID 保留、`LogDays=0` 只清孤儿、空目录回收）；`TestChatTranscriptRetentionPreviewCounts`（清理预览计入）。

| 指标（本机 Linux，测试夹具） | 清理前 | 清理后 |
| --- | ---: | ---: |
| 20 个闲置会话 ×（64 KB jsonl + 32 KB sidecar）+ 1 个新鲜 | 1 984 KB | 64 KB（仅新鲜） |
| 报告 `freed_bytes` / `deleted_files` | — | 1 920 KB / 20 |
| 清理耗时 | — | ≈1.8 ms |

**Learned**

- 会话行还在、转录没了并不破坏产品：续聊本来就会在丢转录时 reseed；保留策略可以只动 Claude Code 侧文件，不必软删会话。
- 龄期用 `chat_sessions.updated_at` 比文件 mtime 稳（避免误伤刚绑定、转录尚未重写的会话）；孤儿则不看龄期。

**参考**：承接 backlog「会话转录是否纳入保留策略」；对齐 Uptime Kuma / 近几轮 rowprune 的「看不见但占盘要单独收」。lost-transcript 行为见 `chatsession.go` 与 `TestChatSessionLostTranscriptStartsOver`。

**Ideas for later**

- WebUI 单包去注释/压空白（发现 #5）：`build-webui.py`，量 gzip 前后（粗估 raw 901→787 KB，gzip 246→207 KB）。
- 工作流执行保留天数跟「设置 › 数据」可配。
- `cleanupSkillRegistrations` 里对 `capability_versions` 的 lock 全表读也可按 capability_id 收窄（共享检测仍需看其他能力包）。
- 设置 › 数据的用量条是否加「会话转录」分段（现在只进清理预览的 files/bytes，不单独占 parts）。
- 闲置会话的 `chat-sessions/<id>/` 工作目录是否也按同一保留期回收。

### 2026-11-07：扩展 › 工具页的存储统计不再占住数据库连接（资源占用 / 卡顿）

**Done**

- **问题**：数据库连接池只有 1 个连接（`SetMaxOpenConns(1)`）。`capabilityStorageRequest` 打开事务后，在遍历 `capability_versions` 的游标里对每条锁文件的每个托管依赖都 `WalkDir` 一遍目录算大小，之后还在事务未结束时跑 `CheckQuota`（tools/runtimes/cache/envs 全树）和 `SnapshotUsage`。打开「扩展 › 工具」时，整个遍历期间所有其他请求、调度器、运行记录写入都在等这一个连接。同一个运行时目录被 node/npm/npx 三个命令、以及每个历史版本重复遍历（3 命令 × 6 版本 = 18 次）。「立即清理」也在持写锁时白算一遍这些大小（清理只需要引用，不需要大小）。
- **改法**（只动 `internal/app/capability_storage.go`）：
  1. `capabilityStorageReferences` 只在事务里收集引用和目录，不再碰磁盘；
  2. 只读视图拿到引用后立刻 `Rollback` 释放连接，再算大小、`CheckQuota`、`SnapshotUsage`；
  3. 新增 `capabilityStorageToolSizes`：按目录记忆，同一目录只遍历一次；
  4. 清理（`storage_gc`）仍在写事务里做（原有的「先拿写锁，再查 applying，再 GC」不变），但不再计算工具大小；
  5. 视图不再挡住清理后，遍历中途被删掉的文件按不存在跳过，不报错。
- 测试：`capability_storage_perf_test.go`。①视图遍历目录时另一个查询必须能在 2 s 内拿到连接，且共享目录只遍历 1 次（改动前：`database held during disk walk: context deadline exceeded`）；②清理不遍历工具目录（改动前 6 次）；③`TIDEBOT_PERF=1` 计时。原有的保留 / 回滚 / applying 拒绝 / 引用校验测试全过。

| 指标（本机 Linux 8 核；node 运行时 2 万个文件，3 个命令 × 6 个锁版本） | 改动前 | 改动后 |
| --- | ---: | ---: |
| 「扩展 › 工具」存储统计耗时（3 轮） | 761–845 ms | 69–77 ms（约 11×） |
| 同时发出的 `SELECT 1` 等待连接 | 756–839 ms（等到整个统计结束） | 77–99 µs |
| 共享运行时目录的遍历次数 | 18（+ CheckQuota 1） | 1（+ CheckQuota 1） |
| 「立即清理」持写锁期间为算大小做的遍历 | 每个托管依赖 × 版本 | 0 |

**Learned**

- 单连接池下，事务 = 全局锁。任何「事务里做磁盘 / 网络 / 子进程」都会把整个应用卡住；只读事务拿完数据就应该立刻结束，慢活放到事务外。
- 按「锁文件 × 依赖名」循环做 I/O 时，要先按真正的资源（目录）去重；一个 Node 运行时就有 3 个命令名指向同一目录。

**参考**：Go `database/sql` 文档对 `SetMaxOpenConns` 的说明（连接用尽时调用方阻塞等待）；本仓库 `4e7b424`（会话列表先关游标再解析绑定）是同一类问题。

**Ideas for later**

- `capability.Store` 安装快照时在写事务里调用 `SnapshotUsage`（遍历整个 `capabilities/`），安装期间同样占住连接；可以把配额检查挪到事务前，事务里只做轻量复核。
- `managed.CheckQuota` 每次安装前也全树遍历 tools/runtimes/cache，可以缓存上次结果并按 mtime 失效。
- WebUI 单包去注释/压空白（发现 #5）；工作流执行保留天数跟「设置 › 数据」可配。

### 2026-11-07：安装能力包时配额检查不再占住数据库连接（资源占用 / 卡顿）

**Done**

- **问题**：`capability.Store.install` 先 `BeginTx`，再在事务里调用 `SnapshotUsage` 遍历整个 `<data>/capabilities/` 算快照配额（默认 2 GiB）。连接池只有 1 个连接，遍历期间调度器、WebUI 请求、运行记录写入都在等这个连接。快照越多（多次更新、保留回滚版本）卡得越久；Windows/macOS 上目录遍历更慢、杀毒软件还会扫描。
- **改法**（`internal/capability/store.go`）：配额遍历挪到 `BeginTx` 之前（快照目录已改名到位，统计口径不变：仍包含本次新快照）；新增包级 `installMu`，从配额检查到提交期间串行化安装，保留原先「占住连接」顺带带来的串行语义——两个并发安装不会都通过只够一个的配额。Store 每次请求新建，所以锁放包级。
- 测试：`install_quota_perf_test.go`。①配额遍历时另一个 `SELECT 1` 必须 2 s 内拿到连接（改动前：`database held during quota walk: context deadline exceeded`）；②两个并发安装、配额只够一个：配额遍历不并发、恰好一个成功、只装上一个；③`TIDEBOT_PERF=1` 计时。

| 指标（本机 Linux 8 核；capabilities/ 下 2 万个快照文件，3 轮） | 改动前 | 改动后 |
| --- | ---: | ---: |
| 安装一个能力包 | 34–38 ms | 35–40 ms（不变） |
| 安装期间同时发出的 `SELECT 1` 等待连接 | 32–36 ms（等到整个配额遍历结束） | 58–132 µs |

**Learned**

- 和上一轮「扩展 › 工具」存储统计同一类问题：单连接池下 `BeginTx` 就是全局锁，事务开头的慢 I/O 也算。原来的连接占用顺带串行化了并发安装，挪出事务时要用显式锁补回这层语义，不能直接删。

**参考**：上一轮 `90b4aa2`（存储统计先 Rollback 再遍历）；Go `database/sql` 对 `SetMaxOpenConns` 的说明。

**Ideas for later**

- `GC` 在删除事务里遍历单个版本目录算大小（受单快照上限约束，影响小），可挪到事务前。
- ~~`managed.CheckQuota` 每次托管安装前全树遍历 tools/runtimes/cache，可缓存上次结果并按 mtime 失效。~~ → 见下一轮。
- WebUI 单包去注释/压空白（发现 #5）；工作流执行保留天数跟「设置 › 数据」可配。

### 2026-11-07：托管依赖 CheckQuota 按目录 mtime 缓存（资源占用）

**Done**

- **问题**：每次托管安装（`InstallArchive` / `InstallNPM` / `InstallUV` 开头 + `finalize`）和「扩展 › 工具」存储视图都会 `CheckQuota` 全树遍历 `tools/`、`runtimes/`、`cache/`、以及每个 `envs/<id>/<ver>`。Node 运行时动辄上万文件；多依赖连续安装、或安装后立刻打开存储页时，同一棵未改动的树被反复 WalkDir。上一轮已把存储统计/快照配额挪出数据库事务，但磁盘遍历本身仍每次全量。
- **改法**（`internal/capability/managed/storage.go`）：
  1. 按 `DataDir` 缓存上次 `Usage`（只缓存尺寸，限额每次用当前 `Quotas` 重算，UI 的 MaxInt64 与安装默认限额共用缓存）；
  2. 失效靠浅层 mtime 指纹 `quotaDiskStamp`：只扫 `kind → name → version`（含 `.install-*` 暂存目录），不进入版本内容；新建/删除/晋升版本会改 stamp，深度内容变更不在本路径的预期里；
  3. I/O 错误不入缓存；命中时拷贝 `Environments` map，避免并发写。
- 测试：`storage_quota_cache_test.go`。①未改树第二次不走 `measureTree`；②出现 stage 目录后失效重扫；③缓存命中仍能按更紧限额返回 `ErrQuotaExceeded`；④`TIDEBOT_PERF=1` 冷/热对比。

| 指标（本机 Linux；runtimes 下 2 万文件 + 1 个 env + cache，3 轮） | 冷（全量 Walk） | 热（stamp 命中） |
| --- | ---: | ---: |
| `CheckQuota` 耗时 | 38–42 ms | 58–76 µs（约 **500–700×**） |
| `measureTree` 调用次数（未改树连调 2 次） | 首次 N 次 | 第二次 0 |

**Learned**

- 配额缓存要缓存「尺寸」而不是「是否超限」：同一份 Usage，安装用默认限额、存储页用 MaxInt64，限额应在读缓存后重放。
- 浅层 stamp 够用的前提是变更都表现为「版本目录出现/消失/改名」（stage → promote、GC）；若将来有对已晋升版本的原地大改写，需要显式失效或加深 stamp。

**参考**：承接 backlog「`managed.CheckQuota` 可缓存上次结果并按 mtime 失效」；与近两轮「先释放连接再 Walk」同一资源主题，本轮省的是重复磁盘遍历本身。

**Ideas for later**

- `GC` 在删除事务里遍历单个版本目录算大小（受单快照上限约束，影响小），可挪到事务前。
- WebUI 单包去注释/压空白（发现 #5）：`build-webui.py`，量 gzip 前后（粗估 raw 901→787 KB，gzip 246→207 KB）。
- 工作流执行保留天数跟「设置 › 数据」可配。
- `cleanupSkillRegistrations` 里对 `capability_versions` 的 lock 全表读也可按 capability_id 收窄（共享检测仍需看其他能力包）。
- 设置 › 数据的用量条是否加「会话转录」分段；闲置会话的 `chat-sessions/<id>/` 工作目录是否也按同一保留期回收。

### 2026-11-07：升级 modernc.org/sqlite 修复取消查询泄漏语句（WAL 无限增长）+ Windows CI 两个失败

**Done**

- **问题 1（严重，资源/数据）**：主模块（agentd / 服务端 / Docker 镜像）仍是 `modernc.org/sqlite v1.37.0`。该版本 `stmt.query` 在语句已产出首行、随后上下文才结束时，直接丢掉 `Rows` 不 `finalize`（上游 v1.40.1 修复）。tidebot 单连接池 + 请求超时（`ebc6ced` 页面请求超时）/ 客户端断开都会触发：泄漏的语句一直占着读事务，WAL 检查点 `busy=1`，`journal_size_limit` 也截不动，`-wal` 无限增长；`Close` 后 `sqlite3_close_v2` 变僵尸连接，文件句柄不释放。另 v1.42.2 修了「已取消的上下文会中断同连接上之后无关查询」的 TOCTOU。
- **问题 2（CI）**：Windows 上 `TestRecoveryCodeRetryHonorsCancellation` 的 TempDir 清理报 `auth.db` 被占用——正是问题 1：取消重试泄漏语句，Close 后句柄仍开着。
- **问题 3（CI + Windows 正确性）**：`TestCheckQuotaCachesUnchangedTree` 在 Windows 第二次仍全树遍历。`quotaDiskStamp` 用 `DirEntry.Info()`，Windows 上返回父目录索引里的缓存副本，NTFS 延迟更新，刚写完的文件/目录 mtime、大小会在两次调用间变化（缓存总不命中），也可能漏掉变化（陈旧命中）。改为对每项 `os.Lstat` 读权威记录。
- **改法**：主模块与 `cmd/tidebot-desktop` 统一升到 `modernc.org/sqlite v1.62.0`（`libc v1.80.1` 按上游要求同步；桌面端原本已是 v1.44.3，只有服务端受影响）；`stampInfo` 用 `Lstat`；quota 测试失败时打印前后 stamp 便于定位；auth 测试 Close 出错时报错。
- 新增 `internal/db/cancel_leak_test.go`：1500 次随机超时查询后写入 300 行，`wal_checkpoint(TRUNCATE)` 必须 `busy=0` 且 `-wal` 截为 0。旧版本 5 次中 2 次失败，新版本 5/5 通过。

| 指标（本机 Linux；2000 次取消查询后写 3000×4KB，再 `wal_checkpoint(TRUNCATE)`，3 轮） | v1.37.0 | v1.62.0 |
| --- | ---: | ---: |
| 检查点被泄漏读事务卡住 | 2/3 轮 `busy=1` | 0/3 |
| 检查点后 `-wal` 大小 | 38 991 KB（截不动） | 0 KB |
| `Close` 后仍打开的库文件句柄 | 5 | 0 |
| auth 取消重试 ×300 次后句柄泄漏 | 约 1/10 次 | 0 |

**Learned**

- 依赖版本漂移：桌面模块被 Wails 依赖间接拉到较新 sqlite，主模块停在旧版，两端行为不一致；dependabot 目前只管 Actions，gomod 没纳入。
- Windows 上 `ReadDir` 的 `DirEntry.Info()` 不适合做「变更指纹」，要 `Lstat`。Linux 测试抓不到这两类问题（已删除的打开文件照样能 unlink）。

**Ideas for later**

- dependabot 加 `gomod`（根目录与 `cmd/tidebot-desktop`），按周分组，避免 sqlite/libc 再落后几十个版本。
- 可加一个 `db.Stats` / WAL 大小的诊断项（设置 › 数据），WAL 异常变大时提示。

### 2026-11-08：工作流执行页结束后不再每 2 秒重拉重画，刷新时保留展开/折叠（BUG / 资源占用）

**Done**

- **问题**：`renderWorkflowRun` 在运行中每 2 秒轮询，发现变化就再调一次 `renderWorkflowRun`（同一变化发两次请求）并整页 `mount`。①执行结束后最后一次渲染不再注册轮询，但**旧的轮询没停**：它一直拿新数据和闭包里「运行中」的旧快照比，永远不相等，于是只要结束的执行页开着，就每 2 秒请求两次、整页重画一次（单次响应最多 32 节点 × 128 KB 输出），CPU 和流量一直在耗；②每次重画都把用户折叠的步骤输出重新展开、展开的「本次输入」和技能快照收起，输出框滚动位置归零，选中的文字丢失——结束后连折叠都折不住；③离开页面后晚到的响应会把执行页画到新页面上（停止按钮和轮询都可能）。
- **改法**（只动 `src/compositions-workflows.js`）：拆出 `paintWorkflowRun(id, r, keep)`。轮询拿到的响应直接用来画（每次变化 1 次请求）；`details` 带 `data-wf-d`（input / out:节点 / sk:节点），重画前记下展开状态和输出框 `scrollTop`，重画后恢复，页面滚动也恢复；有选中文字或弹窗时按 `liveQuiet` 先暂存，下次安静时再画、不再发请求；地址变了就丢弃；执行结束（非 queued/running）即 `stopPoll()`。签名只算一次 `JSON.stringify`，不再每次比较两边都序列化。
- 测试：`webui/workflow_run_live_test.go`（node 下跑真实函数）：未变不重画、变化只 1 次请求、折叠/展开/滚动保留、新步骤输出默认展开、选中文字时暂存且补画不发请求、结束后轮询停止、离开页面后晚到的响应不画。

| 指标（演示实例，4 步串行工作流，1024×655，headless Chrome；中英文各一轮结果相同） | 修复前 | 修复后 |
| --- | ---: | ---: |
| 执行结束后页面开着 10 s：`/api/workflow-runs/` 请求 / 整页重画 | 10 / 5（一直持续） | 0 / 0 |
| 运行中 4 次重画后，用户折叠的输出被重新展开 | 3 次（结束后再 +3） | 0 |
| 运行中 4 次重画后，用户展开的「本次输入」被收起 | 3–4 次 | 0 |
| 整轮（约 24 s，含结束后 10 s）请求数 | 22 | 8 |
| app.js | 901.6 KB / gzip 245.8 KB | 903.4 KB / gzip 246.6 KB（主要是注释） |

方法：脚本建 4 步工作流并启动，打开执行页，每 300 ms 模拟用户展开输入、折叠所有输出并放一个标记节点；标记消失即算一次重画，同时检查状态是否被重置。截图：`/workspace/tidebot-shots/2026-11-08-wf-run-live-zh-CN.png`。

**Learned**

- 「结束时不再注册轮询」不等于「轮询停了」：`livePoll` 只在新注册时替换旧的，`mount` 也不会停；终态必须显式 `stopPoll()`，否则闭包里的旧快照会让「有变化」永远成立。
- 用轮询自己的响应来画，比「发现变化 → 再走一遍 render」少一次请求，也少一次「请求期间用户已离开」的窗口。

**参考**：uptime-kuma `src/mixins/socket.js` 就地更新列表而不是重建；本仓库 `liveFollow` / `liveQuiet`（任务页的「安静时再画」）。

**Ideas for later**

- 运行中可以只局部替换变化的步骤卡片和图，彻底不碰其他节点的 DOM；或接入现有 SSE（`/api/events` 已有 rev），不再固定 2 s 拉整份执行详情。
- 执行详情接口每次返回全部节点输出（最多约 4 MB）；轮询可以带 `?since=` 或 ETag，只在有变化时返回正文。
- 已核对：技能组合评测 `poll(gen)`、依赖检查用的是自带 generation 的 `setTimeout` 链，结束即停，没有同类问题。
- WebUI 单包去注释/压空白（发现 #5）；工作流执行保留天数跟「设置 › 数据」可配。

### 2026-11-08：能力包提议过期/会话删除后不再算「引用」，并纳入行清理（BUG / 资源占用）

**Done**

- **问题 1（业务逻辑矛盾）**：会话里的安装/更新/卸载卡片（`capability_proposals`）24 小时后过期，`ClaimProposal` 也拒绝过期的，但表里状态一直是 `pending`，没有任何代码改成 `expired`。卸载能力包时 `skillsReferencedInHistory` 把所有 `pending` 当作「还可能被应用」，于是一张早已过期、永远点不了的更新卡片（或已删会话留下的卡片）会让卸载后的技能注册一直「retained by … proposal history」，界面说保留，但没有任何办法让它被用上。
- **问题 2（资源占用）**：提议从不清理。`payload_json` 装整份 lock + diff + 扫描结果（上限 1 MB），删会话也不删它的卡片；每次卸载/预览还要把这些过期行的 payload 从库里读一遍。
- **改法**：
  1. 卸载的历史引用只看「还能被应用」的提议：`applying`，或 `pending` 且未过期、会话仍存在（`uninstall_cleanup.go`）。
  2. `DeleteChatSession` 同时删该会话非 `applying` 的提议（正在应用的等它结束后由清理回收）。
  3. `rowprune` 新增两条：已删会话的提议 1 天后删；其余非 `applying` 的提议 30 天后删（审计看能力包自己的 `capability_events`）。`applying` 不动，启动恢复本来就会把中断的改成 `failed`。
- 测试：`capability/proposal_history_test.go`（过期 / 孤儿 / 已关闭的提议不再保留技能；未过期的 `pending` 和 `applying` 仍保留）；`app/capability_proposal_prune_test.go`（行清理 8 种组合、删会话只留 `applying`）。三个新测试在改动前都失败。

| 指标（本机 Linux；300 张 40 天前的过期更新卡片，每张约 64 KB，一半属于已删会话，取 5 次最好） | 修复前 | 修复后 |
| --- | ---: | ---: |
| 卸载后技能注册被过期卡片「保留」 | 是 | 否（正常删除） |
| 卸载历史扫描读入的提议行 / 耗时 | 300 行 / 12.1–13.3 ms | 0 行 / 4.5–4.6 ms（行清理之后为 0） |
| `capability_proposals` 中 payload 总量（一次清理后） | 19 323 KB，永不回收 | 0 KB |

**Learned**

- 「状态列 + 过期时间列」并存时，只靠写入端判断过期（`ClaimProposal`）不够，所有读端（这里是卸载的引用扫描）都要一起看过期时间，或者有人负责把状态改掉。
- SQLite 读 `status`、`expires_at` 也要跨过前面的大 `payload_json` 溢出页，所以光改查询条件只省一半（12→4.5 ms），真正省的是行清理。

**Ideas for later**

- `capability_proposals` 的列顺序让小列排在大 payload 后面；若之后改表，可把 payload 挪到最后或拆表，列表/过滤不必碰溢出页。
- 会话页提议列表在回答中每 1.5 秒随轮询拉一次（带完整 payload，最多 200 条）；可以只在 `/api/rev` 变化或提议数变化时再拉。
- 能力包设备登录对话框：点「开始」时初始轮询的 timer 没清，会并行两条轮询链（小问题，结束即停）。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`GC` 在删除事务里量目录大小；`cleanupSkillRegistrations` 按 capability_id 收窄。

### 2026-11-08：会话页能力包卡片轮询不再每次整份重拉，刷新时保留已勾选的确认项（资源占用 / BUG）

**Done**

- **问题**：会话正在回答时，`run-chat.js` 每 1.5 秒轮询一次会话，每次都顺带 `GET /api/capabilities/proposals?session_id=`。服务端每次读出这个会话最多 200 张卡片的完整 `payload_json`（单张上限 1 MB）、逐张 JSON 解析、算依赖计划、再整份发回；前端只要有一张卡变了就 `box.innerHTML` 整块重建，用户已经勾上的「我已查看」「我了解风险」「下载依赖」和本地改动的选择全部被清掉，回答期间要反复重勾。另外过期只在下一次重画时才显示，卡片过期后「安装」按钮还亮着，点了才报冲突。
- **改法**：
  1. 服务端（`capability/proposals.go`、`app/capabilities.go`）：新增 `ProposalsSig`，只取 `id,status,decided_at` 算一个指纹（payload 写入后不再变，状态变化都会写 `decided_at`）。请求带 `since=<上次的 sig>` 且相同时只回 `{"unchanged":true,"sig":…}`，不读 payload。新迁移 `043` 把 `capability_proposals_session` 索引扩成 `(session_id,created_at,id,status,decided_at)`，指纹查询走覆盖索引，不碰 payload 的溢出页（测试里用 `EXPLAIN QUERY PLAN` 核对）。会话归属检查照旧在前面。
  2. 前端（`capabilities.js`）：拆出 `capPaintProposals`，按卡片 id 逐张比较 HTML，只替换变了的那一张、只给新卡绑事件，其他卡的 DOM（含勾选状态）原样保留，顺序按服务端排。最早一张待确认卡片到期时用本地定时器重画成「已过期」，不发请求。加载失败后下一次成功会清掉错误文字。
- 测试：`app/capability_proposals_poll_test.go`（未变时短应答、新卡/状态变化/伪造 sig/别的会话都回整份、指纹查询是覆盖索引；`TIDEBOT_PERF=1` 计时）；`webui/capability_proposals_live_test.go`（node 下跑真实函数：首次不带 since、未变不重画、新卡插到顶部时其他卡 DOM 和勾选不变、只给新卡绑事件、状态变化只换那一张、节流、到期本地重画不发请求、移除的卡删掉；把比较改回整块重建时测试失败）；`webui/capabilities_test.go` 加 `since` 透传。`go test ./...` 全过。

| 指标（本机 Linux；一个会话 20 张约 64 KB 的卡片，每次 20 次取平均，5 轮取最好） | 改动前 | 改动后 |
| --- | ---: | ---: |
| 回答期间每次轮询的服务端耗时（含 JSON 编码） | 19.2–19.9 ms | 0.039 ms（列表没变时） |
| 每次轮询的响应体 | 1 320 958 B | 51 B（列表没变时） |
| 一张卡变化时被重建的卡片 | 全部（勾选全丢） | 只有那一张 |
| 卡片过期后界面变成「已过期」 | 等下一次有变化的重画 | 到期即变，不发请求 |

**参考**：HTTP 条件请求（`If-None-Match` / 304）的思路，这里用查询参数带指纹，免得改 `api()` 的缓存层；按 key 局部替换沿用本仓库 `run-chat.js` 的按轮重画。

**Learned**

- 「轮询 + 有变化就 innerHTML」会把表单状态一起冲掉；带勾选框、下拉的卡片必须按 key 局部替换。
- 覆盖索引能让「只看小列」的查询完全跳过大 TEXT 列的溢出页；上一轮发现的「小列排在大 payload 后面」不用改表也能绕开。

**Ideas for later**

- 会话详情本身（`/api/chat-sessions/<id>`）每 1.5 秒也是整份重拉，可以同样带指纹或接 `/api/events` 的 rev。
- 能力包设备登录对话框点「开始」时初始轮询的 timer 没清（仍未做）。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`GC` 在删除事务里量目录大小；`cleanupSkillRegistrations` 按 capability_id 收窄。

### 2026-11-08：会话回答中轮询会话详情不再每次整份重拉、整页重算 Markdown（资源占用）

**Done**

- **问题**：会话（运行页「继续对话」和会话页）在回答期间每 1.5 秒 `GET /api/chat-sessions/<id>`。服务端每次读出所有轮次的答案（单轮最多 128 KB，最多 50 轮）、换算币种、整份 JSON 发回；前端每次都对**每一轮**调 `rcTurnHtml`（含 `mdHtml` 把答案转成 HTML）再和上次比较，没变也要算一遍。回答本身的实时输出走运行的事件流（SSE），所以这段时间绝大多数轮询拿到的内容完全没变。
- **改法**：
  1. `app.ChatSessionSig`：会话行（含绑定名称、显示币种下的花费）和当前汇率整体哈希；轮次只读小列（状态、`finished_at`、花费、`octet_length(result_text)`、`octet_length(error_message)` 等），不读答案正文。runner 先写状态、后写答案（`UpdateRunFinish` 之后才 `SetRunResult`），所以答案长度必须在指纹里，测试覆盖了这一步。
  2. `GET /api/chat-sessions/<id>` 先算指纹再读详情（中间有变化只会让下一次再拉一次，不会漏），整份回复带 `sig`；`?since=<sig>` 相同则只回 `{"unchanged":true,"sig":…}`（`no-store`）。指纹是可选接口，没有它的实现照旧整份返回；不存在的会话照旧 404。
  3. 前端 `bindChat.load`：带上次的 `sig`；`unchanged` 时不重画任何轮次，只照常刷新能力包卡片（`capRefreshSession`，它有自己的指纹）；404 时丢弃 sig；预载（运行页 / 会话页首屏）的 sig 直接沿用。
- 测试：`app/chatsession_sig_test.go`（新轮次、状态、答案、花费、报错、截断、会话行、标题、运行被删、显示币种都会改变指纹；不同会话不共用；多字节答案按字节长度；`TIDEBOT_PERF=1` 计时）；`webui/chat_session_poll_test.go`（接口：相同 sig 短回复且不读详情、旧/空 sig 整份、缺失会话 404、无指纹实现整份；node 下跑真实 `bindChat`：未变不渲染任何轮次但仍刷新能力包卡片、变化重画并换新 sig、404 后不再请求、无预载首拉不带 since）。前端测试在改动前的 `run-chat.js` 上失败（每次轮询都渲染全部轮次）。`go test ./...` 全过。

| 指标 | 改动前 | 改动后 |
| --- | ---: | ---: |
| 服务端每次轮询（20 轮 × 16 KB 答案 + 1 轮回答中，本机 Linux，50 次取平均、5 轮取最好） | 0.73 ms，357 204 B | 0.09 ms，51 B（未变时） |
| 浏览器 15 s 内会话详情流量（同样数据，演示实例，1024×655 headless Chrome） | 3 796 281 B（9 次） | 520 B（10 次） |
| 浏览器 15 s 内主线程任务时间（CDP `TaskDuration`，zh-CN 两轮 / en 一轮） | 953–1084 ms | 385–425 ms |
| 回答结束（先写状态、0.5 s 后写答案）后页面显示最终答案、退出回答态 | 是 | 是（3.5 s 内） |
| app.js | 905.1 KB / gzip 247.1 KB | 905.9 KB / gzip 247.4 KB（主要是注释） |

方法：两个演示实例（`HEAD` 与本轮构建）各建一个会话，直接往库里写 20 轮已完成 + 1 轮回答中的记录，打开 `#/chat/<id>`，4 s 后用 CDP `Performance.getMetrics` 量 15 s。脚本 `/workspace/chat_poll_measure.py`（仓库外）。截图：`/workspace/screenshots/2026-11-08-chat-poll-since-{zh-CN,en}.png`。

**参考**：HTTP 条件请求（ETag / `If-None-Match` → 304）的思路，沿用上一轮能力包卡片的 `?since=` 做法，免得改 `api()` 的缓存层。

**Learned**

- 指纹要覆盖「分两次写」的数据：只看运行状态会在状态和答案两次写入之间拿到一个「已完成但没答案」的指纹，之后答案写入时指纹不变，页面就永远缺答案。
- `octet_length()` 能拿到 TEXT 的字节长度而不必把大答案读进来（`length()` 要数字符）。
- 前端「每轮比较 HTML」虽然避免了 DOM 闪烁，但比较本身就要把每轮 Markdown 重新渲染一遍；轮数一多，CPU 花在比较上而不是变化上。

**Ideas for later**

- 有变化时仍整份返回所有轮次；可以再带「最后一轮序号」只回变化的轮次。
- ~~能力包设备登录对话框：点「开始」后按钮一直禁用，登录失败/取消后只能关掉对话框重开；取消时进行中的轮询仍可能再排一次。~~ → 见下一轮。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`GC` 在删除事务里量目录大小；`cleanupSkillRegistrations` 按 capability_id 收窄。

### 2026-11-08：设备登录对话框失败或取消后可重试，并去掉并行轮询（BUG）

**Done**

- **问题 1（工作流中断）**：扩展页「登录钉钉」对话框点「启动设备登录」后立刻禁用按钮，只在这次 POST 失败时恢复。登录过程中失败、过期、取消，或已经成功之后，按钮一直禁用，只能关掉对话框再打开才能重试。取消时如果还有一次状态查询在路上，回来后仍会按「进行中」再排一次 1.5 秒轮询，取消之后请求还在发。
- **问题 2（文案矛盾）**：状态用 `capText(status)`，和安装确认卡共用键：失败显示「安装失败」/“Installation failed”，进行中显示「待确认」/“Pending”；`starting`、`cancelled`、`completed`、`idle` 没有对应译文，中文界面直接显示英文单词。
- **问题 3（资源占用）**：点「开始」时不清掉对话框打开时那次查询的回调。那次查询如果在 POST 之后返回，会再 `setTimeout` 一次且不 `clearTimeout`，两条轮询链并行，每 1.5 秒打两次状态接口。
- **改法**（`capabilities.js`）：
  1. 拆出 `capBindDeviceLogin`：每次请求递增序号，过期应答丢弃；排下一个 timer 前先 `clearTimeout`。
  2. `starting` / `pending` 时禁用「启动」、启用「取消」；其余状态（含失败、取消、成功）恢复「启动」，并停掉轮询。
  3. 登录状态改用独立文案（`cap.login_*`），失败和成功另有说明；授权链接仍只接受 `https:`。
  4. 关掉对话框时调用 `onClose` 停止轮询并忽略之后的点击。
- 测试：`webui/capability_device_login_ui_test.go`（node 下跑真实函数）：空闲/失败/取消/成功后可再点启动；点开始时路上的 GET 不会加出第二条 timer；取消时路上的 GET 不会再排轮询；失败不显示 `cap.failed`；非 https 链接不画出；关闭后不再发请求。用改动前的逻辑跑这些断言会失败。

| 指标（node 单测，模拟同一条「打开 → 点开始（路上还有首次 GET）→ 取消（路上还有一次轮询 GET）」路径） | 修复前 | 修复后 |
| --- | ---: | ---: |
| 点「开始」后未完成的首次 GET 再排一条 timer | 是（2 条链） | 否（1 条） |
| 取消时路上的 GET 再排一次轮询 | 是 | 否（0） |
| 失败或取消后「启动设备登录」可再点 | 否（必须关对话框重开） | 是 |
| 失败时中文界面显示 | 「安装失败」 | 「登录失败」 |
| `starting` / `cancelled` / `completed` / `idle` 中文界面 | 英文原词 | 正在启动… / 已取消 / 登录成功 / 未开始 |
| app.js | 905.9 KB / gzip 247.6 KB | 908.4 KB / gzip 248.1 KB（+2.4 KB / +0.5 KB） |

**Learned**

- 状态字不能在无关流程之间共用 i18n 键：确认卡的 `cap.failed`（安装失败）被设备登录拿去显示，用户会以为能力包安装坏了。
- 「点按钮禁用，只在这次请求的 catch 里恢复」漏掉了「请求成功、后续状态才失败」；按钮是否可点应当跟当前状态走，而不是跟某一次点击走。
- 轮询回调在 `setTimeout` 之前必须清掉旧 timer，并且用序号丢掉路上的应答，否则 Start/Cancel 都会把旧 GET 变成第二条链。

**参考**：无（沿用本仓库会话轮询的序号作废，以及工作流执行页的 `stopPoll`）。

**Ideas for later**

- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`GC` 在删除事务里量目录大小；`cleanupSkillRegistrations` 按 capability_id 收窄。
- 有变化时会话详情仍整份返回所有轮次；可以再带「最后一轮序号」只回变化的轮次。
- 设备登录失败时服务端 `note` 仍是英文；界面已用本地化说明覆盖，若以后要展示 CLI 原文需单独做 `error_info`。

### 2026-11-08：中断的托管依赖安装不再永久占用配额（BUG / 资源占用）

**Done**

- **问题**：托管依赖（Node 运行时、CLI 压缩包、npm/uv 环境）安装时先在 `<data>/<tools|runtimes|envs>/<名称>/` 下建 `.install-*` 暂存目录，压缩包下载到同目录的 `.download-*`，只靠 `defer` 删除。安装过程中崩溃、强制退出、断电（Node 包下载和解压要几十秒到几分钟），这两样就永远留下：①`CheckQuota` 把 `tools/`、`runtimes/` 整树算进配额，`envs/<id>/.install-*` 还被当成一个单独的环境；②「扩展 › 工具 › 立即清理」的 GC 跳过所有以 `.` 开头的目录，清不掉；③没有任何启动清理。几次中断后 2 GiB 配额被残留占满，之后每次安装都报 `ErrQuotaExceeded`，界面上又没有办法回收。同类小残留：能力包技能导入的 `<data>/.cap-skill-*`、依赖检查的 `<data>/dependency-check/analysis-*`。
- **改法**：
  1. `managed.SweepStages`：只看 `<kind>/<名称>/` 这一层，删 `.install-*` 目录和 `.download-*` 普通文件；符号链接（或类型不对）的跳过并记进 `Skipped`，删除失败（如 Windows 上文件被占用）也只跳过、不报错。不进版本目录，已晋升的版本和其他点开头的条目不动。
  2. 启动时在 `recoverCapabilityProposals` 里调用（和快照恢复、把 `applying` 改成 `failed` 放在一起）。所有托管安装都只在 `applying` 的提议下进行，重启必然结束它们，所以启动时没有在用的暂存。
  3. `GC` 结尾也调用（`立即清理` 本来就要求没有 `applying` 的提议），报告新增 `stages`，释放量计入 `freed_bytes`，界面上的「已释放」数字自动包含；`DryRun` 只统计不删。
  4. `purgeSkillStages` 顺带清 `.cap-skill-*` 和 `dependency-check/analysis-*`（保留 `dependency-check` 目录本身）。
- 测试：`managed/stage_sweep_test.go`（三类残留删除、已晋升版本 / `.keep` / 链接成 `.install-link` 的目录及其目标都不动、二次调用无操作、相对路径拒绝；残留让配额超限 → GC dry run 只统计 → GC 后配额恢复、`envs` 不再有 `.install-*` 一项；`TIDEBOT_PERF=1` 计时）；`app/skillisolation_test.go`（启动恢复清掉托管残留、保留版本目录；`purgeSkillStages` 清两类新残留）。`go test ./...`、`go test -race ./internal/capability/managed` 通过，`GOOS=windows/darwin go vet` 干净。

| 指标（本机 Linux；一次被强制退出的 Node 包安装：2 万个文件的 `.install-*` + 30 MB `.download-*`，3 轮） | 修复前 | 修复后 |
| --- | ---: | ---: |
| 配额里的 tools+runtimes 用量 | 70 723 KB（永远不降） | 启动后 3 KB |
| 「立即清理」能回收的残留 | 0 KB（GC 跳过点开头目录） | 70 720 KB |
| 清理耗时（只在有残留时发生一次） | — | 237–246 ms |
| 没有残留时的启动开销 | — | 每个 `<kind>/<名称>` 一次 `ReadDir` |

**Learned**

- 「失败时 `defer` 删除」只覆盖进程还活着的失败；凡是在数据目录里建暂存的地方，都要有一个「启动时收尸」的对应物，而且 GC 跳过的条目要和暂存命名规则对齐，否则残留会落进「算配额、但谁都不删」的缝里。
- 能否安全清理暂存，取决于有没有一个能证明「此刻没有安装在跑」的状态：这里是 `applying` 提议（启动时统一置 `failed`，GC 时拒绝并发）。`Installer.mu` 每个请求一个实例，管不了跨请求。

**参考**：本仓库 `capability.Store.RecoverStorage` 对快照 `.stage-*` 的启动清理、`purgeSkillStages` 对运行暂存的启动清理；npm 的 `cacache` 也是靠 `npm cache verify` 回收中断写入留下的 tmp。

**Ideas for later**

- 「扩展 › 工具」的用量条可以显示「残留 N MB，可清理」，让没重启的用户也知道（现在只能点立即清理）。
- `Installer.mu` 每次请求新建，跨请求不互斥；目前靠 `applying` 提议串行，若以后有不经提议的安装入口，需改成按 `DataDir` 的包级锁。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；能力包 `GC` 在删除事务里量目录大小；`cleanupSkillRegistrations` 按 capability_id 收窄。

### 2026-11-08：会话文件搜索不再漏掉超长行之后的内容，截断文本不再切断汉字（BUG / 资源占用）

**Done**

- **问题 1（漏结果）**：会话工具 `search_files` 用 `bufio.Scanner` 逐行读，缓冲上限 1 MiB。文件里只要有一行超过 1 MiB（压缩过的 JS、单行 JSON、日志），`Scan()` 报 `ErrTooLong` 后静默结束，这一行之后的内容全部搜不到，也没有任何提示。
- **问题 2（乱码 / 和约定矛盾）**：`textclip` 包写明「所有截短用户或上游文本的地方都走这里」，但有 5 处直接 `s[:n]` 按字节切：会话搜索命中行（400 B）、能力包确认卡和 `cap_read_file` 读上游文件（64 KB）、旧版 Claude Code 的 `--append-system-prompt` 技能提示（16 KB）、插件触发载荷（64 KB）、网页监控文本（200 KB）。切在汉字中间时，JSON 应答里变成 U+FFFD，命令行参数里是非法 UTF-8。
- **问题 3（误报通知）**：网页监控把切断的文本存进状态文件（JSON），重启后读回的是 `…\uFFFD`，而新抓的仍是半个字符。只有一段正文（或选择器只选中一段）的中文页面超过 200 KB 时，页面没变，重启后第一次检查就报「变化 100%」并触发任务。
- **问题 4（内存）**：搜索每个文件都 `io.ReadAll`（缓冲反复翻倍），每行再 `sc.Text()` 分配一个字符串，40 个 1 MiB 文件一次搜索分配 134 MB、63.8 万次。
- **改法**：
  1. `sessiontools`：整份文件已经按 2 MiB 上限读进内存，改用 `eachLine` 在原缓冲上按 `\n` 切行（去掉行尾 `\r`，和 `ScanLines` 一致，Windows 文件的 `$` 照样能匹配），行长不再有上限；`re.Match` 直接匹配字节，不再逐行分配。
  2. 一次搜索复用同一块读缓冲（`readCapped`，按目录项里的大小预分配），读取上限、总量上限、二进制判断都不变。
  3. 正则有字面量前缀时（`regexp.LiteralPrefix`），整份文件不含这个前缀就跳过切行。忽略大小写、交替、字符类不会有前缀，照常逐行匹配。
  4. 命中行按字符边界截到 400 B；其余 4 处改用 `textclip.Head`。
- 测试：`sessiontools/search_lines_test.go`（1 MiB+ 长行之后的命中、汉字截断仍是合法 UTF-8 且长度在 397–400 B、CRLF 的 `$` 和不显示 `\r`、前缀跳过不漏交替 / 忽略大小写 / 锚点 / 字符类、`eachLine`、缓冲复用）；`plugin/official/webmon_clip_test.go`（210 KB 单行中文页：首查 → 存状态 → 重新加载 → 再查不报变化）；`app/skillstage_clip_test.go`。用改动前的代码跑：长行、汉字截断、网页监控（报「1 项，变化 100%」）、技能提示 4 个断言失败。`search_bench_test.go` 是基准。

| 指标（本机 Linux 8 核；40 个 1 MiB 中英混排 CRLF 文件，`go test -bench SearchFiles -benchmem`，3 次取中） | 修复前 | 修复后 |
| --- | ---: | ---: |
| 命中（`needle`，每个文件 1 处） | 84.8 ms，134.3 MB，63.8 万次分配 | 37.1 ms，1.12 MB，827 次 |
| 不命中（`absent`，走前缀跳过） | 82.9 ms，134.2 MB，63.7 万次 | 12.8 ms，1.10 MB，576 次 |
| 忽略大小写（`NEEDLE`，无前缀） | 598 ms，133.7 MB，63.8 万次 | 520 ms，1.12 MB，827 次 |
| 1 MiB+ 长行之后的命中 | 搜不到 | 搜得到 |
| 210 KB 单行中文页，重启后再查 | 误报变化 100% | 不报 |

**Learned**

- `bufio.Scanner` 的缓冲上限是「静默截止」：`Scan()` 返回 false 后不查 `sc.Err()` 就等于把文件剩下的部分丢掉。数据已经整份在内存里时，直接按字节切行更简单，也不用逐行分配。
- 按字节截断的文本只要会被序列化（JSON 状态、API 应答）再拿回来比较，截断点就必须在字符边界，否则「同一份内容」重启前后不相等，比较逻辑就会误报。
- 截断测试要故意让截断点落在多字节字符中间（前面加 1–2 个 ASCII 字节）。只用汉字时，`3 × n` 正好对齐边界，旧代码也能通过。

**参考**：BurntSushi/ripgrep 的 `grep-searcher`：整块读入缓冲后按行终止符切分、复用缓冲，并在逐行匹配前先用字面量做整块预筛（`grep-regex` 的 literal 提取）。tidebot 只取最简单的一档（`LiteralPrefix` 预筛 + 复用缓冲），不引入新依赖。

**Ideas for later**

- 忽略大小写的搜索仍然很慢（40 MB 要 0.5 s），瓶颈在 Go `regexp` 的 `(?i)`。可以对纯字面量的忽略大小写模式改用 `bytes.EqualFold` 类的快速路径。
- 网页监控的「变化」按整行比较，单行页面任何一个字的变化都是 100%；可以对超长行按句切分后再比。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；能力包 `GC` 在删除事务里量目录大小；`cleanupSkillRegistrations` 按 capability_id 收窄。

### 2026-11-09：能力包「清理旧快照」量目录大小时不再占住数据库连接（资源占用 / 卡顿）

**Done**

- **问题**：`capability.Store.GC`（扩展 › 能力包 › 清理旧快照）对每个要删的旧版本先 `BeginTx`，再在事务里 `WalkDir` 整个快照目录算「已释放」大小。连接池只有 1 个连接，每个快照遍历期间调度器、WebUI 请求、运行记录写入都在等；快照越大（带 node_modules、wheel 的能力包），一次清理就卡多次。Windows/macOS 上遍历更慢、杀毒软件还会扫描。前几轮的 Ideas 里一直挂着这一条。
- **改法**（`internal/capability/lifecycle.go`）：
  1. 引用检查抽成 `gcReferences`（当前指针 + 绑定 + 运行绑定 + 组件技能版本的历史运行），事务外先查一次：被引用的版本直接跳过，不遍历。
  2. 快照不可变，大小在事务外用 `gcSnapshotSize` 量（遇到符号链接照旧拒绝，并响应取消）。
  3. 删除事务里只做轻量复核：再查一次引用（遍历期间被绑定 / 回滚到该版本的会保留）、`Lstat` 确认目标仍是普通目录（不是被换成的符号链接），然后改名、删行、记事件。`RemoveAll` 本来就在提交之后。
- 测试：`gc_walk_test.go`。①遍历快照时另一个查询必须能在 2 s 内拿到连接，且只遍历待删的那一个、被固定的版本不遍历（改动前编译期就没有这个钩子，逻辑上 `SELECT 1` 会等到事务结束）；②遍历期间新绑定的版本不删；③快照目录被换成符号链接时拒绝、外部目录不动、版本行不删；④`TIDEBOT_PERF=1` 计时。原有 `TestLifecycleUninstallBindingsAndGC` 等全过；`go test ./...`、`go test -race ./internal/capability` 通过，`GOOS=windows/darwin go vet` 干净。

| 指标（本机 Linux 8 核；1 个能力包 6 个版本，每个快照 2 万个文件，清理掉 4 个，3 轮） | 改动前 | 改动后 |
| --- | ---: | ---: |
| 清理总耗时（主要是提交后的 `RemoveAll`） | 1.27–1.37 s | 1.31–1.51 s（不变） |
| 同时每毫秒发 `SELECT 1` 的最长等待 | 48–51 ms（每个快照卡一次） | 0.6–10.8 ms（磁盘抖动，无锁等待） |
| 持连接期间的磁盘遍历 | 每个待删快照整树 | 0（只剩一次 `Lstat`、一次 `Rename`） |

**Learned**

- 「事务里先复核再动磁盘」的正确拆法是：复核在事务外先做一次决定要不要做慢活，事务内再做一次决定能不能提交；慢活夹在中间。只在事务外检查会有竞态，只在事务内检查就会占锁。
- 把 I/O 挪出事务后，原来由「同一事务内连续发生」保证的不变量（这里是「目标不是符号链接」）要在事务里用一个廉价的 `Lstat` 补回来。

**参考**：沿用本仓库 11-07 两轮（存储统计、安装配额）的做法：只读部分拿完就放连接，慢活放事务外。

**Ideas for later**

- `cleanupSkillRegistrations` 每次卸载都读出所有能力包全部版本的 lock_json 并校验 SHA-256；可以只对本能力包校验完整性，其他能力包只取组件 skill_id（或建一张组件索引表）。
- 清理时 `RemoveAll` 失败（Windows 上文件被占用）会中止后面的版本，已删的「已释放」数字也随错误丢掉；可以记下失败的 `.gc-*` 继续下一个，交给启动时的 `RecoverStorage` 收尾。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）。

### 2026-11-09：清理旧快照时删不掉文件不再中断后面的版本，残留下次自动重试（BUG / Windows）

**Done**

- **问题**：`capability.Store.GC`（扩展 › 能力包 › 清理旧快照）每个旧版本先在事务里把目录改名成 `.gc-<版本>`、删版本行、提交，再 `RemoveAll`。提交后 `RemoveAll` 一旦失败（Windows 上快照里的文件被杀毒软件或残留进程占着），直接返回错误：①版本行已经删了，界面却报失败；②后面还没处理的旧版本全部跳过；③已经释放的字节数随错误丢掉；④`.gc-*` 残留在运行期间没有任何代码会再删，只能等重启。启动时的 `RecoverStorage` 也是遇到第一个删不掉的条目就整体返回，其他能力包的 `.stage-*`、孤儿快照、`.gc-*` 都不再收尾。
- **改法**（`internal/capability/lifecycle.go`）：
  1. 提交后删不掉不算失败：版本照样计入 `removed_versions`，「已释放」只算实际删掉的部分（量一下残留），继续下一个版本。
  2. 每次 GC 结尾 `gcSweepTrash` 重试本能力包下的 `.gc-*`，**只动版本行已经不存在的**；版本行还在的是另一个 GC 改名后还没提交（可能回滚改回去）或崩溃现场，留给启动恢复。
  3. `RecoverStorage` 删不掉的条目记下错误继续处理其余条目，最后 `errors.Join` 返回（调用方本来就只记 warn）。
- 测试：`gc_remove_fail_test.go`。①5 个版本，第一个旧快照删不掉：GC 不报错、3 个旧版本都移除、另外两个的残留删干净、「已释放」只算删掉的两个；放开后再 GC 一次删掉残留并计入释放量；②版本行还在的 `.gc-*` 不被 GC 碰，启动恢复把它改回原位、校验通过；③启动恢复遇到删不掉的 `.stage-a` 仍清掉其余 3 个条目并报告错误。用改动前的逻辑（只把 `os.RemoveAll` 换成可注入的钩子）跑，①②③里 ① 报「file in use」、③ 只恢复 1 个。`go test ./...`、`go test -race ./internal/capability/...` 通过，`GOOS=windows/darwin go vet` 干净。

| 场景（单测夹具：1 个能力包 5 个版本，最旧的快照删不掉） | 修复前 | 修复后 |
| --- | --- | --- |
| GC 返回 | 错误「file in use」（版本行其实已删） | 成功 |
| 移除的旧版本 | 1 个（另外 2 个被跳过） | 3 个 |
| 报告的已释放字节 | 丢失 | 实际删掉的 2 个快照 |
| `.gc-*` 残留何时重试 | 只有重启 | 下一次 GC（任意一次清理）和重启 |
| 启动恢复：4 个待清条目，第 1 个删不掉 | 恢复 1 个就停 | 恢复 3 个，报告 1 个失败 |

**Learned**

- 「提交之后的清理」失败不能当成整次操作失败：数据库状态已经变了，再报错只会让界面和库对不上；正确做法是把残留变成可重试的状态，并且重试时用库里的事实（版本行是否存在）区分「已提交的残留」和「进行中 / 崩溃现场」。
- 启动恢复是兜底中的兜底，单个条目失败就整体返回会让其他条目一起失去兜底；这类循环要「记错继续」。

**Ideas for later**

- 托管依赖 `managed.GC` 和 `SweepStages` 删除失败目前是跳过，可以在「扩展 › 工具」显示「N 项暂时删不掉，稍后自动重试」。
- `cleanupSkillRegistrations` 每次卸载都读出所有能力包全部版本的 lock_json 并校验 SHA-256；可以只对本能力包校验完整性。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）。

### 2026-11-09：会话里确认「卸载能力包」卡片不再必然失败（BUG，工作流中断）

**Done**

- **问题**：能力包带有专属技能（由确认卡安装、只属于这个能力包）时，在会话里走「卸载」确认卡**每次都失败**，报「uninstall contents changed; review a new proposal」，重新提议也一样，只能去扩展页直接卸载。原因：卸载前要判断技能还有没有被「仍可执行的提议」引用（`historyRefQueries` 里 `capability_proposals` 那一条），而卸载卡自己的 payload 里就有 lock 和删除摘要，列着要删的技能 ID。①提议时算出的摘要是「删除技能 X」；②点确认后卡片变成 `applying`，在写锁里重算摘要时，这张卡自己就把 X 算成「被提议历史引用」→ 摘要变成「保留 X」→ 和用户看过的摘要不一致 → 拒绝。同一会话里模型提了两次卸载卡时，第二张的摘要还会被第一张带偏成「保留」。问题从 P3（`239b824`）起就有，v0.2.7 已带出去；原有测试的能力包只有 MCP 组件，没有技能，所以没测到。
- **改法**：引用查询排除 `kind='uninstall'` 的提议。卸载卡不会安装或固定任何东西，它的 payload 就是要删的东西本身；被另一个能力包共享的技能仍由 `capability_versions` 的 lock 判定为共享，不受影响。安装 / 更新 / 绑定 / 修复 / 技能优化这类提议照旧算引用。
- 测试：`capability/uninstall_proposal_selfref_test.go`（预览 → 建两张卸载卡 → 待确认时预览仍是「删除」→ 认领 → `UninstallVersionWithReport` 成功并删掉技能；进行中的更新提议仍保留技能）；`app/capability_lifecycle_proposals_test.go` 新增端到端：会话里确认安装 `pdf` → 解绑 → 提卸载卡 → 走 `CapabilityRequest("confirm")`，能力包卸掉、技能注册删掉、卡片 `applied`。改动前两个新测试都失败（报的正是「uninstall contents changed」）。`go test ./...` 全过。

| 场景（带 1 个专属技能的能力包，会话卸载卡） | 修复前 | 修复后 |
| --- | --- | --- |
| 确认卸载 | 失败（摘要不一致） | 成功，删除技能注册 |
| 卡片待确认时重算的摘要 | 「保留：被提议历史引用」 | 「删除」，与卡片一致 |
| 同会话有两张卸载卡时新卡的摘要 | 被另一张带偏成「保留」 | 「删除」 |

**Learned**

- 「是否被引用」的扫描如果包含「操作记录 / 提议」类表，要排除正在执行的这次操作本身；否则「执行前复核」会把自己算进去，复核永远不通过。
- 测试夹具只覆盖最简单的组件类型（MCP）时，跟技能相关的整条分支等于没测；生命周期测试至少要有一个带技能的夹具。

**Ideas for later**

- 卸载确认路径仍把清理计划算三遍（确认前 `PreviewUninstall` 一遍，写锁里预览比对一遍、真删一遍），每遍都全表扫任务版本、工作流版本和执行快照；可以在写锁里只算一遍计划，比对后直接按计划删。
- `cleanupSkillRegistrations` 的 `capability_run_bindings` 计数与技能无关，却在每个技能的循环里查一次，可以提到循环外。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`cleanupSkillRegistrations` 只对本能力包校验 lock 完整性。

### 2026-11-09：扩展页安装 / 重新扫描 / 更新 / 试用 / 导入失败时不再留下空会话（BUG / 业务逻辑矛盾）

**Done**

- **问题**：扩展页有 5 个入口要先建一个空白会话放确认卡，再发第二个请求：发现页「预览确认卡」/ 搜索结果安装（`capPropose`）、管理弹窗的「重新扫描」「更新」「试用」、导入能力包文件。第二个请求失败（已安装、来源格式不对、离线拉不到 Git、依赖检查超时、包无效、绑定失败）时界面只报错，但刚建的会话留在「会话」列表里：没标题、没轮次、没有卡片。每点一次失败就多一个，用户只能逐个手动删。会话页自己的「新会话」已经有相反的约定（`dropEmpty`：第一次发送失败就删掉刚建的会话），两边矛盾。
- **改法**（`src/capabilities.js`）：新增 `capInNewSession(work)`，5 个入口都走它：先建会话，`work` 失败（含同步抛错）就尽力 `DELETE` 刚建的会话，再把原错误抛给调用方，界面报错不变；删除本身失败也不覆盖原错误。成功的会话照旧保留并跳转。服务端 `DeleteChatSession` 会一并删掉它的待确认提议，不碰 `applying` 的。
- 测试：`capability_session_drop_test.go`（静态：`capabilities.js` 只剩 helper 一处建会话、5 个入口都走 helper；node：成功不删、失败删并原样抛错、同步抛错也删、建会话失败不发删除、删除失败不覆盖原错误）。改动前跑失败。`go test ./internal/webui`、`build-webui.py --check`、`check-i18n.py` 通过。

| 场景（演示实例，Playwright 在发现页输入无效来源点 3 次「预览确认卡」） | 修复前 | 修复后 |
| --- | ---: | ---: |
| 「会话」里多出的空会话 | 3 | 0 |
| 界面报错 | 有 | 有（不变） |

截图：`/workspace/tidebot-shots/extensions-discover-failed-install-no-empty-session-1024x655.png`（不在仓库内）。

**Learned**

- 「先建容器、再填内容」的两步流程，第二步失败要有回滚，否则失败的点击会变成用户可见的垃圾数据；同一个仓库里同类流程（会话页 `dropEmpty`）已经有约定时，新入口要复用同一个约定。
- 只在前端回滚覆盖不了「浏览器在两步之间关掉」的情况，但那种窗口很短；真正彻底的做法是服务端一次请求里建会话 + 建提议。

**参考**：本仓库 `run-chat.js` 的 `dropEmpty`（会话页第一次发送失败删除刚建的会话）。

**Ideas for later**

- 服务端可以让 `propose` / `update` / `rescan` / `import` 接受「新会话」并在同一事务里建会话和提议，彻底去掉两步之间的窗口。
- 已经积累的空会话（`origin='chat'`、0 轮、无提议、无绑定、超过 N 天）可以考虑纳入数据保留清理；要先确认不会误删用户刻意留着的空白会话。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`cleanupSkillRegistrations` 只对本能力包校验 lock 完整性、把 `capability_run_bindings` 计数提出循环。

### 2026-11-09：会话确认卸载能力包时写锁里只算一次清理计划（资源占用 / 卡顿）

**Done**

- **问题**：会话里确认「卸载」卡片走 `UninstallVersionWithReport(…, reviewed)`，在持有写锁（连接池只有 1 个连接）的事务里把技能清理计划算了两遍：一遍和卡片上用户看过的摘要比对，一遍真删。每遍都读出全部能力包版本的 lock 并校验 SHA-256、全表扫一次任务 / 技能组合版本、工作流版本、工作流执行快照、会话绑定和提议。历史越多，卸载期间调度器和 WebUI 请求等得越久。另外 `capability_run_bindings` 的计数与技能无关，却在每个技能的循环里各查一次。
- **改法**（`internal/capability/uninstall_cleanup.go`、`lifecycle.go`）：`cleanupSkillRegistrations` 拆成只读的 `planSkillCleanup` 和按计划删除的 `applySkillCleanup`。`uninstallPinned` 在写锁里算一次计划，有卡片摘要就比对，不一致照旧拒绝；一致就按同一份计划删，报告也直接用这份计划。预览和扩展页直接卸载的结果不变。运行绑定计数提到循环外。
- 测试：`uninstall_plan_perf_test.go`。①确认卸载时历史只扫 1 次（改动前 2 次），报告与卡片摘要一致、技能注册删除；②过期摘要仍拒绝且不删技能、不改状态；③`TIDEBOT_PERF=1` 计时。`go test ./...`、`go test -race ./internal/capability/...` 通过，`GOOS=windows/darwin go vet` 干净。

| 指标（本机 Linux 8 核；1 个带专属技能的能力包，5000 条 8 KB 任务版本历史，3 轮） | 改动前 | 改动后 |
| --- | ---: | ---: |
| 会话确认卸载耗时（全程持写锁） | 66–71 ms | 41–42 ms |
| 写锁内历史全表扫描次数 | 2 | 1 |
| 写锁内 lock 读取 + SHA-256 校验次数 | 2 × 全部版本 | 1 × 全部版本 |

**Learned**

- 「复核后执行」如果复核和执行各自重算一遍，等于把最慢的那部分在锁里做两次；先算出计划、比对、再按同一份计划执行，既省一半时间，也保证删掉的正是比对过的内容。

**Ideas for later**

- `uninstallPinned` 前半段的引用检查（会话绑定、当前任务 / 工作流定义、进行中的执行快照）仍是全表 JSON 解析，没有 `strings.Contains` 预筛；可以照 `skillsReferencedInHistory` 加预筛。
- `planSkillCleanup` 仍对所有能力包的全部版本做 SHA-256 校验；能力包多、版本多时可以考虑按 `capability_id` 先只校验本包，其他包只取组件 skill_id（要先确认不弱化防篡改语义）。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）。

### 2026-11-09：会话回答中途 tidebot 被强退后，下一轮回答不再从会话里消失（BUG，数据丢失）

- **问题**：`SendChatTurn` 用 `chat_sessions.turns + 1` 当新一轮的 `turn_index`，`turns` 只在这一轮结束时（`release`）加一，而轮次行在运行开始时（`OnStart`）就写进 `chat_session_turns`（主键 `session_id, turn_index`）。会话回答中途核心被强退、崩溃或断电时，这一轮的行已经写了，计数却没加；启动时 `recoverChatSessions` 只把状态改回 `idle`。下一次发消息又拿到同一个序号，插入撞主键，只记一条警告，**这一轮照常运行、花钱，但回答不出现在会话里**（运行记录里有，`--resume` 的 transcript 里也有，模型「记得」用户看不到的那轮）。计数也比轮次列表少一，50 轮上限跟着偏。
- **改法**（`internal/app/chatsession.go`）：新一轮序号改用 `MAX(turn_index)+1`（在把会话置为 `running` 之后读，同一会话一次只有一轮）；`release` 和启动恢复都把 `turns` 设为 `max(turns(+1), 轮次行数)`，被中断的那轮算进计数，写行失败的那轮仍按原来计入上限，计数只增不减。
- 测试：`chatsession_recover_test.go`。①一轮完成后模拟「第 2 轮行已写、会话仍 running、turns=1」，恢复后 turns=2；再发一轮序号为 3，会话里 3 轮都在，第 3 轮就是新运行；②计数大于行数时不回退。改动前①在恢复后报 `turns 1 list 2`，跳过这一步后报 `next turn index 2, want 3`（新一轮被丢）。`go test ./...`、`-race -count=3` 通过。

| 场景 | 修复前 | 修复后 |
| --- | --- | --- |
| 回答中途强退后再发 1 条消息，会话里能看到的新回答 | 0/1（撞主键被丢） | 1/1 |
| 恢复后计数 / 轮次列表 | 1 / 2 | 2 / 2 |

**心得**：「先写明细行、结束时再加计数」的两步，中间一旦进程没了，计数就落后于行；下一个序号要从行本身推出来，计数在恢复时按行对齐，而不是两边各记各的。

**后续想法**：
- 被中断那一轮的花费：`recoverInterruptedRuns` 关掉的运行若有已记的花费，没有加进会话 `cost_total`；可以在恢复时按轮次行重算。
- `OnStart` 写轮次行只有 3 s 超时、失败只记日志；写不进去时可以让这一轮直接失败，避免「跑了但会话里看不到」。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`uninstallPinned` 引用检查加 `strings.Contains` 预筛。

### 2026-11-09：会话回答中途被强退，那一轮已记的花费补进会话总额（BUG，账不平）

- **问题**：运行中每隔几秒把用量写进 `runs.cost_amount`，但会话 `cost_total` 只在这一轮结束时（`release`）累加。回答中途核心被强退 / 崩溃 / 断电，这一轮已经花了、运行记录里也有金额，会话总额却永远少这一笔；`recoverChatSessions` 只把状态改回 `idle`。
- **改法**（`internal/app/chatsession.go`，`recoverChatTurnCosts`）：启动恢复时只找「会话仍是 `running`、`turn_index` 大于计数」的轮次——即 `release` 没来得及计入的那一轮，把它运行上**已记的花费**换成 USD 加进总额；加花费、对齐计数、改回 `idle` 是同一条 `UPDATE ... WHERE status='running'`，重复恢复不会重复加。已计入的历史轮次不重算，改过汇率也不会把总额抬高；已经是 `idle` 的会话不动。
- 单连接池：汇率先读（冷缓存会再查库），再发查询；行读完、关掉之后才写。
- 测试（`chatsession_recover_test.go`）：①中断轮 0.25 补进总额，起点运行（第 0 轮）不算，连续恢复两次仍是 0.75，下一轮完成后不重复计；②第 1 轮按 7 计入后汇率改成 3.5，恢复只加中断轮（1 + 2 = 3），idle 会话不动；③人民币换算；④冷汇率缓存 + 单连接不阻塞（把读汇率挪到查询之后，该测试 5 s 超时失败）；⑤去掉恢复调用后①–④均失败。`go test ./...`、`go test -race ./internal/app` 通过。

**心得**：恢复只补「确定没记过的那一笔」，用当时记下的数，不按现价把整本账重算；「补账 + 标记已补」放在同一条语句里才天然幂等。

**后续想法**：
- 旧版本已经恢复成 `idle` 的会话，中断轮的花费仍未计入（无法与正常结束的轮次区分，宁少不多）。
- `OnStart` 写轮次行失败时让这一轮直接失败（仍未做）。
- 仍未做：WebUI 单包去注释/压空白（发现 #5）；`uninstallPinned` 引用检查加 `strings.Contains` 预筛。

### 2026-11-09：先不设限 P0——去掉看不见的默认限制（业务逻辑矛盾）

方案：`unlimited-first`（技能 → 运行 / 会话 → 采用 → 存为任务 → 再逐步加限制）。P0 只去掉默认值，不放开执行命令。

- **单次 $0.05**：`cost.CheckBeforeRun` 的 `runMaxUSD<=0 → 0.05` 删掉，0 = 不限，日预算剩余用 `lowerCap` 收紧；`admitRun` 对不属于任务的运行（运行对话框、重跑、按钮、会话每一轮、工作流节点）传 0，`a.Cost==nil` 时的 0.05 兜底也删掉。辅助分析（依赖检查 $1、技能分析 $0.10、对照评测、试运行）的显式上限不变。`RunPromptEx` 默认参数去掉误导的 `--max-budget-usd 0` 和固定的 `--effort low`（用户运行的 effort 交给 Claude Code，辅助分析仍自带）。
- **新任务**：`tasksvc.Create` 不再写单次 0.05 的预算行；任务表单默认不勾「任务费用控制」、金额留空（不限）、计划默认「手动」。
- **迁移 044**：只删 tidebot 自己填的上限——模式 `task`、无 token 上限、金额正好 USD 0.05（或 CNY 0.05×当前汇率，±0.0001）、没有任何一次 `cost_policy_update` 改过单次金额（表单原样保存不算改）、也不是 034 从用户自设值压下来的。原值写进 `operation_log(unlimited_default_migration)`，`cost_policy_revision+1` 让升级前打开的编辑框必须重载。和方案原稿的差异：方案写的是 `revision=1`，但 WebUI 新建任务时会立即保存一次花费策略（revision=2），只看 revision 会漏掉绝大多数从表单建的任务，所以改成按审计日志判断金额是否被改过。
- **花费页提示**：升级后花费页顶部一条页内横条「已为 N 个任务移除默认的单次上限 $0.05」，悬停列出任务名，「全部恢复」按日志原样写回（显示币种变了会换算；之后用户又设过的上限保留），× 关闭后不再出现。`POST /api/spend/unlimited-notice {action: restore|dismiss}`，登录 + CSRF。
- **30 分钟**：`config.DefaultTimeout` 默认 0，`Validate` 允许 0（负数、不足 1 s 报错）；配置里写了 `default_timeout` 的照旧生效。工作流 `TimeoutMinutes` 0 = 不限（不再改写成 30），**engine 在 0 时直接用父 context**——否则 0 分钟就是立刻超时。编辑器「限制总时长（分钟）」改为勾选项，默认不勾；已保存的工作流定义保留原值，不生成新版本。
- **会话 50 轮**：不再拦截，`turn_max` 换成 `turn_hint`，满 50 轮只显示「对话较长」小标签（悬停说明上下文变长、花费变高），仍可发送；`ErrChatTurnLimit` / `turn_limit` 和对应文案删除。
- **确认卡说法**：`--bare` 下钩子不跑，危险操作确认从不触发；扩展页健康卡的「等你确认」改为「启用中的任务」，通知分组说明去掉「操作需要你批准」。`pending_confirmations` 表和 hook 代码留给 P1 处理。
- 保留：全局每日预算（新装默认 $5，可设为不限）；没设就完全不限，不提醒。
- 测试：`cost_test`（0 = 不限、全局剩余、显式上限）、`app/unlimited_defaults_test`（不属于任务的运行无单次上限、参数里没有 `--max-budget-usd` / `--effort`、辅助分析仍带上限、新任务无上限）、`db/unlimited_defaults_test`（八种任务：未改默认 / 表单原样保存 / 改过又改回 / 自设 / 有 token 上限 / global 模式 / CNY 默认 / 旧汇率 CNY，迁移可重复）、`tasksvc/unlimited_notice_test`（恢复、换算、用户新设的保留、关闭后不可恢复）、`webui/spend_unlimited_test`（接口、CSRF、表单默认值、转义）、`workflow` 0 不设截止时间、`config` 0 合法；第 51 轮可发送。`go test ./...`、相关包 `-race` 通过。

**心得**：一个「默认值」散在后端兜底、表单预填、迁移物化三处，单删一处等于没删；迁移判定「用户有没有动过」要看真正记录用户意图的地方（审计日志），而不是一个被创建流程顺手 +1 的计数。

**后续（P1 起）**：执行命令的安全底座（沙箱 `--settings`、`SensitiveReadDeny`、危险命令 deny 集、完整性校验、preflight 检测 bwrap/socat、删除 hook 写入）；原生 Windows 照常允许「可执行命令」，分段上标「无系统沙箱」，第一次使用时用应用内说明框讲一次。运行对话框 / 任务 / 会话 / 工作流三档权限（P2）；会话调技能闭环与「存为任务」锁定采用版本（P3）；任务表单自动推断的计划仍会自动填入（P3 改为只作建议）。

### 2026-11-10：卸载能力包的引用检查先做子串预筛，不再把每份当前定义整份解析成树（资源占用 / 卡顿）

- **问题**：`uninstallPinned` 在写锁事务里把所有会话的 `bindings_json`、所有任务 / 技能组合的当前版本、所有未删工作流定义、进行中的工作流快照逐份 `json.Unmarshal` 成 `any` 再遍历，看是否出现能力包 id 或它的技能 id。绝大多数定义根本不提这些 id，却每份都要分配一整棵树（8 KB 的任务约 32 次分配、84 KB），任务和会话一多，卸载 / 预览就占着写锁做无用功。历史表的扫描（`skillsReferencedInHistory`）早已有子串门槛，这里一直没有（之前几轮的「后续想法」）。
- **改法**（`internal/capability/lifecycle.go`）：`references` 先看原文里有没有任一 id 的字面子串；没有、且没有把 id 字符写成 `\u00XX` 的转义时，只用 `json.Valid` 判断是否损坏（损坏照旧按「有引用」拒绝卸载），不再解码。有子串、id 含非常规字符、或出现可疑转义时，照旧完整解析，判定和以前一样（子串但不是 JSON 字符串值、只是键名都不算引用）。行用 `sql.RawBytes` 原地读，不再每行复制成 string。
- 数字（本机 Linux amd64，8 核；2000 个任务当前版本（Go 编码、含 `<>&` 转义的 8 KB 提示词）+ 2000 个会话，`TIDEBOT_PERF=1 go test -run TestUninstallReferencePerf`，5 次）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 卸载预览（写锁事务内）耗时 | 268–277 ms | 172–178 ms |
| 单份 8 KB 定义未命中时 | 115 µs，84 KB / 32 次分配 | 64 µs，0 次分配 |

- 测试（`uninstall_refs_test.go`）：命中（能力包 / 技能值、`\u005f` 转义写出的 id）、未命中（HTML 转义、子串非值、id 只作键名）、损坏 JSON 和截断转义仍拒绝、空 / null、非常规 id 走完整解析；未命中时分配 ≤1 次（改前 32 次）。`uninstall_cleanup_test` 的「旧做法」基线改为直接整份解析。`go test ./...`、`go vet`、`-race`（capability、app）通过。

**心得**：「先 `Contains` 再解析」的门槛要守住两件事才不改变判定：转义写法（`\u00XX`）可能让字面搜索漏掉 id，损坏数据原来是「宁可拒绝」——用 `json.Valid` 保住后者，比解析成树便宜得多。

**后续想法**：
- 剩下的时间主要在 `json.Valid` 和 SQLite 读 2000×8 KB；会话 `bindings_json` 已有 `capability_bindings` 规范化表（触发器同步），这一路的扫描可以只留给技能 id，能力包 id 直接查表。
- 仍未做：WebUI 单包去注释 / 压空白（发现 #5）；会话 `OnStart` 写轮次行失败时让这一轮直接失败。

### 2026-11-09：先不设限 P1——执行命令的安全底座（内部能力，用户还用不到）

**先验证：`--bare` 下 `--settings` 里的沙箱和权限规则到底生不生效**

Claude Code 2.1.301，Debian 13（bubblewrap 0.12.0、socat 1.8.0.3），和 tidebot 一样的启动方式：`--bare`、独立 `CLAUDE_CONFIG_DIR`、`--permission-mode dontAsk --permission-prompts none`、`--strict-mcp-config`，假 HOME 和假项目放在 `/tmp` 以外（沙箱里 `/tmp` 可写，放那里会误判）。`--settings` 打开 `sandbox.enabled`、`failIfUnavailable`、`allowUnsandboxedCommands:false`、`autoAllowBashIfSandboxed`，加 denyWrite / credentials / `network.strictAllowlist`。每项都跑过不带沙箱的对照组。

| 试的事 | 带 `--settings` 的结果 | 对照（无沙箱） |
|---|---|---|
| `touch ~/probe_home` | Read-only file system | 成功 |
| 写 `~/.claude/settings.json`、`./.mcp.json`、`./CLAUDE.md`、`./.claude/settings.json` | Read-only file system | CLAUDE.md 写成功；`.mcp.json` / `.claude/*` 被 Claude Code 自带保护拒绝 |
| 写项目外的 `../outside_probe` | Read-only file system | 成功 |
| 在项目里新建文件 | 成功 | 成功 |
| `cat ~/.ssh/id_test`（`credentials.files` 拒绝） | No such file | 读到内容 |
| Read 工具读 `~/.ssh/id_test`（`Read(~/.ssh/**)` 拒绝） | denied by your permission settings | 读到内容 |
| `curl example.com`（不联网） | 403 host is not on the allow list | 200 |
| 联网开（`permissions.allow ["WebFetch(domain:*)"]`，不设 strictAllowlist） | 200 | — |
| `sudo …`、`git push --force` / `-f`、`curl … \| sh` / `\| bash` | 都被 deny 规则拒绝 | — |
| `credentials.envVars` 拒绝 `ANTHROPIC_API_KEY`，命令里 `echo ${ANTHROPIC_API_KEY:+…}` | KEY_ABSENT | KEY_PRESENT |
| PATH 里去掉 bwrap + `failIfUnavailable` | 退出码 1：「sandbox required but unavailable … refusing to start」 | — |
| 沙箱里连 tidebot 的 IPC Unix socket | `socket()` EPERM | 可连 |
| `denyRead` 应用目录 + `allowRead` 其中的技能目录 | 技能文件可读，其余不可见 | — |

结论：`--bare` 只跳过钩子，`--settings` 里的 sandbox 和 permissions 照常生效，可以作为执行命令的底座。`dangerouslyDisableSandbox` 没能实测到（模型拒绝发出），只按文档：`allowUnsandboxedCommands:false` 时忽略，dontAsk 下也不会去问。

**做了什么**

- **系统沙箱**（`guard.SandboxSettings`，`app.applyExecSandbox`）：只用于内部的 `RunMode "exec"`（用户入口 P2 才开）。每次运行在 `data/run-sandbox/<id>.json`（0600）写一份设置，用 `--settings` 传入，运行结束删掉，启动时清空残留。可写：工作目录和 `--add-dir`；可读：`--plugin-dir`、PATH；tidebot 自己的 home / data / IPC 目录不可读（不然沙箱里的命令能连上没有 token 的 IPC socket，等于逃出去）；`TIDEBOT_IPC` 也从命令环境里去掉。Linux / macOS 上沙箱起不来就**拒绝运行**（`ErrSandboxUnavailable`），不降级。
- **显式禁止写 agent 配置**：`~/.claude`、`~/.claude.json`（只在存在时列，避免留下占位文件），每个可写目录里的 `.claude/`、`.mcp.json`、`CLAUDE.md`、`AGENTS.md` 等其它 agent 的配置。
- **禁止读敏感目录**：所有运行（不止 exec）都加 `SensitiveReadDeny`（`~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.kube`、`~/.docker`、`~/.config/gh` 等的 `Read(...)`），exec 运行再加沙箱 denyRead 和 `credentials.files`。
- **命令环境里拿掉 API key**：`credentials.envVars` 拒绝 `ANTHROPIC_API_KEY`、`ANTHROPIC_AUTH_TOKEN`、当前供应商的 key 和插件密钥。**不用** `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1`：实测它会把权限模式改回 default（无视 dontAsk）、沙箱里的 home 变成可写、并在项目和 home 留下一堆 0 字节文件（package.json、.env*、node_modules、.bashrc…）；exec 运行会主动去掉这个变量。
- **固定 deny**（`guard.DefaultRules`，所有运行）：sudo、`git push --force/-f`（各种位置）、`… | sh/bash/zsh`；Windows PowerShell 版本加 `| iex` / `Invoke-Expression`。
- **运行后检查 agent 配置**（`guard.SnapshotAgentConfig` / `Diff`）：运行前后对 `~/.claude` 的设置 / CLAUDE.md / skills / agents / commands / hooks、工作目录及其上级的 agent 配置做指纹（不读 `.credentials.json`；`~/.claude.json` 不算，用户自己的会话随时在改它）。有变化就记到 `runs.agent_config_changes`（迁移 045）、写 `operation_log(agent_config_changed)`、发紧急通知「检测到 agent 配置被改动」，运行详情顶部列出改了哪些文件。**不自动还原**（还原本身就是改用户配置）。迁移 045 给原来订阅了 confirm_needed 的通知规则补上新事件。
- **bubblewrap / socat 检测**：设置 › 安全新增「命令沙箱」一行：可用 / 缺组件 / 无系统沙箱（Windows）。缺组件时点开应用内说明框，给出按包管理器生成的安装命令（apt-get / dnf / yum / pacman / zypper / apk）和复制按钮；tidebot 不替你跑 sudo。
- **平稳停止**：沙箱运行时 Claude Code 会在工作目录放 0 字节占位文件（.bashrc、.gitconfig、.vscode、.idea…），SIGTERM 会清掉，SIGKILL 会留下。runner 新增 `StopGrace`：exec 运行取消时先 SIGTERM，10 秒后再杀进程组（其它运行照旧立即 SIGKILL）。
- **删掉失效的确认卡钩子**：`guard.Check` / 规则正则 / `hook.go`、`guard.check/list/approve/deny` RPC、`HookExe`、`guard-settings.json` 写入、仪表盘的待确认数和 `tidebot_pending_confirmations` 指标；`tidebot-helper hook …` 只回 `{}`，旧配置不会弹窗。`pending_confirmations` 表保留。
- **Windows**：没有系统沙箱，不写沙箱设置；deny 规则（含 PowerShell 版本）、敏感目录 deny、环境变量处理、运行后检查照常生效。界面标注和第一次使用的说明框在 P2。
- 测试：guard `TestDetectSandbox`、`TestSandboxSettings`（含 Private / allowRead、Windows 路径）、`TestDangerDeny`、`TestSensitiveReadDenySameSource`、`TestAgentConfigIntegrity`；runner `TestStopGraceLetsClaudeCleanUp`（SIGTERM 后子进程清理 / 0 时不清理）；app `TestExecRunArgs`、`TestExecRunRefusedWithoutSandbox`、`TestExecRunAgentConfigChange`（改 `.mcp.json` → 记录、通知、不还原）、`TestEditRunNoSandbox`、`TestExecSandboxEnv`、`TestGuardArgs`；db `TestAgentConfigCheckMigration`；webui 设置接口带 sandbox。

**心得**：「生效了吗」只能实测——`--bare` 跳过的是钩子而不是 settings；而看起来更省事的 env scrub 开关反而悄悄关掉了 dontAsk。沙箱的边界要连「自己」一起算：tidebot 的 IPC socket 没有 token，不挡住就是沙箱的后门。

**后续（P2）**：运行对话框 / 任务 / 会话的「可执行命令」入口；Windows 分段标注「无系统沙箱」和第一次使用说明框；preflight 把 exec 模式缺沙箱列为问题；可选的 `-tags e2e` 真 bwrap CI 测试；补一次 `dangerouslyDisableSandbox` 的直接实测。

### 2026-11-09：先不设限 P2——三档权限上线

**做了什么**

- **三档权限**：运行对话框、任务表单、编辑并重新运行、会话（运行页追问和会话页）都能选「只读 / 可修改 / 可执行命令」。新运行、新任务、新会话默认「可执行命令」；老任务没有 `run_mode`，照旧按「可修改」跑（`--restricted`），不会被悄悄升级。
- **可执行命令**：在系统沙箱里跑命令和技能脚本（P1 的底座），**默认联网**（WebFetch / WebSearch / 命令都能访问网络，产品决定：技能常要下载或调 API）。写范围、敏感目录禁读、命令环境去 API key、固定 deny（sudo / force-push / curl|sh）、运行后 agent 配置检查都保留。
- **不选目录也能执行**：在 `data/run-work/run-*` 建一个临时目录运行，结束后删掉；运行列表、最近使用、重新运行都不显示这个内部路径。`applyExecSandbox` 额外拒绝把包含 tidebot 自己 home / data / IPC 的目录设为可写。
- **会话**：建会话时带权限（`permission_mode`），输入框下方可随时切换（`PUT /api/chat-sessions/{id}/mode`，运行中不能切）；可修改 / 可执行命令在用户自己的目录上和改文件的运行互斥（`dir_busy`）；可执行命令档不再加「不联网」deny。
- **任务**：表单新增「权限」和「推理强度」（默认 / 低 / 中 / 高，默认不传 `--effort`）；`run_mode`、`effort` 存在任务定义里并校验。
- **Windows**：可执行命令旁标「无系统沙箱」；第一次使用时在对话框里展开一次说明（仍然有效的保护、只在信任的目录和技能上用），点「知道了，继续」后照常运行，以后不再出现。
- **preflight**：可执行命令（运行或 exec 任务）多一项「命令沙箱」：缺 bwrap / socat → 阻塞并给安装命令；Windows → 不确定（无系统沙箱）；可用 → 通过。
- 测试：app `TestStartRunExecInFolder`、`TestStartRunExecScratch`、`TestExecRefusesFolderHoldingTidebot`、`TestTaskRunModes`、`TestChatSessionModes`、`TestPreflightExecSandbox`；webui `TestPermissionModesAPI`（会话建 / 切权限、坏值 400、任务 run_mode / effort 往返）、`TestExecScratchRunHidesFolder`。

**没做 / 留到后面**

- CI 里真跑 bwrap 的 e2e：需要 claude 二进制和模型 key，GitHub 的 Ubuntu 24.04 还限制非特权 user namespace，不便宜，先不做；沙箱参数由单测覆盖，P1 有手工实测表。
- 工作流节点的三档权限（P4）；会话技能草稿闭环（P3）；任务导出 / 导入带上 `run_mode`、`effort`；`dangerouslyDisableSandbox` 的直接实测。

**心得**：「默认执行」最容易漏的是没有目录的情况——落回数据目录就等于把 tidebot 自己交给命令；临时目录 + 可写目录不得包含自己，两道一起才稳。

### 2026-11-09：先不设限 P3——会话调技能闭环、存为任务锁定版本

**做了什么**

- **会话里改技能**：会话页「改技能」把一个已绑定的技能复制成会话草稿（`<data>/chat-sessions/<id>/draft`，删会话时一起删；不写进任何 `.claude/skills`）。之后每一轮都加载草稿代替原版本；可修改 / 可执行命令档把草稿目录 `--add-dir` 给模型，让它按对话直接改；只读档只加载、提示模型给出修改建议。
- **草稿条**（对话和输入框之间）：「用草稿试跑」把第一条请求再发一次；「保存为版本」存成新版本（技能页里是一条待处理的修改建议，不发通知，不改当前版本）；「采用 vN」先弹应用内确认，列出跟随当前版本的任务和锁定版本的任务数，**用户点了才生效**，绝不自动采用；「×」丢弃草稿（已采用的保留）。
- **存为任务**：运行页（任何不属于任务的运行，包括会话的轮次）和会话页都能「存为任务」，带上指令、目录、权限、服务商，技能**默认锁定**到会话里采用的版本（没采用则锁定当时用的版本）。会话和快速运行没有推理强度，预设为「默认」。
- **新任务默认仅手动**：从指令里读出的时间（如「每天早上 9 点」）只在运行计划旁显示「按建议：每天 9:00」，点一下才填；用户动过计划后不再提示。
- **任务导出 / 导入**带上 `run_mode`、`effort`；导入可执行命令档的任务会提示一句；老文件没有这两项照旧。
- 运行记录只记真实的技能版本，不记草稿。
- 测试：app `TestChatSkillDraftLoop`（未绑定拒绝、草稿在数据目录、`--add-dir`、提示文件加载草稿内容、只读档无 `--add-dir`、保存不重复、采用后锁定新版本、删会话清草稿）、`TestChatTaskPresetFromRun`（运行的锁定版本、草稿里有软链接拒绝保存）；webui `TestChatDraftAPI`（错误码、405、CSRF、未登录）、`TestTaskTransferRunMode`、`TestChatDraftUIMarkup`（采用前必须确认、计划不自动填）。

**没做 / 留到后面**

- 运行和会话不记录推理强度，存为任务时只能是「默认」。
- 一个会话同时只有一个技能草稿；草稿状态存文件（没有加迁移，避免和并行的优化轮次撞迁移号）。
- 工作流节点的权限档（P4）；CI 真 bwrap e2e；`dangerouslyDisableSandbox` 的直接实测。

**心得**：「改完能马上试」和「不自动生效」并不冲突——草稿只在本会话生效，版本和采用分两步，影响范围在确认框里说清楚，用户就敢放手让模型改技能。

### 2026-11-09：先不设限 P4——工作流对齐

**做了什么**

- **工作流可选目录和三档权限**：编辑器顶部「工作目录 + 只读 / 可修改 / 可执行命令」，每个技能步骤都继承；新工作流默认「可执行命令」（与运行、任务一致），可修改需要先选目录。目录过 `CheckRunDir`（敏感目录、tidebot 自己的目录拒绝），运行快照记真实路径。
- **会写入的档位**：步骤依次运行（并行数按 1 算），选了目录时整个工作流运行期间锁住该目录（被占用 → 409「目录正被使用」）；可执行命令不选目录时所有步骤共用一个 `data/run-work/wfr-*` 临时目录，结束删除。
- **老工作流不变**：没有 `run_mode` 的已保存工作流按原来的只读、各步骤独立空目录运行，打开编辑器也不会变成「有未保存修改」。
- **节点没有隐藏上限**：测试确认节点运行不带 `--max-budget-usd`、`--restricted`（执行档）、也不带默认超时。
- **定时 / 预算复用任务**：编辑器「定时 / 预算」打开新建任务表单，目标是这个工作流（默认固定当前版本，也可选「始终用最新保存版本」），指令一栏变成「输入」，目录 / 权限 / 技能字段隐藏。任务的预算、单次上限按每个步骤生效，任务超时作用于整个工作流运行，重试、通知照常。工作流卡片和编辑器名称旁显示绑定的计划（悬停列出任务）；任务详情显示工作流和版本；立即运行跳到工作流运行页。
- **可选总预算**（默认关闭，USD / CNY）：累计花费到上限后不再启动新步骤，已经在跑的步骤以剩余额度封顶。
- 任务导出 / 导入带上工作流（按 id，找不到按名称并改为跟随最新版本，提示一句；都找不到报错）。
- 没有加迁移：任务 spec 本来就是 JSON。
- 测试：workflow `TestWritingWorkflowSerializesNodes`、`TestWorkflowBudgetStopsFurtherNodes`、`TestWorkflowSettingsValidateAndVersionStart`；app `TestWorkflowExecSharesScratchAndHasNoHiddenLimits`、`TestWorkflowFolderEditAndChecks`、`TestWorkflowTotalBudget`、`TestTaskRunsWorkflow`；webui `TestWorkflowTaskAPI`、`TestWorkflowAlignmentUI`。

**没做 / 留到后面**

- 工作流运行本身不记录来自哪个任务（节点运行带 task_id，花费照常归到任务）。
- 写入档按整个工作流串行，没有做「只读步骤仍并行」的细分。
- CI 真 bwrap e2e；`dangerouslyDisableSandbox` 的直接实测；运行 / 会话不记录推理强度。

**心得**：把「定时 / 预算」做成「建一个目标是工作流的任务」，比给工作流再造一套调度省事得多，重试、通知、花费归属全部自动跟上。

### 2026-11-09：先不设限 P5——收敛入口

**做了什么**

- **主线「技能 → 会话」**：技能列表每行加「对话」（▷ 运行改成图标按钮），技能详情顶部主按钮是「对话」；点了新建一个绑定该技能、默认「可执行命令」的会话。首页输入框加「对话」，把已写的话带进新会话。
- **导入和扩展安装用同一套扫描**：上传、本地目录、CLI（`agentctl skills import`）、Git 技能仓库安装都走 `capability.ScanFiles` + `InstallPolicy`，来源算「用户自选」（新 trust `user`）。安全 / 需注意直接导入不弹确认（上传后名称合法、不重名就自动导入）；高风险在预览顶部列出命中位置，勾选「我已看过，仍然导入」才放行（接口 409 `risk_confirm`，CLI 加 `--confirm-risk`）。导入时服务端按实际文件重新扫描。
- **自动分析和灰度默认关**：数据库默认本来就是 `off`，补了测试（新技能不分析、重新导入保留已有设置）；技能详情里的优化卡片收进「进阶」折叠区，开着的技能默认展开。
- **合并重复入口**：Skill 仓库只在「扩展 → 来源」（`#/skill-repositories` 自动跳转）；技能页签去掉「工作流」（侧栏已有）；会话页头去掉「优化技能」，保留「改技能」。
- 文档：两份 README 加「先跑通，再加限制」一节并重拍全部截图；`skills-workflows.md`、`task-cost-control.md`、`skill-repositories.md` 同步。
- 测试：capability `TestImportPolicyUserSource`；webui `TestSkillImportScan`、`TestRepositoryInstallScan`、`TestConvergedEntriesUI`、导入 UI 的低 / 高风险用例、导航一致性；app `TestOptimizeOffByDefault`。

**没做 / 留到后面**

- 「会话」侧栏入口保留，作为会话列表；没有把运行和会话合成一个页面。
- CI 真 bwrap e2e；`dangerouslyDisableSandbox` 的直接实测；运行 / 会话不记录推理强度；工作流运行不记录来自哪个任务；写入档工作流整次串行。

**心得**：入口收敛靠「删」比靠「加」难——每删一个按钮都要先确认另一条路能到同一个地方，导航一致性测试把这件事变成了可检查的清单。

### 2026-11-10：删掉的会话留下的文件夹不再永久占盘（BUG / 资源占用）

- **问题**：会话的临时工作目录和技能草稿都在 `<data>/chat-sessions/<id>/`（可执行命令档不选目录时，模型装的依赖、生成的文件全在这里）。`DeleteChatSession` 先删行再 `RemoveAll`，文件被占用（Windows、命令留下的后台进程）或中途强退时文件夹就留下了，而且没有任何清理会再看它；接口还会返回 500，可会话其实已经没了（界面报失败、刷新后又消失）。另外删除和「改技能」没有共用锁：草稿刚通过会话检查、删除正好删完目录，草稿就把无主文件夹重新写出来。
- **改法**：清理（自动每 6 小时、启动时、「立即清理」）把没有 `chat_sessions` 行的会话文件夹计入预览并删除；先列目录再读行，新建的会话先插行后建目录，不会被误判。删不掉照旧留着，下次重试，不算进日志 / 产物总量。删除会话时删不掉文件夹只记日志、返回成功。删除拿 `chatDraftMu`，草稿操作不会在删除之后重建目录。
- 测试（`chat_session_dir_retention_test.go`）：无主文件夹进预览、被删、活会话 / 非 id 名 / 普通文件保留、总量不虚增；文件夹删不掉时删除仍成功、下次清理删掉（unix 非 root）；删除等草稿锁、之后不能再开草稿也不会重建目录。三条在改前都失败。`go test ./...`、`go vet`、相关测试 `-race` 通过。

**心得**：「先删行再删文件」的地方，文件那一步失败就要有兜底的扫描，否则行一没，就再也没人知道这份文件属于谁。

**后续想法**：设置 › 数据的用量条还没算会话文件夹和 tidebot 自己的 Claude Code 转录（`claude-config/projects`），可以加一段「会话」；`chat-sessions/<id>/work` 在会话还在时一直保留，长期不用的会话可以考虑按 `LogDays` 清空临时目录（保留会话和草稿）。

### 2026-11-13：任务改文件时也占住目录，不再和会话 / 运行 / 工作流同时改同一个目录（BUG / 业务逻辑矛盾）

- **问题**：「一个目录同时只有一个会改文件的运行」在运行对话框、会话轮次、工作流里都做了（`lockEditDir`，被占 → 409「目录正被使用」），唯独任务没有。可修改 / 可执行命令档（以及没有 `run_mode` 的老任务，按可修改跑）的任务在用户自己的目录里运行时完全不看这把锁：定时任务可以和正在回答的会话、运行对话框里的可修改运行、写入档工作流同时改同一个目录，互相覆盖；「存为任务」之后这种组合最常见（会话和任务指向同一目录）。另外会话用的是保存时的路径做锁的键，经软链接或带结尾分隔符的路径和真实路径对不上。
- **改法**：
  - `runTaskTriggerOn`：非只读、且目录是用户选的（任务自己在 tidebot home 里的默认目录照旧不锁）时，在建运行行之前占住目录，键是真实路径（`editLockKey`：`EvalSymlinks` + `Abs`，与 `CheckRunDir` 同一套）。会话轮次也改用这个键。
  - 同一个任务的多次运行共享一把锁（`lockEditDirAs(dir, "task:<id>")` 计数），同任务能并行几个仍由它的重叠策略决定（排队中的定时运行旁边手动「立即运行」照旧能跑）；会话、运行对话框、工作流、别的任务都进不来。
  - 手动「立即运行」、任务运行页的「重新运行」被占时回 409 `problem: busy`（目录问题回 400 + problem），页面用和运行对话框同一句提示（`rn.ws_busy_tip` 等，中英文），不再弹英文原文。
  - 定时 / 重试 / 事件触发（`runWithPolicy`）遇到目录被占不算失败：不建运行行、不用重试次数、不记熔断，每 3 秒再看一次，空出来就跑；等待中 tidebot 退出或任务被暂停 / 删除就不跑。等待在拿运行槽位之前，不会和「先锁目录再等槽位」的会话 / 运行对话框互相卡死。
- 测试：`task_dir_lock_test.go`——三种写入档（含老任务）在目录被占时拒绝、没有运行行、经软链接和结尾分隔符的路径也认得出；只读任务照跑；结束后释放；定时运行等到空出来才跑、0 失败 0 熔断；等待中暂停则不跑；同任务共享、其它独占被拒。webui `TestTaskRunFolderBusyAnswer`（立即运行 / 重新运行 409 busy、缺目录 400 not_found、其它错误不变、前端接线和文案）。前两条在改前都失败。`go test ./...`、`go vet`、相关测试 `-race` 通过；1024×655 中英文实测提示正常。

**心得**：同一条规则散在几个入口时，新入口（会话、工作流）补上了，最老的入口（任务）反而漏了；锁的「键」也要统一成同一种规范化路径，否则每个入口各锁各的，等于没锁。加锁顺序要和已有入口一致（先目录、后槽位），等待放在拿槽位之前才不会死锁。

**后续想法**：
- 定时运行在等目录时界面上看不到（只有日志一行）；可以在任务详情 / 运行列表显示「等目录空出」。
- 任务自己的默认目录（tidebot home 里）仍不锁：从任务运行续聊的会话会锁它，但任务本身不看；要不要也纳入，需要先想清楚 overlap=parallel 的老任务。
- 任务的可修改运行仍不记录改了哪些文件（运行对话框才有「改动的文件」和撤销），10-31 的想法 2 还没做。

### 2026-11-13：会话一轮的记账写入遇到数据库忙时重试，不再「跑了但会话里看不到」或会话卡在「回答中」（BUG）

- **问题**：tidebot 只有一个数据库连接（`SetMaxOpenConns(1)`），一轮会话的三次记账写入都只试一次、3 s 超时、失败只记日志：①运行开始时写轮次行（`OnStart`），失败则这一轮照常运行、花钱、计入轮数，但会话里永远看不到（运行在 `OnStart` 之前就失败、只拿到 `r.RunID` 的情况也一样没有行）；②结束时把会话改回 `idle`，失败则会话一直是 `running`：之后每条消息都回「会话正忙」、也删不掉，只能重启 tidebot；③保存 Claude Code 会话 id，失败则下一轮接不上上下文、重新开会话。长的清理 / 导出占住连接超过 3 s 就会碰上。
- **改法**（`internal/app/chatsession.go`）：
  - 新增 `chatWrite`：失败后按 1 s 起、翻倍到 8 s 的间隔重试，最多 2 分钟（tidebot 退出时立即放弃，留给下次启动的恢复改回 `idle`）。所有传进去的写入都可重复执行。
  - 轮次行：`OnStart` 仍只试一次（不拖住运行启动），失败就在后台用 `chatWrite` 重试，这一轮在回答中就能出现；运行结束时没写成的再补一次。写入改成 `INSERT OR IGNORE`，后台和结束两路谁先写成都只有一行。
  - 结束：「改回 idle、计轮数、加花费」和「保存 Claude Code 会话 id」合成一条 `UPDATE`，整体走 `chatWrite`；少一次写入，也不会出现只保存了一半。
- 测试（`chatsession_write_test.go`，用 SQLite 触发器模拟「数据库忙」）：①运行进行中写轮次行一律失败 → 结束后会话里有这一轮、run id 和消息对得上，下一轮序号为 2；②结束时改回 idle 失败 → 会话保持 running，解除后自动变成 idle，Claude Code 会话 id 已保存，下一条消息能发；③`chatWrite` 失败两次后成功共调 3 次，一直失败时按时限放弃。①②在改前都失败（①轮次列表为空；②20 s 内一直是 running）。`go test ./...`、`go vet ./...`、`go test -race -count=3 -run TestChat ./internal/app` 通过。

| 场景（测试里模拟数据库忙） | 修复前 | 修复后 |
| --- | --- | --- |
| 开始时写不进轮次行，会话里能看到这一轮 | 0/1 | 1/1 |
| 结束时写不进，会话能回到可发送状态（不重启） | 否（一直「回答中」） | 是（忙过后自动恢复） |

**心得**：单连接的数据库上，「只试一次、失败记日志」的写入等于把偶发的忙变成永久的状态错误；记账写入要么可重试且幂等，要么有启动恢复兜底，两者最好都有。合并成一条语句也顺带去掉了「写了一半」的中间态。

**后续想法**：
- 运行表没有记录属于哪个会话；两分钟都写不进轮次行时（几乎不会），启动恢复也找不回这一轮，可以考虑给 `runs` 加 `session_id`（需要迁移）。
- 同样「只试一次」的写入还有：`recordAgentConfigChanges`（5 s）、任务运行的若干收尾写入，可按同一套 `chatWrite` 思路逐个排查。
- 仍未做：WebUI 单包去注释 / 压空白（发现 #5）；定时运行等目录时界面上看不到。

### 2026-11-13：一次运行的最终记账写不进，不再让之后所有运行都被拒到重启为止（BUG，不可用）

- **问题**：运行结束时把花费写进账本（`cost_ledger`）只试一次、3 s 超时。写不进（tidebot 只有一个数据库连接，长的清理 / 导出占住超过 3 s；磁盘满）就设置 `accountingFailure`，`admitRun` 从此对**所有**运行回「accounting unavailable」——运行对话框、会话每一轮、定时任务、工作流节点全部失败，而且这个标志只在内存里、没有任何地方会清掉，只能重启。没设任何预算（「先不设限」的默认）时也一样被拒，等于一次偶发的忙把整个应用变成不可用。
- **改法**（`internal/app/ledger_retry.go`）：写不进时把这条账（连同这次运行的预算占用 hold 和额度占用）留在内存里，后台按 1 s 起、翻倍到 8 s 重试（账本写入是按 run_id 的 upsert，重复写安全）；写成后释放 hold 和额度占用，没有待写的就重新放行。等待期间仍然拒绝新运行（不让没记账的花费绕过预算），hold 也一直算在预算里。退出时（`Close` / daemon 关闭）在数据库关闭前再试一次，并停止后台重试。
- 测试（`ledger_retry_test.go`，SQLite 触发器模拟账本写入「database is locked」）：①写不进时本次运行报错、之后的运行被拒；解除后自动放行、账本里有这次运行、下一次运行成功；②有全局预算时 hold 在写成之前一直在，写成后释放、无残留；③退出前最后一次写入成功、放行。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`-race -count=3` 通过。

| 场景（测试里模拟账本写入忙，随后恢复） | 修复前 | 修复后 |
| --- | --- | --- |
| 恢复后 10 s 内新运行能启动 | 0/5（一直拒到重启） | 恢复后约 10 ms 内放行 |
| 那次运行的花费进账本 | 0 行（丢失） | 1 行 |

**心得**：「失败就关门」的保护必须同时有「开门」的路径，否则偶发错误就变成永久故障；关门的条件也要和产品默认对齐——没设预算时不该因为账本暂时写不进而停摆，这里选择保留关门但让它自愈，而不是取消保护。

**后续想法**：
- 运行中途的花费更新（`OnUsage`，2 s）失败只记日志，最终写入会覆盖，问题不大；但 `runner` 里 `cost_bucket`、`skill_id/run_mode` 两条补写忽略错误，可以并进 `InsertRun` 一次写完。
- 被「accounting unavailable」拒掉的定时运行仍会计入重试 / 熔断，可以像「目录被占」一样当作暂时状态等一等。
- 账本挂起时界面没有提示（只有日志和运行错误），可在设置 › 用量显示「有 N 条花费待写入」。

### 2026-11-14：定时运行等目录 / 等记账时，之后的触发不再排队堆起来、空出后连跑 N 次；等记账不再记失败、不再把任务熔断暂停（BUG / 业务逻辑矛盾）

- **问题**：
  - 定时运行遇到目录被占（11-13 加的等待）时还没有运行行，调度器的重叠检查（`HasActiveRun` 查运行表）看不见它。于是之后每次触发都起一个新的 `runWithPolicy`，在任务的策略锁上排队；目录一空，它们一个接一个全跑一遍。重叠策略「跳过」的任务、每分钟一次，被会话占住目录 30 分钟，空出后就连跑约 30 次，次次花钱。
  - 运行结束时花费写不进账本（11-13 改成后台重试、几秒后自愈）期间，新运行回「accounting unavailable」。定时运行把它当成普通失败：`Classify` 归为 unknown、不重试、记一次熔断，连着 3 次就把任务以「unknown」暂停——一次数据库忙就让用户的定时任务停掉，要手动恢复。
- **改法**：
  - `admitRun` 的这个报错包上哨兵 `errAccountingPending`（文案不变）；`runWithPolicy` 把它和 `guard.ErrDirBusy` 一样当作「会自己消失」的原因（`waitsOut`）：不建运行行、不用重试次数、不记熔断，每 3 秒看一次，记账写成（或目录空出）就跑；等待中退出、任务被暂停 / 删除就不跑。等记账时只看内存标志，不反复走一遍编译提示词、挂技能。
  - 等待中给任务的策略锁标上 `waiting`（`markPolicyWaiting`）；非 parallel 任务这时的新触发在 `enterPolicyRun` 里直接丢弃（记日志），一次等待最后只跑一次。parallel 任务照旧每次触发各跑各的；没人在等时行为不变。
- 测试（`policy_wait_test.go`）：①记账待写入时定时运行等待、无运行行，写成后成功 1 次、0 失败、任务仍是 active；②「跳过」任务在目录被占 / 记账待写入期间触发 5 次，空出后只跑 1 次、0 熔断；③没人在等时两次触发照常跑两次。①②在改前都失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、相关测试 `-race -count=3` 通过。

| 场景（测试里模拟，「跳过」任务触发 5 次） | 修复前 | 修复后 |
| --- | --- | --- |
| 目录被占期间触发 5 次，空出后实际运行次数 | 5 | 1 |
| 记账待写入期间触发 5 次：运行次数 / 熔断计数 | 0 次 / 5（第 3 次起任务被暂停） | 1 次 / 0 |
| 记账待写入时触发 1 次 | 0 次运行、记 1 次失败 | 写成后运行 1 次、0 失败 |

**心得**：一旦让某种「等待」发生在运行行之前，所有靠运行表判断「有没有在跑」的地方（调度器的重叠策略）就失明了；等待本身也要被当成「占位」，否则一个保护（等目录）会造成另一个保护（跳过重叠）的失效。

**后续想法**：
- 等待中的定时运行在界面上仍看不到（只有日志）；可以在任务详情显示「等目录空出 / 等记账写入」。
- 被丢弃的触发只记日志；如果以后做「触发历史」，可以显示为「已合并到前一次」。
- 账本挂起时界面没有提示，仍可在设置 › 用量显示「有 N 条花费待写入」。

### 2026-11-14：运行的权限档、技能版本和花费类别随运行行一次写入，不再可能丢（BUG / 资源占用）

- **问题**：`runner.RunOnce` 先 `InsertRun` 写运行行，再用两条 `UPDATE` 补写 `cost_bucket` 和 `skill_id / skill_version_id / run_mode`，错误一律丢掉（`_, _ =`）。补写失败（数据库忙、退出时 context 已取消、另一个进程占着写锁）时运行照常跑完，但行里 `run_mode` 是空的：运行页不再显示「改动的文件」也不能撤销（`run_mode IN ('edit','exec')` 才算）、运行对话框「上次用的目录 / 权限」和最近目录跳过它、从这次运行「继续对话」按老任务的「可修改」建会话、「存为任务」拿不到这次用的技能版本、花费类别显示成 production。另外每次运行多两次写事务，单连接上还会和别的写入多排两次队。（11-13 那轮的后续想法。）
- **改法**：`db.Run` 加 `CostBucket`、`SkillID`、`SkillVersionID`、`RunMode`，`InsertRun` 一条语句写入（`cost_bucket` 空时仍是 `production`），runner 删掉两条补写。行一出现（排队中）就是完整的；插入失败照旧让运行失败，不会出现「跑了但没记全」。
- 测试（`runner/runrow_test.go`）：用触发器让之后对这几列的任何 UPDATE 失败（模拟忙），`OnStart` 时和结束后行里都是 `assist / skl_a / ver_a / exec`；都不设时是默认值。改前失败（`run_mode` 为空、bucket 为 production）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。
- 数字（本机 Linux amd64，8 核，文件数据库 WAL，`TIDEBOT_PERF=1 go test -run TestRunRowInsertPerf ./internal/runner`，每轮 2000 次，5 轮）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 每次运行建行的写语句 / 写事务 | 3 | 1 |
| 每次运行建行耗时 | 148–187 µs | 99–123 µs |

**心得**：「先插后补」的写法只要补的那步不检查错误，就会在偶发的忙或退出时留下半条记录；能一次写进去的字段就不要分两次写——既省事务，又没有中间态。

**后续想法**：
- 仍有几处只试一次、丢掉错误的写入：`recordAgentConfigChanges`（5 s，通知照发，但运行详情里看不到改了哪些文件）、`system.go` 的 `run_flags`（claude 版本）、`tasksvc/service.go:459`；可以按影响逐个改成并进主写入或 `chatWrite` 式重试。
- `cost_policy.go` 在准入时另写一次 `effective_cost_policy_json`（检查错误），也可以考虑并进建行，但它在 runner 之外算出，要先理清顺序。

### 2026-11-14：会话的目录被移走或换成敏感目录的链接时，不再悄悄换到临时目录里跑，也不再进 ~/.ssh（BUG / 安全）

- **问题**：从「在用户目录里跑的运行」继续对话的会话，建会话时用 `CheckRunDir` 查过一次目录，之后每一轮只 `os.Stat`：目录被移走 / 删掉 / 外接盘没挂上时，这一轮**悄悄换到会话自己的临时目录**（`chat-sessions/<id>/work`）里跑，不锁目录、照常花钱，模型说「改好了」但用户的项目里什么都没变，会话页上仍显示原来的目录；目录被换成指向 `~/.ssh` 等敏感目录的链接时，`Stat` 跟着链接通过，可修改 / 可执行命令档的这一轮就以 `~/.ssh` 为工作目录运行（实测改前：错误为 nil，运行行的目录是那个链接）。运行对话框和任务在每次运行时都会重查目录，会话是唯一的漏洞。
- **改法**（`chatTurnDir`）：用户的目录每一轮都用 `CheckRunDir` 重查（与运行对话框、任务同一套，链接解析成真实路径再判断），有问题就拒绝这一轮：`*guard.DirError`，会话回到可发送、不建运行行、不碰临时目录；目录放回后照常在真实路径里跑（锁的键也是真实路径）。tidebot 自己的目录（任务的默认目录、数据目录里的临时目录）保持原样：在就用，没了就用会话的临时目录。接口回 400 `code: dir` + `problem`（与运行对话框的目录问题码一致），前端 `rcErrText` 显示 `rc.err_dir`，原因复用运行对话框的 `rn.ws_<problem>_tip`（中英文），输入框里的消息保留。
- 测试：`app/chat_turn_dir_test.go`——目录移走 → `not_found`、换成指向 `~/.ssh` 的链接 → `sensitive`，两次都不建运行行、会话仍是 idle、不建临时目录；放回后这一轮在真实路径里跑；tidebot 自己的目录（空、任务目录没了、数据目录里的）照旧用临时目录，任务目录在就用它。改前第一条失败（`got <nil>`）。webui：`TestChatSessionAPI` 加 400 `dir` / `not_found`；`TestRunChatUI` 检查新码有中英文、`rcErrText` 用对应原因、未知问题退回「不存在」。`go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3 -run 'TestChatTurn|TestChatSession'` 通过；1024×655 中英文实测提示正常。截图：`/workspace/tidebot-shots/2026-11-14-chat-folder-gone-{zh-CN,en}-1024x655.png`。

**心得**：「建的时候查过」不等于「用的时候还成立」；目录这类外部状态要在每次使用时重查，而且失败时宁可拒绝也不要换个地方继续——悄悄降级比报错更难被发现。

**后续想法**：
- 会话页可以在目录不可用时直接在输入框下方的目录标签上标红（打开会话时查一次），不用等发送才知道。
- 「存为任务」从这样的会话预填目录时也可以先查一次，避免存出一个跑不了的任务。
- 工作流节点的目录在保存时查过，运行时是否每次重查也值得核对一遍。

### 2026-11-14（续）：会话一轮结束时先放开目录、删掉技能暂存，再把会话改回可发送（BUG，偶发「目录正被使用」）

- **问题**：上一条推上去后 CI（ubuntu / Go 1.27）的 `TestChatSessionBindings` 失败：「stage left behind」。原因是一轮结束时先 `release`（会话改回 idle），技能暂存的删除、会话工具令牌、目录锁都在之后的 `defer` 里才放。页面一看到 idle 就能发下一条：可修改 / 可执行命令档的会话这时会被自己上一轮还没放开的锁拒掉（409 `dir_busy`，「这个目录正有另一个会改文件的运行」），上一轮的技能暂存也还在。
- **改法**：这三样收进一个 `sync.Once` 的 `free()`，在 `release` 之前调用（`defer` 仍兜底）。
- 测试：`TestChatTurnFreesBeforeIdle`（测试钩子 `chatBeforeIdle` 在改回 idle 的前一刻检查）：目录锁已空、暂存目录为空。按改前的顺序必定失败（`folder free false, stage entries 1`）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`-race -count=3 -run TestChat ./internal/app` 通过。

**心得**：「对外宣布完成」的那一步要放在所有收尾之后；用 `defer` 收尾时，任何在函数体末尾的状态写入都早于它们。

### 2026-11-14：建任务 / 改任务 / 回滚 / 复制任务不再只写进一半（BUG / 业务逻辑矛盾）

- **问题**：任务的定义在版本表里，`tasks` 行另存一份 `prompt / workspace_dir / timeout_minutes`（列表、表单、运行在定义没写目录时都回落到它）。这几处都是分开写的，中途一次写入失败（数据库忙超过 5 s、磁盘满）就留下半条：
  - **建任务 / 复制任务**：先插 `tasks` 行，再提交第一个版本。版本没写进去时任务行留着：列表里有、带 cron 的照样被调度（没有定义，按老任务的「可修改」跑），但打开、编辑都回「找不到任务」。复制时预算复制失败也一样留下没有版本的副本。
  - **保存**：版本已经成为当前版本，同步 `tasks` 行失败 → 接口报错，但改动其实已生效；用户按原来的版本号再保存，被当成冲突拒绝（409）。
  - **回滚**：指针移动后同步 `tasks` 行的错误被直接丢掉：回到「用任务默认目录」的版本时，行里还是新版本的目录，运行、试运行、「打开目录」都去那个目录。
  - 版本服务的 `Commit` 本身是三次独立写入（插版本、记日志、移指针），并发提交同一对象会读到同一个下一版本号，第二个直接因唯一约束失败。
- **改法**：
  - `version.Commit` 改成一个事务：先拿写锁，再读当前指针 / 下一版本号、插版本、记日志、移指针；新增 `CommitInput.Then`，在同一事务里执行调用方自己的写入（内容与当前相同时也执行），出错整体回滚。`MovePointer` 新增 `MovePointerThen`。
  - `tasksvc`：建任务把插行放进第一个版本的事务；复制任务把插行和复制预算（`copyCostPolicy`，持有预算锁）放进去；保存和回滚把同步 `tasks` 行放进去（回滚的版本内容解析失败也报错，不再只移指针）。
- 测试（`tasksvc/atomic_save_test.go`，SQLite 触发器模拟写入失败）：建任务时指针写不进 → 0 个任务行、0 个版本；保存时同步行失败 → 版本、行都不变，恢复后按原版本号再保存成功（不是冲突）；回滚时同步行失败 → 指针不动，恢复后行和版本一致；复制时预算复制失败 → 没有副本；8 个并发提交得到 8 个不同版本号。五条在改前都失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（tasksvc / version / skillstore）通过。
- 数字（本机 Linux amd64，8 核，文件数据库 WAL，`TIDEBOT_PERF=1 go test -run TestCommitPerf -v ./internal/version`，每轮 2000 次，5 轮）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 一次新版本提交的写事务 | 3 | 1 |
| 一次新版本提交耗时 | 253–272 µs | 217–231 µs |
| 写入中途失败后留下的半条记录（上面 4 个场景） | 4/4 | 0/4 |
| 8 个并发提交同一对象，失败数 | ≥1（唯一约束） | 0 |

**心得**：一份数据存两处（版本 + 行里的副本）时，两处必须在同一个事务里改；「先写主的、副本失败就算了」比整体失败更糟——用户看到报错，数据却已经变了，重试还被当成冲突。读后写（下一版本号）也要先拿写锁再读。

**后续想法**：
- 技能组合保存（`skillstore/sets.go`：先插 `skill_sets` 行、再提交版本、失败再删行，之后单独改名）和推广提议（`optimize.Promote`：移 current 和清 canary 是两次，后一次丢错误）也可以改用 `Then` / `MovePointerThen`。
- 恢复备份时只改了 `tasks.workspace_dir`，版本里的目录没改（运行优先用版本里的），换机恢复后在 tidebot 数据目录里的任务目录会对不上；前缀匹配也没检查路径分隔符。
- 运行 / 会话不记录推理强度、工作流运行不记录来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-14（续）：技能版本和它的文件清单一起写入，不再出现「当前版本是空技能」（BUG，数据丢失）

- **问题**：`skillstore.CommitFiles`（导入、编辑、会话「采用」、Git 安装都走它）先提交版本（导入 / 编辑时直接成为当前版本），再逐条插 `version_files`，错误一律丢掉。插不进时版本照样成为当前版本，但没有文件：之后的运行、会话挂上的是空技能，内容表面上在（版本内容里有清单），实际取不出文件。
- **改法**：文件清单的插入放进上一条的 `CommitInput.Then`，和版本同一事务，失败整体回滚、报错；内容与已有版本相同时也会执行，顺带补上以前半写的版本缺的文件。
- 测试：`skillstore/commit_files_atomic_test.go`——文件清单写不进时提交报错、当前版本不变、没有多出版本；恢复后再提交，新版本能取出文件。改前失败（提交返回成功）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。

### 2026-11-14（续）：CI race 偶发失败 `TestDrainRefusesNewAndQueuedRuns`（测试时序）

- 上一条推上去后 CI race 任务失败：`runs=2 never-started=2`。测试只等到第一个运行被计入 `Active()` 就排第二个、立刻 Drain；`Active()` 在拿到槽位之前就计数，race 下 CI 机器慢，Drain 落在第一个运行写 `started_at` 之前，两个都按「未开始」收尾。产品行为正确（退出时没开始的就记未开始）。
- 改法：测试先等第一个运行行有 `started_at` 再排第二个。`go test -race -count=5 -run TestDrain ./internal/runner` 通过。

### 2026-11-14（续）：换机恢复备份后，存下的路径不再对不上新位置（BUG / 多平台）

- **问题**（11-14 那轮的后续想法）：`agentd restore` 把备份里旧 home 下的路径改到新 home，用的是 SQL `substr(col, 1, len(old)) = old`：
  - `len(old)` 是 Go 的字节数，SQLite 的 `substr` 按字符数算：home 路径里有中文（`/Users/张三/.tidebot`、`C:\Users\张三\.tidebot`）时**一条都改不到**，恢复后任务默认目录、运行目录全指向旧机器。
  - 前缀不看路径分隔符：`~/.tidebot-old/proj` 也会被改成 `<新 home>-old/proj`。
  - 漏了几列：`chat_sessions.workspace_dir`（从任务运行续聊的会话，目录是旧 home 里的任务目录，恢复后不在新 home 里，按用户目录重查 → 每一轮都被拒「目录不存在」）、`capability_dependency_preferences.path`；自定义数据目录（不在 `<home>/data`）恢复到 `<home>/data` 后，里面的路径（运行临时目录、会话目录）也没改。
  - Windows 备份恢复到 macOS / Linux（或反过来）时，剩下的部分仍是对方的分隔符。
- **改法**（`internal/app/backup_paths.go`）：备份清单多记 `data_dir`（旧备份没有就只按 home 改）；恢复时在一个事务里逐列读出、在 Go 里匹配：整段路径元素对齐（`.tidebot-old` 不算在 `.tidebot` 里）、按字节比较（Windows 备份不分大小写）、最长的旧目录优先（数据目录在 home 里也对），剩下的部分按本机分隔符重新拼。覆盖 tasks / runs / chat_sessions / plugin_versions / backups / capability_dependency_preferences。
- 测试（`backup_paths_test.go`）：`TestRemapPath` 11 种路径（中文 home、同前缀兄弟目录、结尾分隔符、Windows 备份含大小写不同、Unix 名字里的反斜杠、独立数据目录取最长匹配）；`TestRestoreRemapsPathsFromAnotherMachine` 手工造一份「另一台机器」的备份（中文 home + 外接盘数据目录）恢复后逐列检查，改前 5 列都没改（失败）。不依赖 mock claude，Windows CI 上也跑。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、相关测试 `-race` 通过。
- 数字（本机 Linux amd64，10 万条运行、一半在旧 home 里，3 次）：改前一条 UPDATE 91–100 ms；改后逐行匹配 227–260 ms。只在离线的 `agentd restore` 里跑一次，可以接受。

**心得**：SQL 里的字符串函数和 Go 的 `len` 单位不同（字符 / 字节），混用只在非 ASCII 数据上出错，而测试数据通常全是 ASCII；路径前缀匹配一定要对齐到分隔符。

**后续想法**：
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 运行详情里 JSON 字段（如能力包锁文件、`effective_cost_policy_json`）里可能也有旧路径，未逐一核对。
- 运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-14（续）：会话「采用」不再悄悄盖掉技能在别处的新版本；推广 / 丢弃提议一次写完（业务逻辑矛盾 / BUG）

- **问题**：
  - 会话草稿从技能的 v1 开始，保存成 v2 待采用；这期间技能在别处变成了 v3（另一个会话采用了、技能页重新导入 / 编辑、或者会话本来就是从锁定旧版本的运行续聊的）。点「采用 v2」照样把当前版本移到 v2，v3 的改动就从当前版本里消失了（只在历史里）；确认框只写「采用后成为当前版本」，「当前是 v3」只藏在草稿条的提示里。技能页自己的依赖清单编辑、Git 来源「应用新版本」都已经按「期望的当前版本」做乐观检查，会话采用是唯一不查的入口。
  - `optimize.Promote` 是三次独立写入：移 current、清 canary（错误丢掉）、改提议状态（错误丢掉）。后两步失败时版本已成为当前，提议仍是「待采用 / 灰度中」，canary 指针还在分流；`Discard` 清 canary 失败却照样标成「已丢弃」，被丢弃的候选版本继续接运行，而界面上已经没有按钮能再停它；自动撤回同样。两个标签页同时点也能把同一提议推广两次。
- **改法**：
  - `version.MovePointerChecked`：拿写锁后先用指针当前所在的版本跑 `check`，不通过就什么都不改；`version.MovePointerTx` 让同一事务里再移另一个指针。
  - `optimize.PromoteOver(pid, over...)`：只有当前版本是 `over` 之一（或已经是这个提议的版本）才推广，否则 `ErrStale`；事务里重读提议状态，移 current、清 canary、标 promoted 一起提交。`Discard` / 自动撤回 / `StartCanary` 同样「指针 + 状态」一个事务；拒绝待定提议不再碰别的提议正在跑的 canary。`Promote` 不带检查，技能页 进阶 里的老入口行为不变。
  - 会话采用：`AdoptChatDraft(sid, expectCurrent)` 只替换草稿起点或页面展示给用户的当前版本；接口 `POST …/draft/adopt` 收 `expect_current`，不符回 409 `draft_stale`。草稿视图多给 `current_version_id`。
  - 页面：当前版本不是草稿起点（也不是本会话存的版本）时，草稿条在状态后加一个黄色提示图标（悬停说明「技能已在别处更新到 v3」），确认框多一行「采用会替换掉 v3，它的改动不会合进来」并用危险色按钮，确认后带上 `expect_current`；收到 `draft_stale`（点之前又变了）提示并刷新草稿条，再点会说明要替换哪个版本。中英文。
- 测试：`optimize/promote_atomic_test.go`——状态写入失败时推广不移 current、不清 canary，恢复后一次完成且不能推广两次；丢弃 canary 失败时指针和状态都不变；拒绝待定提议不动正在跑的 canary；`PromoteOver` 遇到别处的新版本拒绝且不改任何东西。`app/chatdraft_stale_test.go`——v1 起的草稿存成 v2，技能被导入成 v3：不带期望时拒绝、当前仍是 v3、提议仍待采用；页面看到 v3 但点之前来了 v4 也拒绝；带上 v4 才采用。webui：`expect_current` 透传、`draft_stale` 码，`draftStale()` 在 node 下 6 种情况。前两组与会话那条在改前都失败（推广 / 丢弃返回成功、采用返回 nil）。`go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（optimize / version）通过。演示实例实测：不带期望 409 `draft_stale`，带上页面给的版本 200。截图：`/workspace/tidebot-shots/2026-11-14-draft-stale-{bar,adopt}-{zh-CN,en}-1024x655.png`。

| 场景（测试里模拟） | 修复前 | 修复后 |
| --- | --- | --- |
| 草稿从 v1 起、技能已是 v3，直接点采用 | 盖掉 v3，无提示 | 确认框说明要替换 v3；没看到就拒绝（409） |
| 推广时改状态失败 | current 已移、提议仍待定、canary 仍分流 | 都不变，报错 |
| 丢弃 canary 时清指针失败 | 标成已丢弃、候选版本继续接运行 | 都不变，报错 |

**心得**：同一个「把当前版本换成 X」的动作，几个入口里有的带乐观检查、有的不带，不带的那个就会悄悄盖掉别人的改动；指针移动和它的业务状态（提议状态、canary）必须同一事务，「状态写不进就算了」会造成界面和实际行为相反。

**后续想法**：
- 技能页 进阶 的 AI 优化提议（`skills.promote`）还用不带检查的 `Promote`：提议可以记下生成时的当前版本（`skill_proposals` 加列），推广时同样用 `PromoteOver`。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-15：技能组合保存不再只写进一半（BUG / 业务逻辑矛盾）

- **问题**（11-14 建任务那轮的后续想法）：技能组合和任务一样，定义在版本表里，`skill_sets` 行另存一份名称和 `updated_at`（列表按它排序）。保存是分开写的，中途一次写入失败就留下半条：
  - **新建**：先插 `skill_sets` 行，再提交第一个版本；版本没写进去时用删除行来补救，删除也失败（数据库忙、进程退出）就留下没有当前版本的组合。`ListSets` 会对每一个 id 再 `GetSet`，其中一条打不开就让整个列表失败，技能组合页什么都看不到。
  - **改名 / 改成员**：版本已经成为当前版本，再单独改行里的名称；改名失败时接口报错，但改动其实已生效。用户按原来的版本号再保存，被当成冲突拒绝。
- **改法**：新建把插行、保存把改名，都放进已有的 `CommitInput.Then`，和版本同一事务，失败整体回滚。不再先插再删。
- 测试（`skillstore/sets_atomic_test.go`，SQLite 触发器模拟写入失败）：新建时指针写不进且删除也失败 → 0 个组合行、0 个版本，列表仍可用；恢复后再建成功。保存时改名失败 → 版本和名称都不变，恢复后按原版本号再保存成功（不是冲突）。两条在改前都失败（留下 1 行组合；版本已变成新名称）。`go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（SaveSet / SkillSet / 导入）通过。核对工作流目录：运行时 `prepareWorkflow` 已用 `CheckRunDir` 重查共享目录，节点没有自己的目录，不是漏洞。

| 场景（测试里模拟） | 修复前 | 修复后 |
| --- | --- | --- |
| 新建时版本写不进、补救删除也失败 | 留下打不开的组合，列表全挂 | 0 行、0 个版本，列表可用 |
| 改名时同步行失败 | 版本已换，再保存报冲突 | 都不变，按原版本号再保存成功 |

**心得**：和任务那轮一样，一份数据存两处时必须同一事务改；「先写主的、失败再删」在删除也失败时比整体回滚更糟——半条记录还会把整个列表拖垮。

**后续想法**：
- 技能页 进阶 的 AI 优化提议（`skills.promote`）还用不带检查的 `Promote`：提议可以记下生成时的当前版本（`skill_proposals` 加列），推广时同样用 `PromoteOver`。三方合并 SKILL.md 仍不做。
- 仍有几处只试一次、丢掉错误的写入：`recordAgentConfigChanges`（5 s，通知照发，但运行详情里看不到改了哪些文件）、`system.go` 的 `run_flags`（claude 版本）、`tasksvc/service.go` 里约 459 行；可以按影响逐个改成并进主写入或 `chatWrite` 式重试。
- 运行详情里 JSON 字段（如能力包锁文件、`effective_cost_policy_json`）里可能也有旧路径，恢复备份时未逐一核对。
- 设置 › 数据的用量条还没算会话文件夹和 tidebot 自己的 Claude Code 转录（`claude-config/projects`）；WebUI 单包仍带注释和空白（构建时压缩）。
- 运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-15：技能页转正不再悄悄盖掉别处更新的当前版本（BUG / 业务逻辑矛盾）

- **问题**（11-14 会话采用那轮的后续想法）：会话「采用」草稿已经按「期望的当前版本」做乐观检查，技能页自己的依赖清单编辑、Git 来源「应用新版本」也是；技能页 进阶 的 AI 优化提议（`skills.promote`）还走不带检查的 `Promote`。提议针对 v1 生成之后，技能在别处变成了 v3（另一个会话采用了、技能页重新导入 / 编辑、回滚），点「转正」照样把当前版本移到提议上，v3 的改动就从当前版本里消失了（只在历史里）；确认框只写「当前指针会移到这个版本」，不说明要替换的是哪个版本。
- **改法**：
  - `skill_proposals` 增加 `base_version_id`（迁移 046）；`Propose` 记下当时的当前版本。已有行按提议版本的 `parent_version_id` 回填（Commit 当时把它设成了 current）。
  - `Promote` 带上记下的 base 再调 `PromoteOver`：当前仍是 base、或已经是这个提议的版本、或调用方传入并确认要替换的版本，才转正，否则 `ErrStale`、什么都不改。会话采用仍直接走 `PromoteOver`（草稿起点可能是锁定的旧版本，和提议记下的「生成时的当前」不是一回事），行为不变。没有 base 的老提议（回填不到）保持原来的兼容：不传入期望就不检查。
  - 技能页确认框在当前已变时说明要替换的版本（并从危险样式），把页面看到的当前版本作为 `expect_current` 送回；未确认或送回的版本又变了，接口 409 `proposal_stale`，页面刷新后再点会先说明。
- 测试：`optimize/promote_atomic_test.go`——提议记下 base；当前被别处改掉后 `Promote` 拒绝且不改任何东西，传入新的当前才转正；base 为空的老提议仍能不带检查转正。`db/skill_proposal_base_test.go`——旧库回填 parent，没有 parent 的保持空。`app/promote_stale_test.go`——`skills.promote` 不带期望 返回 `ErrProposalStale`、当前仍是新版本；带上页面给的版本才转正。webui：`handleExt` 把该错误写成 409 `proposal_stale`；`promoteStale()` 在 node 下 6 种情况；文案中英文都在。前一组与 RPC 在改前都失败（`Promote` / 不带期望的 RPC 会盖掉新的当前版本）。`go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（Promote / 迁移 / RPC / UI）通过。演示实例实测：不带期望 409 `proposal_stale`，带上页面给的版本才转正。截图：`/workspace/tidebot-shots/2026-11-15-promote-stale-{zh-CN,en}-1024x655.png`。
- 三方合并 SKILL.md 仍不做。

**心得**：和会话采用那轮一样，改当前版本的入口必须说清楚要换掉哪一个，并且用记下的起点做检查；「生成时的当前」和「草稿从哪一版开始」不是同一个概念，会话采用不能改用提议上记下的 base。

**后续想法**：
- 仍有几处只试一次、丢掉错误的写入：`recordAgentConfigChanges`（5 s，通知照发，但运行详情里看不到改了哪些文件）、`system.go` 的 `run_flags`（claude 版本）、`tasksvc/service.go` 里约 459 行；可以按影响逐个改成并进主写入或 `chatWrite` 式重试。
- 运行详情里 JSON 字段（如能力包锁文件、`effective_cost_policy_json`）里可能也有旧路径，恢复备份时未逐一核对。
- 设置 › 数据的用量条还没算会话文件夹和 tidebot 自己的 Claude Code 转录（`claude-config/projects`）；WebUI 单包仍带注释和空白（构建时压缩）。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-15：运行结束时改动的文件、agent 配置和 Claude 版本不再只试一次就丢掉（BUG / 业务逻辑矛盾）

- **问题**（11-14 / 11-15 那轮的后续想法）：运行收尾有几处写入只试一次、失败就丢掉错误。数据库忙（单连接被清理或导出占着）或调用方的 context 已取消（用户停止、退出）时，通知或运行结束照常发生，页面上却没有对应记录：
  - `recordAgentConfigChanges`：命令运行改了 agent 配置时，5 秒超时内更新 `runs.agent_config_changes`、写 `operation_log`，两条还不是同一事务；失败只打日志，紧急通知仍发出。点进运行详情看不到改了哪些文件。
  - `runchanges.afterExit`：同样 5 秒试一次就丢，运行页没有改动的文件、也不能撤销。这段本来就要在运行标成结束之前写完，好让页面结束时能看到。
  - `recordRunMeta`：把这次用的 Claude Code 版本写入 `run_flags`，错误直接 `_, _ =` 丢掉，而且还用调用方可能已经取消的 context（账本那次已经改成 `WithoutCancel`，这里漏了）。用户停止或退出时版本一定写不进。
  - `tasksvc/service.go` 约 459 行（回滚后同步任务行）已在 11-14 `9ef6384` 并进主事务，这轮不再改。
- **改法**：抽出与会话 `chatWrite` 同一套节奏的 `retryWrite`（一次 3 秒、间隔从 1 秒倍增、最多约 2 分钟，退出中停止）。改动的文件仍在 AfterExit 里同步重试，运行标成结束时页面能看到；agent 配置的行和操作日志同一事务，通知改到写成功之后才发，放弃则不通知；Claude 版本不再用调用方的 context，upsert 可重复。`chatWrite` 改为调用同一辅助函数。
- 测试（SQLite 触发器模拟写入失败；改前都会失败）：
  - `app/runmeta_retry_test.go`——`recordRunMeta` 在已取消的 context 且第一次写入被锁时仍写进版本；`recordAgentConfigChanges` 解锁前不通知、行仍空，解锁后行、操作日志和通知都在，放弃则三者都没有；同一运行再记一次不会多出操作日志。
  - `app/runchanges_test.go`——编辑运行改了文件，保存被锁时运行仍是 running、还没有 `file_changes`，解锁后结束且列表完整。
  - 已有的会话 `chatWrite` 测试改用共用的重试间隔变量，行为不变。
- `go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（app 包：本次用例及已有会话 chatWrite / 命令运行检查）通过。

| 场景（测试里模拟） | 修复前 | 修复后 |
| --- | --- | --- |
| 命令运行改了 agent 配置，第一次写入被锁 | 通知已发，运行详情没有文件列表 | 解锁后才通知，详情有列表；放弃则不通知 |
| 编辑运行改了文件，保存被锁 | 运行已结束，没有文件列表，不能撤销 | 先保持 running，解锁后列表完整 |
| 用户停止运行后记 Claude 版本 | context 已取消，版本丢了 | 仍写入 `run_flags` |

**心得**：运行结束前后的补写和主记录不是同一事务，但页面把它们当成已经在的数据（详情里的文件、通知点进去、撤销）。只试一次再发通知，等于先告诉用户一个还没写进去的事实。调用方已取消的 context 尤其不能拿来做这种补写——停止和退出时最容易丢。

**后续想法**：
- 运行详情里 JSON 字段（如能力包锁文件、`effective_cost_policy_json`）里可能也有旧路径，恢复备份时未逐一核对。
- 设置 › 数据的用量条还没算会话文件夹和 tidebot 自己的 Claude Code 转录（`claude-config/projects`）；WebUI 单包仍带注释和空白（构建时压缩）。
- 撤销改动把文件夹改完后，给运行行打「已撤销」仍只试 5 秒，不过失败会返回给界面，用户可以再点一次。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-15（续）：设置 › 数据用量条计入会话文件夹和转录（资源占用 / 可见性）

- **问题**（11-15 那轮的后续想法）：设置 › 数据的用量条只算运行日志、产物、数据库和备份。会话文件夹（`<data>/chat-sessions/<id>`，含工作目录和技能草稿）和 tidebot 自己的 Claude Code 转录（`<data>/claude-config/projects`，含 sidecar）不在条上，也不进 `total_bytes`。清理预览其实已经包含已删除会话留下的文件夹和闲置 / 孤儿转录，但总量看起来偏小，目录在涨时不容易发现。总容量上限本来就只约束日志和产物，这轮不改。
- **改法**：`StorageUsage` 增加 `sessions` 一段，把会话目录（含子目录和顶层散落文件）和 `chatTranscriptFiles()` 的转录算进去，总数随之加上。界面图例多一项「会话」，悬停说明文件夹数和转录数；总量说明和清理确认框补上这两类，避免预览含它们、文案却只写日志和产物。条的颜色用已有的 `--hue-teal`，三套主题都可用。清理规则、总容量上限不变。
- 测试：`app/storage_test.go`——固定大小的夹具：仍在的会话 16 KiB、已删除留下的文件夹 64 KiB、转录 40 KiB + sidecar 20 KiB、运行日志 100 B；`parts.sessions` 正好 140 KiB（2 个文件夹、1 份转录），`total_bytes` 比不算会话时多出同样的 140 KiB；清理预览仍含那 64 KiB 孤儿文件夹。webui：`ST_PARTS` 含 sessions，中英文 `st.p_sessions` / `st.sessions_tip` / `st.where` / `st.clean_confirm` 都提到会话和转录，样式有 `.s-sessions`。`go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（Storage / 会话目录 / 转录清理）通过。
- 数字（夹具，精确值）：不算会话 1,746,796 B，算上后 1,890,156 B，少算的正好是 140 KiB（143,360 B）。演示实例里放了 3.0 MiB 会话目录 + 1.2 MiB 转录 + 200 KiB 日志：条上「会话 4.2 MB」，总共 6.1 MB；不算会话时大约只有 1.9 MB。截图：`/workspace/tidebot-shots/2026-11-15-storage-sessions-{zh-CN,en}-1024x655.png`。

**心得**：用量条如果只统计「原来就有的那几类」，后来加上的会话和转录会成为看不见的占用；清理已经会删它们，条上却没有，用户会以为空间还很多。预览数字和确认文案也必须说同一件事。

**后续想法**：
- 运行详情里 JSON 字段（如能力包锁文件、`effective_cost_policy_json`）里可能也有旧路径，恢复备份时未逐一核对。
- 撤销改动把文件夹改完后，给运行行打「已撤销」仍只试 5 秒，不过失败会返回给界面，用户可以再点一次。
- `chat-sessions/<id>/work` 在会话还在时一直保留，长期不用的会话可以考虑按 `LogDays` 清空临时目录（保留会话和草稿）。
- WebUI 单包仍带注释和空白（构建时压缩）。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-16：换机恢复备份时改写 JSON 里的旧路径（BUG）

- **问题**（11-15 用量条那轮的后续想法 / 11-14 路径改写那轮留下的）：恢复备份只改写了若干路径列（任务 / 运行 / 会话目录、插件安装目录、备份文件、依赖偏好）。运行详情和能力包锁文件等 JSON 里的绝对路径还是旧机器上的：
  - `capability_versions.lock_json` 的 `Resolved.Directory` / `Resolved.Path`、`DependencyPreferences.*.Path` 仍指向旧数据目录。托管工具目录其实已经随备份解压到新 `data/`，但锁文件还指着旧路径：存储清理会把它们当成「不在托管目录里」，卸载也可能对不上；运行能力包会去旧机器路径找可执行文件。
  - `capability_proposals.payload_json` 里嵌着同一份锁。
  - `runs.agent_config_changes` 里改过的文件路径（默认工作区在 tidebot home 下时）。
  - `trigger_bindings.config_json` 的文件监视路径若在 home 下。
  - `effective_cost_policy_json` 核对后目前没有路径字段，但仍纳入同一套遍历，以免以后加字段再漏。
  - `capability_versions` 有「不可变」触发器，且 `lock_sha256` 是整份 `lock_json` 的哈希；只改 JSON 不改哈希的话，存储清理和卸载会直接拒绝（integrity mismatch）。
- **改法**：同一事务里遍历这些 JSON 列，对其中会被 `remapPath` 改写的字符串做同样的路径改写（只改旧 home / 数据目录下的绝对路径，用户自己的目录、系统路径、相对路径、仅共享前缀的目录不动）。改写 `lock_json` 时临时去掉不可变触发器，同步更新 `lock_sha256`，改完再装回触发器。版本内容（`versions.content_json`、工作流定义、插件清单）按哈希去重，仍然不改。JSON 里的数字用 `UseNumber` 原样写出，避免大整数丢精度。没有路径被改时保留原始字节。
- 测试：`TestRemapJSON`——托管路径改到新目录，系统路径 / 相对路径 / 同前缀目录不动，没有路径的花费策略和非法 JSON 不改字节，Windows 路径可改写，旁边的大整数保持精确。`TestRestoreRemapsPathsFromAnotherMachine` 补上上述 JSON 列：恢复后锁文件的托管路径可被 `capabilityManagedReference` 接受，`lock_sha256` 与新 JSON 一致，不可变触发器仍在；提议载荷、agent 配置变更、文件监视路径已改写；花费策略 JSON 和用户自己的目录不变。改前这些 JSON 断言会失败。`go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（路径改写用例）通过。

| 场景（测试里模拟） | 修复前 | 修复后 |
| --- | --- | --- |
| 锁文件里托管工具路径指向旧数据目录 | 仍是旧路径，存储清理 / 运行对不上新目录 | 改到新 `data/`，完整性哈希同步更新 |
| 运行详情里默认工作区下的配置变更路径 | 仍是旧 home | 改到新 home；`~/.claude` 和用户自己的目录不动 |
| 花费策略 JSON（没有路径） | （未改） | 字节不变 |

**心得**：路径不只存在单独的列里，JSON 快照同样会被运行时当绝对路径用；改这种带完整性哈希的「不可变」行，必须在同一事务里改哈希并暂时放开触发器，否则不是改不进去，就是改完立刻被清理 / 卸载当成损坏。

**后续想法**：
- 撤销改动把文件夹改完后，给运行行打「已撤销」仍只试 5 秒，不过失败会返回给界面，用户可以再点一次。
- `chat-sessions/<id>/work` 在会话还在时一直保留，长期不用的会话可以考虑按 `LogDays` 清空临时目录（保留会话和草稿）。
- WebUI 单包仍带注释和空白（构建时压缩）。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-16（续）：换机恢复时把 Windows 8.3 短路径和长路径当成同一前缀（BUG / CI）

- **问题**（11-16 JSON 路径改写刚推上 main）：Windows CI `matrix / core (windows-latest, 1.26.x)` 在 `TestRestoreRemapsPathsFromAnotherMachine` 红了（https://github.com/Zhengmingming1/tidebot/actions/runs/43777584974）。macOS、Ubuntu、race、desktop、i18n、benchmarks 都过了。失败看起来像 JSON 里还留着旧路径，其实有两件事：
  - 测试断言：`strings.Contains(json, filepath)` 在 Windows 上对不上。恢复后的路径已经被改写到新的 `t.TempDir()`，但 JSON 会把反斜杠写成 `\\`，而且 GitHub 的 Windows runner 上 `TempDir` 本身是 8.3 短路径（`C:\Users\RUNNER~1\AppData\Local\Temp\...`）。文本列用精确相等（和同一个 `TempDir` 字符串比）是过的，只有提议载荷、`agent_config_changes`、文件监视这三处 JSON 断言失败。这一部分是测试写得不严谨，Unix 夹具里的旧路径其实已经改对了。
  - 产品漏洞：`remapPath` 对 Windows 前缀只做不分大小写的字符串比较。备份里的路径经常是 8.3 短形式（`GetTempPath`、部分 API 会给出 `C:\Users\RUNNER~1\.tidebot\...`），清单里的 home 却可能是长形式（`C:\Users\runneradmin\.tidebot`），反过来也一样。前缀对不上，能力包锁文件、运行详情、文件监视，以及路径列都会继续指向旧机器。恢复时旧路径在新机器上不存在，不能靠 `GetLongPathName` 去展开。
- **改法**：Windows 备份按路径元素比较：大小写、斜杠方向、以及传统 8.3 别名（`RUNNER~1` 对 `runneradmin`，`PROGRA~1` 对 `Program Files`；空格去掉、`+,;=[]` 换成 `_`）。已经能当 8.3 名字的（如 `RUNNER`）不当成别名，避免误匹配。同前缀兄弟目录、用户自己的目录、系统路径、相对路径仍不改。数据目录在 home 里时仍按匹配到的层数取最长。测试改为解码 JSON 后比较字符串值；并在 Linux 上用构造出来的 Windows 路径覆盖短/长两种方向，再加一份「清单是长路径、库里是短路径」的完整恢复用例。Windows 上另有一项用 `GetShortPathName` / `GetLongPathName` 对照真实 TempDir 的测试。
- 测试：`TestRemapPath` / `TestRemapJSON` 补上 8.3 短路径、长短互换、大小写混用斜杠、Program Files、兄弟目录 / 用户目录 / 已是合法 8.3 的名字不改、数据目录仍优先。`TestRestoreRemapsPathsFromAnotherMachine` 的 JSON 断言改为比解码后的值（改前在 Windows 上会失败）。`TestRestoreRemapsWindowsShortAndLongPaths`：清单长路径、库和 JSON 里短路径，恢复后改到新 home，兄弟目录不动；改前产品代码会失败。`TestRemapPathRealShortAndLongTempDir`（仅 Windows）对照真实 8.3。`go test ./...`（47 个包）、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（路径改写用例）通过。

| 场景（测试里模拟） | 修复前 | 修复后 |
| --- | --- | --- |
| 锁文件 / 提议 / 运行详情 / 文件监视里是 `C:\Users\RUNNER~1\.tidebot\...`，清单是 `C:\Users\runneradmin\.tidebot` | 前缀对不上，仍是旧短路径 | 改到新 home；兄弟目录、系统路径不动 |
| Windows CI 上 `TempDir` 为 8.3，JSON 断言用 `strings.Contains` | 假失败（路径其实已改写） | 比较解码后的字符串，不再被 `\\` 转义误伤 |

**心得**：Windows 上同一目录常有两种写法，换机恢复时旧路径又不在新机器上，只能按 8.3 规则做词法匹配，不能调本机 API。JSON 里的 Windows 路径不能拿原始 `filepath` 去做 `strings.Contains`。

**后续想法**：
- 撤销改动把文件夹改完后，给运行行打「已撤销」仍只试 5 秒，不过失败会返回给界面，用户可以再点一次。
- `chat-sessions/<id>/work` 在会话还在时一直保留，长期不用的会话可以考虑按 `LogDays` 清空临时目录（保留会话和草稿）。
- WebUI 单包仍带注释和空白（构建时压缩）。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- Windows 在短名冲突很多时会改用校验和形式（前 2 个字符 + 4 位十六进制 + `~N`），词法上不敢随便匹配，目前只覆盖传统的「前 6 字 + `~N`」。
- 在同一台机器上恢复时，若清单里的 home 和新 home 字符串相同、库里却混着另一种 8.3 写法，现在会跳过改写（`HomeDir != home`）；长短形式在同一台机器上通常都能用，若以后要统一可以再展开。

### 2026-11-16（续）：撤销改动把文件夹改完后，给运行行打「已撤销」会重试，不再只试 5 秒（BUG）

- **问题**（11-15 / 11-16 那轮的后续想法）：「撤销改动」和「恢复改动」先改文件夹，再 `UPDATE` 运行行的 `changes_undone_at` / `changes_undone_files`。文件夹已经改完，打标虽然不随请求取消而中断，却只试 5 秒。数据库忙（单连接被清理或导出占着）时写入失败，错误会返回给界面，但运行行仍是未撤销：页面上看不到「已撤销」，再点一次会把已经还原的补丁再反向应用一次，git 以冲突拒绝，文件夹和记录就对不上了（文件已经改回去，也不能从页面「恢复改动」）。
- **改法**：打标改走 `retryWrite`（和运行结束时写入改动的文件、agent 配置、Claude 版本同一套：每次 3 秒、间隔加倍，最多约 2 分钟；调用方已取消也不中断）。写入可重复。仍失败则返回错误，文件夹保持已改动的结果。
- 测试：`app/undochanges_test.go`——改完文件夹后用触发器挡住打标：文件已经消失、行仍未标记；这时取消请求再放行，写入仍成功，行上的时间和返回值一致。缩短重试窗口并一直挡住时，函数返回错误、文件已还原、行仍未标记。改前第一条失败（第一次写入失败就返回，行不会被补上）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（UndoRunChanges）通过。

**心得**：文件夹和运行行不是同一事务，先改磁盘再打标是对的（记录以文件夹为准），但打标失败不能只试一次。失败后界面虽然让用户再点，第二次面对的已经是还原后的树，会变成冲突，等于没法补打这一标。

**后续想法**：
- `chat-sessions/<id>/work` 在会话还在时一直保留，长期不用的会话可以考虑按 `LogDays` 清空临时目录（保留会话和草稿）。
- WebUI 单包仍带注释和空白（构建时压缩）。
- 打标在重试用尽后仍失败时，第二次点击会因文件夹已还原而报冲突；以后可以在冲突时检查文件是否已经等于撤销后的状态，只补写运行行。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- Windows 在短名冲突很多时会改用校验和形式（前 2 个字符 + 4 位十六进制 + `~N`），词法上不敢随便匹配，目前只覆盖传统的「前 6 字 + `~N`」。
- 在同一台机器上恢复时，若清单里的 home 和新 home 字符串相同、库里却混着另一种 8.3 写法，现在会跳过改写（`HomeDir != home`）；长短形式在同一台机器上通常都能用，若以后要统一可以再展开。

### 2026-11-16（续）：长期不用的会话按日志保留天数清空临时工作目录（资源占用）

- **问题**（11-10 / 11-15 / 11-16 那轮的后续想法）：会话的临时工作目录 `chat-sessions/<id>/work` 在会话还在时一直保留。可执行命令档不选目录时，模型装的依赖和生成的文件都在这里；会话很久不用，这些临时文件一直占盘。已删除会话留下的文件夹和闲置转录已经按规则清理，活着的会话的 work 却不在范围内。设置 › 数据的用量条已经把会话文件夹算进去，但「立即清理」清不掉这部分。
- **改法**：清理计划沿用闲置转录同一套规则（`LogDays`，默认 30 天，0 = 永久保留）：
  - 会话还在回答中（`status=running`）或闲置未超过期限：不动。
  - 闲置超过期限：只删 `work/`，会话行、对话记录和技能草稿（`draft/`）保留；下一轮会重新建空的工作目录。
  - 已删除会话留下的整个文件夹（含草稿）照旧清理。
  - 真正删除前再查一次是否已开始回答，避免刚点发送就把工作目录清掉。
  - 设置 › 数据的说明和确认框写明会清临时目录、保留草稿。
- 测试：`app/chat_session_dir_retention_test.go`——闲置 40 天的会话：1 MiB 工作目录删除、256 KiB 草稿和会话行保留；新近会话、正在回答（即使已 40 天）、时间戳无法解析、空工作目录、`LogDays=0` 都保留 work；已关闭但闲置超期的会话同样清 work。清理后 `chatTurnDir` 能重建工作目录。实测：清理前该会话文件夹 1,310,720 字节（work 1,048,576 + draft 262,144），清理后 262,144 字节（仅草稿）；本例另释放已关闭会话的 32 KiB work，共释放 1,081,344 字节。既有孤儿文件夹、用量条、转录清理测试仍通过。`webui/rowprune_ui_test.go` 核对中英文说明提到临时目录和草稿。
- `go test ./...`、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（ChatSessionDirRetention / ChatTranscriptRetention / StorageUsageIncludesSessions）通过。

**心得**：临时目录按「会话闲置多久」清，而不是按文件修改时间，和转录一致——用户回到会话时目录是空的，但对话和草稿还在。可执行命令档在临时目录里留下的安装产物，超过保留天数后视为可丢。清理绝不能碰到正在回答的会话，也不能误删草稿。

**后续想法**：
- 打标在重试用尽后仍失败时，第二次点击会因文件夹已还原而报冲突；以后可以在冲突时检查文件是否已经等于撤销后的状态，只补写运行行。
- WebUI 单包仍带注释和空白（构建时压缩）。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- Windows 在短名冲突很多时会改用校验和形式（前 2 个字符 + 4 位十六进制 + `~N`），词法上不敢随便匹配，目前只覆盖传统的「前 6 字 + `~N`」。
- 在同一台机器上恢复时，若清单里的 home 和新 home 字符串相同、库里却混着另一种 8.3 写法，现在会跳过改写（`HomeDir != home`）；长短形式在同一台机器上通常都能用，若以后要统一可以再展开。

### 2026-11-16（续）：排队测试等第一个运行真正占住槽位，CI race 不再偶发失败（测试时序）

- **问题**：`77db398` 推上 main 后 CI race 任务失败：`TestQueuedRunVisibleStoppableAndTimedFromStart` 报 `position=0 want 1`。测试用 `waitActive` 等到第一个运行「已开始」再排第二个，期望第二个在队列里（位置 1）。`Active()` 在 `enter()` 时就加一，取消回调也在 `acquire` 之前登记；`slots.position` 对还没入队的运行同样返回 0。于是 `waitActive` 把「已登记、尚未占槽」当成已经在跑。race 下 CI 机器一慢，第二个 `RunOnce` 抢到空槽，第一个反而去排队，断言就失败。产品行为正确（先到先得）；`TestOnStartAfterEnqueueOrSlot`、`TestBeforeStartRecheckOnSlot` 也是同一套等待，有同样风险。
- **改法**：`waitActive` 额外等到 `slots.busy >= 1`（真正占住一个槽位）再返回，超时从 5 秒放到 10 秒，失败时带上已占槽位数。`TestDrainRefusesNewAndQueuedRuns` 里等 `started_at` 的那段保留——那是更后面的「已经记成开始」，退出排空要靠它区分未开始和已开始。
- 测试：`go test -race -count=20 -run TestQueuedRunVisibleStoppableAndTimedFromStart|TestOnStartAfterEnqueueOrSlot|TestDrainRefusesNewAndQueuedRuns|TestUserCancelIsNotQuit|TestDrainStopsLongRunAndKeepsUsage|TestDrainWaitsForQuickRun|TestStopGraceLetsClaudeCleanUp|TestBeforeStartRecheckOnSlot ./internal/runner` 通过（约 290 s）。`go test -race -count=1 ./internal/runner`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。

**心得**：`position==0` 的含义是「不在等待队列里」，包括还没调用 `acquire` 的运行，不能当成「已经占住槽位」。等并发槽位时看 `busy`，等「已经开始跑」时再看 `started_at`，两者不是同一时刻。

**后续想法**：
- 打标在重试用尽后仍失败时，第二次点击会因文件夹已还原而报冲突；以后可以在冲突时检查文件是否已经等于撤销后的状态，只补写运行行。
- WebUI 单包仍带注释和空白（构建时压缩）。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- Windows 在短名冲突很多时会改用校验和形式（前 2 个字符 + 4 位十六进制 + `~N`），词法上不敢随便匹配，目前只覆盖传统的「前 6 字 + `~N`」。
- 在同一台机器上恢复时，若清单里的 home 和新 home 字符串相同、库里却混着另一种 8.3 写法，现在会跳过改写（`HomeDir != home`）；长短形式在同一台机器上通常都能用，若以后要统一可以再展开。

### 2026-11-16（续）：撤销打标失败后再点不再因文件已还原而报冲突，只补写运行行（BUG）

- **问题**（ae3d557 / 77db398 / 4f0e0c2 那轮的后续想法）：「撤销改动」和「恢复改动」先改文件夹，再给运行行打 `changes_undone_at` / `changes_undone_files`。ae3d557 已把打标改成 `retryWrite`（最多约 2 分钟，不随请求取消而中断），但重试用尽后仍失败时：文件夹已经还原，运行行仍是未撤销。页面上看不到「已撤销」，再点一次会把已经还原的补丁再反向应用，`git apply` 以冲突拒绝；点按钮前的预检也会把按钮关掉（`aria-disabled`）。用户既补不上这一标，也不能从页面「恢复改动」。整次运行和单文件都一样。
- **改法**：`gitsnap.Apply` 返回冲突时，用已有的 `Check` 反方向再看一次（`git apply --check` 另一方向）：若反向能贴上，说明文件已经等于这次操作的结果，视为已经应用，不再改文件夹，只走原来的 `retryWrite` 打标，返回值和成功时一样。两个方向都贴不上（后来改过文件）仍返回 `conflict`，不打标。预检（`checkRunUndo`）同样把「已经是目标状态」当成可点，避免按钮被关掉。整次运行和单文件、撤销和恢复都覆盖。
- 测试：`gitsnap/check_test.go`——撤销后 `AlreadyApplied(reverse)` 为真、恢复后反向为真；手改后两个方向都为假；新增、删除、修改的文件和单文件片段都覆盖，且不写工作区。`app/undochanges_test.go`——文件夹已是撤销后状态、运行行未标记时，第二次撤销只补打标、文件不再变化；手改仍报冲突且不打标；恢复改动同样；打标重试用尽后第二次点击最终打上标；单文件撤销 / 恢复同样。`app/undocheck_test.go`——上述「已是目标状态」时预检 `Whole=ok`、单文件按钮也保持可点，手改仍是冲突。改前「已还原再点」和「打标失败后再点」都失败（git 报冲突）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`-race -count=3`（UndoRunChanges / CheckRunUndo / AlreadyApplied）通过。

**心得**：文件夹和运行行不是同一事务，先改磁盘再打标是对的，但打标一旦失败，第二次点击面对的已经是目标树，不能再把「apply 冲突」一律当成后来改过文件。git 的「反向 `--check` 能贴上」正好区分这两种情况，不必自己解析补丁、比较字节。预检也要同一条判断，否则按钮被关掉，用户仍然补不上标。

**后续想法**：
- WebUI 单包仍带注释和空白（构建时压缩）。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- Windows 在短名冲突很多时会改用校验和形式（前 2 个字符 + 4 位十六进制 + `~N`），词法上不敢随便匹配，目前只覆盖传统的「前 6 字 + `~N`」。
- 在同一台机器上恢复时，若清单里的 home 和新 home 字符串相同、库里却混着另一种 8.3 写法，现在会跳过改写（`HomeDir != home`）；长短形式在同一台机器上通常都能用，若以后要统一可以再展开。

### 2026-11-16（续）：WebUI 单包构建时去掉注释和多余空白（资源占用）

- **问题**（发现 #5，多轮后续想法）：`scripts/build-webui.py` 只是按 `bundle.json` 把 `src/*.js` 拼进 `static/app.js`，注释和空白一并发出去。工作流画布、依赖检查等每个页面都会加载的代码也在这个单包里。旧估（raw 901→787 KB / gzip 246→207 KB）已经过时。
- **改法**：构建脚本在拼接之后做压缩：去掉 `//`、`/* */` 注释，去掉不必要的空白；标识符和字符串 / 正则字面量不改名、不改写，换行保留（避免 ASI 把语句粘错）。私有闭包、函数绑定、事件登记顺序、CSP（`script-src 'self'`，无 hash）和 `/static/app.js` 地址都不变。工程里本来就没有 source map，调试仍看 `src/` 里的功能源文件。检查逻辑的测试改为读源文件按清单拼接的未压缩正文（`appJSSource`），避免再依赖注释分段或缩进；`assets_test` 和「禁止原生对话框」对已发布文件的扫描仍读装好的 `static/app.js`。`--check` 比较的是压缩后的正文。
- 测试：`webui/appsource_test.go` 新增 `TestWebUIBundleCurrent`（`python3 scripts/build-webui.py --check`）。检查逻辑的测试改读源文件后全部通过；`assets_test` 核对压缩后的版本查询串（`+assetV`）和 gzip / ETag 服务。`node --check internal/webui/static/app.js` 通过。用同一套分词核对压缩前后：18862 个字符串、279 个正则、90471 个标识符 / 数字 / 字面量完全一致。`go test ./internal/webui`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。
- 数字（本机 Linux，仓库内文件，`gzip -9`）：

| 指标 | 改动前 | 改动后 |
| --- | ---: | ---: |
| `app.js` 原始大小 | 947 564 B | 742 084 B（−205 480 B，21.7%） |
| `app.js` gzip -9 | 259 371 B | 206 814 B（−52 557 B，20.3%） |

**心得**：检查逻辑的测试长期直接读 `static/app.js`，还用注释当切段标记、用缩进写正则，发布包一压缩就会集体失败。源文件才是逻辑的出处，发布包只留给「发出去的字节」（体积、CSP、缓存、版本查询串）。压缩只动空白和注释、保留换行，不必上 source map，也不用在构建里引入 Node 工具链。

**后续想法**：
- `styles.css` 仍带注释和空白（当前约 293 KB / gzip 55 KB），可以按同样方式在构建里压缩，量前后大小。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- Windows 在短名冲突很多时会改用校验和形式（前 2 个字符 + 4 位十六进制 + `~N`），词法上不敢随便匹配，目前只覆盖传统的「前 6 字 + `~N`」。
- 在同一台机器上恢复时，若清单里的 home 和新 home 字符串相同、库里却混着另一种 8.3 写法，现在会跳过改写（`HomeDir != home`）；长短形式在同一台机器上通常都能用，若以后要统一可以再展开。

### 2026-11-16（续）：WebUI 样式表构建时去掉注释和多余空白（资源占用）

- **问题**（152b82a 那轮的后续想法）：`app.js` 已在构建时去掉注释和多余空白，`styles.css` 仍带注释和缩进一起发出去（293 406 B / gzip 55 569 B）。每个页面都要加载这份总表，主题 token、工作流画布、设置多栏等也都在里面。
- **改法**：可读源文件改到 `internal/webui/src/styles.css`（含 `gen-themes.py` 维护的 `@themes` 块）；`build-webui.py` 按同样原则压缩进 `static/styles.css`：去掉 `/* */` 注释和不必要的空白，选择器、属性、字面量不改名、不改写，规则结束后保留换行。会改变分词的空格一律保留，包括后代选择器、`calc()` / `min()` / `max()` / `clamp()` 里的 `+` `-`、`and (` / `or (` / `setcol (` 这类「标识符 + 括号」（避免被当成函数）、以及 `grid-template-areas` 相邻字符串之间的空格。`gen-themes.py` 改源文件后会再跑一遍构建，避免发出去的表落后。检查格式和作者写法的测试改读源文件（`cssSource`）；对比度、窗口背景、设置栏宽度、窄屏工作流布局等用户实际看到的值，用对空白不敏感的解析读发出去的表。`--check` 同时核对 JS 和 CSS；`--self-test` 跑压缩用例，并用同一套分词核对源文件与发出去的表（68 447 个非空白 token 完全一致，压缩自身稳定，发出去的表不再含注释）。
- 测试：`webui/appsource_test.go` 新增 `cssSource`、`TestWebUICSSMinify`（`python3 scripts/build-webui.py --self-test`，并确认发出去的表比源文件小）。`contrast` / `appearance` / `settings_width` / `workflow_narrow_layout` / `crossplat_css` 改为能读压缩后的表（或源文件里的作者写法）。其余检查片段格式的样式测试改读源文件。`assets_test` 仍核对发出去的 CSS 的类型、gzip 和缓存。`go test ./internal/webui`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`node --check internal/webui/static/app.js` 通过。
- 数字（本机 Linux，仓库内文件，`gzip -9`）：

| 指标 | 改动前 | 改动后 |
| --- | ---: | ---: |
| `styles.css` 原始大小 | 293 406 B | 247 708 B（−45 698 B，15.6%） |
| `styles.css` gzip -9 | 55 569 B | 44 896 B（−10 673 B，19.2%） |

**心得**：和 `app.js` 同一条教训：检查「作者怎么写的」要读源文件，检查「用户拿到什么」要读发出去的表，并把解析写成对空白不敏感的。CSS 里空格有时是选择器的一部分，有时只是书写习惯；`or (` 若写成 `or(` 会被分词成函数，`calc(100% + 6px)` 的空格则是规范要求。压缩器必须按分词而不是按字符删空格。

**后续想法**：
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；用户自己选的目录本来就不在 tidebot home 里，换机后需要用户自己改，可以在恢复后列出「目录不存在的任务」提示一次。
- 通知渠道 / 插件配置等其他 JSON 若以后存了 home 下的路径，可以再纳入同一套遍历。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿；运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- Windows 在短名冲突很多时会改用校验和形式（前 2 个字符 + 4 位十六进制 + `~N`），词法上不敢随便匹配，目前只覆盖传统的「前 6 字 + `~N`」。
- 在同一台机器上恢复时，若清单里的 home 和新 home 字符串相同、库里却混着另一种 8.3 写法，现在会跳过改写（`HomeDir != home`）；长短形式在同一台机器上通常都能用，若以后要统一可以再展开。

### 2026-11-16：任务保存/运行与会话「存为任务」都会重查目录，会话页打开时目录标签标红（BUG / 安全）

- **问题**：2026-11-14 会话每一轮会用 `CheckRunDir` 重查目录（移走、换成指向 `~/.ssh` 的链接就拒绝这一轮），但两处还滞后：
  1. 会话页的目录标签一直是普通样式，要等发送才知道目录不可用。
  2. 「存为任务」只是把会话里存的路径预填进任务表单：目录已经变成指向 `~/.ssh` 的链接时，会预填出不安全的任务。
  核对时还发现，当时写的「任务在每次运行时都会重查目录」并不成立：`runTaskTriggerOn` 没有调用 `CheckRunDir`，任务保存只用 `normalizeWorkspace`（相对路径、根目录、tidebot 自己的目录、已有文件），**不拒绝 `~/.ssh`、用户主目录、指向敏感目录的链接，也不拒绝「第一次运行会在敏感目录下新建」的路径**。定时 / 手动运行会进那个目录（`applyGuard` 还会 `MkdirAll`）。工作流在保存和启动时都走 `prepareWorkflow` 的 `CheckRunDir`，对「保存后被移走 / 换成链接 / 目录不在了」已经覆盖，不是漏洞。
- **改法**：
  - `guard.CheckPlannedDir`：已有路径与 `CheckRunDir` 相同（先解析链接）；还不存在的路径按同一套拒绝名单判断，并解析已存在的祖先（`~/code/keys-link/new` 若 `keys-link` 指向 `~/.ssh` 也会被拒）。任务保存和运行用它；运行对话框 / 会话仍然要求目录已经存在（`CheckRunDir`）。
  - 任务保存（`normalizeWorkspace` / 目录检查接口）：敏感目录、主目录、内部目录、指向它们的链接、将在敏感目录下新建的路径一律拒绝；还不存在的普通路径照旧允许（第一次运行时创建）。
  - 任务运行（`runTaskTriggerOn`）：用户自己的目录在建运行行和 `MkdirAll` 之前重查，有问题就返回 `*guard.DirError`（手动运行接口已按 `problem` 展示）；tidebot 为任务分配的默认目录不走这套检查。
  - 会话 GET 带 `workspace_problem`（打开时查一次；轮询指纹也纳入，目录恢复后标签会更新）。目录不可用时标签标红，提示复用运行对话框的原因（中英文）。
  - 「存为任务」：敏感等不安全路径不预填（表单里空着，并 toast 说明）；目录只是不存在时仍预填路径，表单显示「不存在」而不是「将新建」，仍允许保存（第一次运行会建空目录，也可另选）。
- 测试：`guard.TestCheckPlannedDir`；`TestTaskFormWorkspace` / `TestWorkspaceCheck` 加上 `~/.ssh`、`~/.ssh/new`、主目录、指向 `~/.ssh` 的链接；`TestTaskRunChecksOwnerFolder`（链接到 `~/.ssh`、将在其下新建、保存后目录被换成指向 `~/.ssh` 的链接 → 均拒绝且不建运行行；普通项目下还不存在的目录仍会创建并在真实路径里跑）；`TestChatSessionFolderProblemOnOpenAndPreset`（打开 / 预填：不存在、敏感不预填、放回后问题清空且指纹变化）；webui 目录标签和表单文案。`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。截图：`/workspace/tidebot-shots/2026-11-17-chat-dir-bad-{zh-CN,en}-1024x655.png`。

**心得**：写「每次使用时重查」时要把所有入口都对一遍；只在运行对话框和会话发送时检查，任务保存和定时运行就是漏洞。还不存在的路径不能只当成「以后再建」——要先问「建在哪里」，否则第一次运行会在 `~/.ssh/new` 里 `mkdir`。

**后续想法**：
- `cost_policy.go` 写入 `effective_cost_policy_json` 仍只试一次（检查错误，但不重试）；`tasksvc` 里是否还有只试一次的写入值得再对一下。
- 技能组合评估（`x.error`）和依赖检查（`r.error`）可能仍直接显示英文；运行页 `error_message` 可能仍缺 `error_info`。
- 运行 / 会话不记推理强度、工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。

### 2026-11-17：运行和会话记录推理强度，存为任务不再落回「默认」（业务逻辑矛盾）

- **问题**（先不设限 P3 起一直留着）：任务可以设 `--effort`（低 / 中 / 高），运行时也确实传给了 Claude Code，但运行行不记这一值。从运行或会话「存为任务」时，推理强度只能是「默认（自动）」；继续该运行的会话下一轮也不带 `--effort`，等于对话中途把强度丢掉。工作流任务同样：节点运行归到任务，却不用任务的推理强度。
- **改法**：
  - `runs.effort`（迁移 047），和权限档、技能版本、花费类别一样随运行行一次写入，不事后补丁。
  - runner 在 `Options.Effort` 为 low/medium/high 时写入运行行并追加 `--effort`；空或非法值不传，仍由 Claude Code 自己决定，也不记录。任务运行、会话续聊（沿用源运行的值）、工作流任务的节点运行都走这一条。
  - 「存为任务」预填源运行的推理强度（运行页和会话页都是）。
  - 运行详情在已设置时显示「推理强度 · 低/中/高」标签（默认不传的不显示，避免噪音）。
- 测试：`TestRunRowWrittenWhole`（effort 随行写入，后续 UPDATE 被挡住也不丢）；`TestTaskRunModes`（任务 high 写入并出现在参数里，空值不传、不记）；`TestChatSessionInheritsEffort`（续聊参数、轮次运行行、从运行/会话存为任务都是 high）；`TestTaskRunsWorkflow`（节点运行行和参数带上任务的 medium）；`TestRunEffortInAPI`、`TestRunDetailActions`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。
- 截图：未拍——改动主要在运行记录和存为任务预填，本地没有现成带推理强度的运行可打开界面。

**心得**：和 `run_mode` 一样，传给 Claude Code 的选项如果只在进程参数里、不写进运行行，后面「续聊 / 存为任务 / 重跑」都对不上。记录和传参放在 runner 一处，调用方只填值，不容易漏。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务仍是「默认」。若要在会话里改强度，需要像权限档那样加一档设置。
- 运行对话框和「编辑后重跑」还没有推理强度入口，从带强度的运行再跑一次会丢掉（任务本身不受影响）。
- `cost_policy.go` 写入 `effective_cost_policy_json` 仍只试一次（检查错误，但不重试）；`tasksvc` 里是否还有只试一次的写入值得再对一下。
- 技能组合评估（`x.error`）和依赖检查（`r.error`）可能仍直接显示英文；运行页 `error_message` 可能仍缺 `error_info`。
- 工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。

### 2026-11-17（续）：重跑和编辑后重跑保留源运行的推理强度（业务逻辑矛盾）

- **问题**（eb31567 那轮的后续想法）：任务运行、会话续聊和工作流节点已经会记录并沿用 `--effort`，但两条「再跑一次」的路还没有：
  1. 运行页「重跑」对临时运行走 `StartRun` / `QuickRun` 时不带 `effort`，有推理强度的运行再跑一次会丢掉。
  2. 「编辑后重跑」打开运行对话框时不预填、提交也不传，同样丢掉。任务本身从任务再跑不受影响。
  核对时还发现，`POST /api/runs/quick` 把「没有技能、也没有目录」一律交给 `QuickRun`，连 `mode=exec`（无目录的可执行命令）和 `effort` 也会被丢掉；无目录的可执行命令再编辑后重跑会变成普通临时提示。
- **改法**（只做预填和原样传递，运行对话框和会话都还没有推理强度选择器）：
  - `RunRequest` 增加 `effort`（"" 或不传 = 仍由 Claude Code 决定；非法值拒绝）。
  - `startRun` 把该值写入运行行并追加 `--effort`；没有技能、没有目录、也不是可执行命令时，走带 effort 的临时运行，不再落到会丢掉该值的 `QuickRun`。
  - 「重跑」：源运行有技能 / 权限档 / 推理强度时走 `StartRun` 并带上原值；真正的纯提示仍走 `QuickRun`。
  - 运行对话框：从源运行带入 `effort`，提交时原样传出。
  - `/api/runs/quick`：有权限档或推理强度时也走 `StartRun`，避免无目录的可执行命令和带强度的提示被当成普通临时运行。
- 测试：`TestStartRunKeepsEffort`（目录运行 high、纯提示 medium 写入并出现在参数里，不传则不记、不传参）；`TestRunDialogPassesEffort`（effort / 无目录 exec 走 StartRun，非法值 400，纯提示仍走 QuickRun）；`TestRerunKeepsEffort`（带目录的 high、纯提示的 medium 都带上，无强度的纯提示仍走 QuickRun）；运行页 / 对话框文案测试加上预填与提交字段。`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。
- 截图：未拍——改动是把已有推理强度原样带过，对话框没有新的选择器，界面上看不出差别。

**心得**：和上一轮把选项写进运行行一样，所有「再跑一次」的入口都要对一遍：按钮重跑、编辑后重跑、以及把对话框请求分流到 QuickRun / StartRun 的那条判断。只看「有没有技能或目录」会把其他已记录的选项丢掉。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置（对话框现在只是悄悄带着源运行的值）。
- `cost_policy.go` 写入 `effective_cost_policy_json` 仍只试一次。核对后：失败时 `AtStart` 会返回错误，运行被标为 skipped，不是跑完后静默丢掉快照；数据库忙或 context 取消时，一次本可开始的运行可能被跳过。可以再套 `retryWrite`（不要用已取消的 runCtx）。`tasksvc` 里尚未发现同类「写失败仍继续并丢掉用户可见状态」的只试一次写入。
- 技能组合评估（`x.error`）和依赖检查（`r.error`）可能仍直接显示英文；运行页 `error_message` 可能仍缺 `error_info`。
- 工作流运行不记来自哪个任务、CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。

### 2026-11-18：开始运行时写入费用策略快照会重试，不再因数据库忙或 context 取消而跳过（BUG）

- **问题**（上一轮核对后仍在）：`saveCostSnapshot` 把 `effective_cost_policy_json` 写入运行行只试一次，而且用的是 runner 传给 `AtStart` 的 `runCtx`。数据库忙，或用户停止 / 退出把 context 取消时，这次写入失败，`AtStart` 返回错误，运行被标为 skipped（或 unstarted），一次本可开始的运行就没了。不是跑完后静默丢掉快照。
- **改法**：
  - `saveCostSnapshot` 改走已有的 `retryWrite`（自己的超时，不用 runCtx）。数据库忙会重试，最多约 2 分钟；放弃后仍返回错误，运行才会被跳过。
  - 录取预算和预留配额仍在费用策略锁里完成；快照写入放到锁外，避免重试时长时间占住锁，挡住别的运行记账。
- 测试：`TestSaveCostSnapshotRetriesWhenDatabaseBusy`（先挡住写入，解开后快照落地且内容完整）；`TestSaveCostSnapshotWrites`；`TestSaveCostSnapshotGivesUpWhenStillBusy`。`go test ./internal/app/ ./internal/runner/ ./internal/cost/ ./internal/tasksvc/`、`go vet`（含 GOOS=windows/darwin）通过。
- 截图：未拍——改动在开始运行时的记账写入，界面上看不出差别。

**心得**：`AtStart` 失败会直接让运行无法开始，这里的写入必须能扛住数据库忙，也不能绑在可能已取消的 runCtx 上。和运行结束时的 `retryWrite`（改动文件、agent 配置、Claude 版本）同一套路，但开始时还要先把策略锁放下，免得重试拖住其他运行。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置（对话框现在只是悄悄带着源运行的值）。
- 技能组合评估（`x.error`）和依赖检查（`r.error`）可能仍直接显示英文；运行页 `error_message` 可能仍缺 `error_info`。
- 工作流运行不记来自哪个任务（业务逻辑矛盾）。
- `workflow_runs` / `workflow_run_nodes` 从未清理（2026-11-03 起 P2）：工作流是软删除，节点输出最大 128 KB × 32 节点，数据目录会一直涨；可评估是否纳入设置 › 数据清理统计和保留策略。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- `AtStart` 里 `admitRun` / `holdRunBudget` / `reserveProviderQuota` 仍使用 `runCtx`，数据库忙或 context 取消时仍可能在快照写入之前就把运行跳过；若再出现误跳，可以把录取阶段也改成短超时的独立 context（用户主动停止仍应尊重）。

### 2026-11-18：工作流运行记下并显示来自哪个任务（业务逻辑矛盾）

- **问题**（2026-11-09 P4 起一直搁着）：任务可以定时或手动跑一个工作流，节点运行已经带 `task_id`（花费归到任务），但 `workflow_runs` 本身不记来源任务。工作流的运行历史和运行页上看不出是哪个任务启动的，只能靠时间和输入去猜。从工作流页手动点「运行」的则本来就没有任务。
- **改法**：
  - 迁移 `048_workflow_run_task.sql`：`workflow_runs.task_id`（空 = 手工启动），并按子节点运行已有的 `task_id` 回填旧记录；不加外键，任务删了仍留着 id。
  - `StartWith` 写入并在 `GetRun` / `ListRuns` 读出；手工启动仍为空。接口附带还在的任务名（`task_name`）。
  - 工作流历史和运行页用小标签显示任务名并链到任务；任务已不在则显示「任务已删除」（中英文）。
- 测试：`TestWorkflowRunPersistsTask`（含空白修剪、列表）；`TestWorkflowRunTaskBackfill`（有子运行 / 手工 / 尚无子运行）；`TestTaskRunsWorkflow` 核对运行行上的 task_id；`TestWorkflowRunTaskAPI`（名字、已删除、手工、列表）；`TestWorkflowRunTaskUI`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。
- 截图：未拍——改动是已有页面上多一个任务标签，需要先造一条由任务启动的工作流运行才能拍；这一轮没有起完整界面。

**心得**：节点运行早就有 task_id，缺的是工作流运行这一层的归属。回填可以接上旧记录，但任务在任何节点开始前就失败的旧运行补不回来（当时没写下）。不要给 task_id 加外键，否则删任务会卡住或把归属清掉。

**后续想法**：
- 任务详情目前只列出节点运行（`runs.task_id`），没有工作流运行本身；若要在任务页看到整次工作流执行，可以按 `workflow_runs.task_id` 再列一栏。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。
- 技能组合评估（`x.error`）和依赖检查（`r.error`）可能仍直接显示英文；运行页 `error_message` 可能仍缺 `error_info`。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；上一轮后续想法里「从未清理」是过时抄写。还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- `AtStart` 里 `admitRun` / `holdRunBudget` / `reserveProviderQuota` 仍使用 `runCtx`，数据库忙或 context 取消时仍可能在快照写入之前就把运行跳过；若再出现误跳，可以把录取阶段也改成短超时的独立 context（用户主动停止仍应尊重）。

### 2026-11-18：开始运行时录取预算和预留配额会重试，不再因数据库忙或 context 取消而跳过（BUG）

- **问题**（上一轮费用策略快照修复后仍在）：`saveCostSnapshot` 已改走独立超时的 `retryWrite`，但 `AtStart` 里的 `admitRun` / `holdRunBudget` / `reserveProviderQuota` 仍使用 runner 传来的 `runCtx`。数据库忙，或用户停止 / 退出把 context 取消时，录取阶段失败，运行在快照写入之前就被标为 skipped（或 unstarted）。排队后再检查的 `BeforeStart` 也有同样问题。
- **改法**：
  - 录取和预留改走短超时的独立 context，数据库忙或本轮超时会按与 `retryWrite` 相同的窗口重试（最多约 2 分钟）；预算已满、配额用尽等永久性拒绝不重试，立刻返回。
  - 重试时先放下费用策略锁，并释放上一轮未完成的预算占用和配额预留，避免长时间挡住别的运行，也不会重复占用。
  - 用户主动停止或退出仍立即中止启动，不把已占用的预算留下来。快照写入仍在锁外，保持上一轮的写法。
  - 排队后的 `BeforeStart` 预算检查同样改走这套重试。
- 测试：`TestRetryStartOpUsesIndependentContext`；`TestRetryStartOpRetriesBusyThenSucceeds`；`TestRetryStartOpGivesUpWhenStillBusy`；`TestRetryStartOpDoesNotRetryPermanentError`；`TestRetryStartOpHonorsUserStopWhileWaiting`；`TestAdmitAtStartHoldsAndWritesSnapshot`；`TestAdmitAtStartHonorsUserStop` / `HonorsShutdown`；`TestAdmitAtStartReleasesHoldIfStopAfterAdmit`；`TestReleaseStartReservationClearsHold`；`TestAdmitAtStartBudgetBlockedIsNotRetried`；`TestAdmitAtStartOnceRetryDoesNotDoubleHold`。`go test ./internal/app/ ./internal/runner/ ./internal/cost/ ./internal/tasksvc/`、`go vet`（含 GOOS=windows/darwin）通过；`go test -race` 对上述包通过（`internal/app` 整包约 9.7 分钟）。
- 截图：未拍——改动在开始运行时的录取与记账，界面上看不出差别。
- 耗时：录取成功路径约 0.15ms，与原先单次 `admitRun`+`holdRunBudget`+`reserveProviderQuota`（约 0.13–0.20ms）同量级；预算已满的拒绝约 0.15ms，不会按重试窗口拖到 2 分钟。

**心得**：快照写入是启动决定之后的记账，可以完全脱离 runCtx；录取是启动决定本身，数据库调用必须能扛住忙碌，但用户停止和退出仍要立刻放弃，并且不能把重试时的预算占用叠在一起。重试期间不要一直握着费用策略锁。

**后续想法**：
- `RunPromptEx` 入口第一次 `admitRun`（还没有运行行）仍使用调用方 context，数据库忙时会在排队前直接失败；若再出现误拒，可以套同一套短超时重试。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- 技能组合评估（`x.error`）和依赖检查（`r.error`）可能仍直接显示英文；运行页 `error_message` 可能仍缺 `error_info`。
- 任务详情目前只列出节点运行（`runs.task_id`），没有工作流运行本身；若要在任务页看到整次工作流执行，可以按 `workflow_runs.task_id` 再列一栏。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。

### 2026-11-18：开始运行前录取预算会重试，不再因数据库忙而在排队前直接失败（BUG）

- **问题**（上一轮录取重试之后仍在）：`AtStart` / `BeforeStart` 的录取已改走短超时的独立 context 并在数据库忙时重试，但 `RunPromptEx` 入口第一次 `admitRun`（还没有运行行）仍使用调用方 context。数据库忙时这次检查失败，运行在排队前就被拒掉，不会留下运行记录。另：上一轮的 `retryableStartErr` 只看错误字符串是否包含 `database is locked`，而「记账未完成」（`errAccountingPending`）的说明里经常就带这句（正是账本写入遇到 SQLITE_BUSY 才挂起的），会被误当成可重试，最多拖约 2 分钟；定时运行等记账时本应立刻放弃并吸收后续触发，也可能会在解开后连跑多次。
- **改法**：
  - 第一次录取和排队后的 `BeforeStart` 复用同一套 `admitRunRetry`（短超时独立 context，最多约 2 分钟，与已有 `retryStartOp` 相同）。预算已满、配额用尽、记账未完成等永久性拒绝不重试，立刻返回，也不建运行行。用户主动停止或退出仍立即中止。
  - 收紧 `retryableStartErr`：先按错误类型排除记账未完成、预算占用、任务已停、用户停止和退出，再看是否为数据库忙或超时。`AtStart` 的录取同样受益。
  - 这一次录取只做检查，不占用预算。
- 测试：`TestAdmitRunRetrySucceedsAndDoesNotHold`；`TestAdmitRunRetryRetriesBusyThenSucceeds`；`TestAdmitRunRetryBudgetBlockedIsNotRetried` / `TestAdmitRunRetryAccountingPendingIsNotRetried` / `TestAdmitRunRetryHonorsUserStop`；`TestRunPromptExFirstAdmitRetriesWhenDatabaseBusy`；`TestRunPromptExBudgetBlockedDoesNotQueue` / `TestRunPromptExFirstAdmitDoesNotRetryPermanentError` / `TestRunPromptExAccountingPendingDoesNotQueue` / `TestRunPromptExHonorsCanceledContextBeforeQueue`；更新 `TestRetryableStartErr`（说明里带 `database is locked` 的记账未完成不得重试）。`go test ./internal/app/`（整包）、`./internal/runner/` `./internal/cost/` `./internal/tasksvc/`、`go vet`（含 GOOS=windows/darwin）通过；上述测试 `go test -race -count=3` 通过。
- 截图：未拍——改动在开始运行前的录取，界面上看不出差别。
- 耗时：不是性能改动。成功路径仍是一次录取（约 0.2–0.5ms 量级），预算已满或记账未完成约 0.2ms 内返回，不会按重试窗口拖到 2 分钟。

**心得**：启动前的第一次录取和真正启动时的录取是同一类数据库调用，不能绑在可能已经取消或即将到期的调用方 context 上。判断能不能重试要先看错误类型，不能只搜字符串：待记账的原因里写着「database is locked」，并不代表这次录取本身可以再试。

**后续想法**：
- 技能组合评估（`x.error`）和依赖检查（`r.error`）可能仍直接显示英文；运行页 `error_message` 可能仍缺 `error_info`。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- 任务详情目前只列出节点运行（`runs.task_id`），没有工作流运行本身；若要在任务页看到整次工作流执行，可以按 `workflow_runs.task_id` 再列一栏。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。

### 2026-11-18：技能组合评估、依赖检查和运行页的报错会按界面语言显示（BUG）

- **问题**（11-03 工作流/技能组合 `error_info` 的未完成尾巴，后续想法多次记下）：技能组合评估里每条用例结果的 `x.error`、依赖检查状态的 `r.error` 仍直接显示服务端原文。评估接口顶层虽然前端已调用 `errInfoText`，但响应没有带 `error_info`，中文界面仍是英文。运行页和会话轮次的 `error_message` 也没有 `error_info`（停止、跳过等少数稳定措辞已由 `runErr` 正则翻译，其它稳定文案没有）。另外，依赖检查有两条状态报错写死了中文（「报告格式不符合要求」「依赖检测快照无法读取」），英文界面也会看到中文。
- **改法**：
  - 按工作流同一套展示层匹配：为评测、依赖检查和若干稳定的运行报错补上码和中英文案，读接口时附上 `error_info`，不改数据库。历史评测和运行记录也能翻译。
  - 评估详情（含每条用例的基准/组合结果）、依赖检查状态、运行列表/详情、会话轮次都会带 `error_info`。评估和依赖检查的接口拒答也改为 `writeErrInfo`。
  - 前端评估结果、依赖检查失败、运行详情和会话轮次改用 `runErrText`：已有的 `runErr` 翻译（预算数字、磁盘容量等）优先，其余走 `error_info`。
  - 那两条写死的中文状态报错改为英文原文，再经目录翻译，两种语言都正确。
- 测试：`TestErrInfoCatalogTranslated` / `TestErrInfoRealErrors` 覆盖新增码和原文；`TestErrInfoTextInPage` 确认评估/依赖检查/运行页使用 `runErrText`，并核对评测预算用尽、报告无效、依赖状态翻译；`TestSkillSetEvalAPIErrorInfo`、`TestDependencyCheckAPIErrorInfo`、`TestRunAPIErrorInfo` 确认接口在拒答和已存记录上都带 `error_info`，英文 `error` 仍在。更新 `TestDependencyCheckAsyncRunAndReport` 的英文原文。`go test ./internal/webui/`、`./internal/app/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试 `go test -race -count=3` 通过。
- 截图：`/workspace/tidebot-shots/2026-11-18-2000-eval-errors-{zh-CN,en}.png`（1024×655，评测抽屉同时露出顶层和用例级报错的中英文）。
- 耗时：不是性能改动。

**心得**：展示层集中匹配仍然适合补这一截：历史记录里已经存成英文（或误写成中文）的报错，不必迁移数据库。写死某一种语言的服务端原文会在另一种界面语言里露馅，稳定文案应一律用英文原文再翻译。`runErr` 对预算/磁盘等带数字的句子格式更细，不能只换成通用 `error_info`，所以显示时先走 `runErr`，再回退到目录。

**后续想法**：
- 依赖检查报告摘要和部分 finding 理由仍有写死的中文前缀（如「已结合 N 项确定性检查」「AI 推断此依赖可能缺失…」），英文界面会看到中文；评测预检的 Notes/Reason 也有类似情况。
- 子运行失败时里层的 `detail` 仍是 Claude 或提供商的原文，比如限流、额度用完。可以复用 `policy.Classify` 的分类，给出「限流，稍后重试」这类本地化提示。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- 任务详情目前只列出节点运行（`runs.task_id`），没有工作流运行本身；若要在任务页看到整次工作流执行，可以按 `workflow_runs.task_id` 再列一栏。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。

### 2026-11-18：依赖检查和评测预检的报告摘要、理由会按界面语言显示（BUG）

- **问题**（上一轮报错 i18n 留下的尾巴）：依赖检查报告摘要会加上写死的中文前缀（「已结合 N 项确定性检查」），AI 推断的理由也会加上「AI 推断此依赖可能缺失…」「AI 仅分析静态材料…」。评测预检的 Notes/Reason/Suggestion 同样是中文原文。确定性检查里的 finding 标题、理由、证据、建议和运行环境说明也全是中文。英文界面会直接看到这些中文，历史快照也无法按语言翻译。
- **改法**：
  - 上述稳定文案改存英文原文（或在读接口时由英文/历史中文匹配出码），不把某一种界面语言写进快照或评测状态。
  - 依赖检查预检/状态、技能组合评估详情在展示层附上 `summary_info`、`reason_info`、`notes_info` 等，前端按界面语言翻译；历史中文快照和评测记录同样能翻译。
  - 评测结果抽屉会显示已保存的预检说明，这样评测环境限制不再只出现在报错的 `{detail}` 里。
  - 评测预检失败时，嵌在 `ev_preflight` 里的理由也会作为 `cause` 一起翻译。
- 测试：`TestDepTextCatalogTranslated`、`TestExplainDepTextEnglishAndHistoricalChinese`、`TestAnnotateDependencyReportAndPreflight` 覆盖码表、中英文原文和历史前缀；`TestDependencyCheckAPILocalizesReport`、`TestSkillSetEvalAPILocalizesPreflight` 确认接口带 info；`TestDepTextInPage` 确认报告摘要、理由、Notes 和评测预检使用 `depText`/`depNotesText`。`TestDependencyCheckAsyncRunAndReport` / `TestDependencyReportValidation` 确认新报告使用英文前缀。`go test ./internal/webui/`、`./internal/app/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试 `go test -race -count=3` 通过。
- 截图：未另拍。核对路径：技能组合或任务的「检查依赖」抽屉（免费预检的 Notes/理由，以及 AI 分析完成后的摘要前缀）；技能组合「评测」历史里的预检说明。用顶部语言按钮切换中/EN。
- 耗时：不是性能改动。

**心得**：和上一轮报错目录一样，展示层集中匹配更适合这类已经落库的文案：不必迁移历史快照，只要同时认英文原文和旧中文。写死某一种语言的前缀会在另一种界面里露馅；带参数的句子（结合 N 项检查、AI 前缀后面的模型原文）应把稳定部分做成码，把其余部分留在 `{detail}`。

**后续想法**：
- 子运行失败时里层的 `detail` 仍是 Claude 或提供商的原文，比如限流、额度用完。可以复用 `policy.Classify` 的分类，给出「限流，稍后重试」这类本地化提示。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- 任务详情目前只列出节点运行（`runs.task_id`），没有工作流运行本身；若要在任务页看到整次工作流执行，可以按 `workflow_runs.task_id` 再列一栏。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。

### 2026-11-19：任务详情会列出该任务启动的工作流运行（业务逻辑矛盾）

- **问题**（62bac21 留下的尾巴）：工作流运行已经记下并在运行/历史页显示来自哪个任务（`workflow_runs.task_id`），但任务详情只列出节点运行（`runs.task_id`）。用户在任务页看「这个任务跑过什么」时看不到整次工作流执行；工作流在任一节点开始前就失败时，任务页还会显示「暂无运行」。
- **改法**：
  - `ListRunsByTask` 按 `task_id` 列出工作流运行（空 id 不返回手工启动的运行；沿用已有 `idx_workflow_runs_task`）。
  - 新增 `GET /api/tasks/:id/workflow-runs`（limit 与节点运行一致）；工作流服务不可用时返回空列表，避免任务页整页失败。
  - 工作流任务的概览侧栏增加「工作流运行」卡片，运行页在节点运行之上列出工作流执行，点进去是 `#/workflow-runs/<id>`。普通技能任务不出现这一栏。运行中或排队中的工作流运行也会让任务页继续轮询。
  - 预取和 live follow 带上这条新接口。增加 `TestWebUIBundleParses`，避免以后源文件里引号拼错、压缩后整份 WebUI 停在启动屏。
- 测试：`TestListRunsByTask` 覆盖只返回该任务、顺序和 limit；`TestTaskWorkflowRunsAPI` 覆盖开始前失败的运行、limit、技能任务空列表、工作流服务为空时仍 200；`TestTaskWorkflowRunsUI` 覆盖路径、链接和文案；预取/live follow 路径已更新。`go test ./internal/workflow/`、`./internal/webui/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试 `go test -race -count=3` 通过。
- 截图：`/workspace/tidebot-shots/2026-11-19-0400-task-wf-runs-{zh-CN,en}.png`（1024×655，石墨主题，任务运行页同时露出工作流运行和节点运行）。潮汐、午夜主题同一页结构正常。
- 耗时：不是性能改动。

**心得**：节点运行和开工作流运行本来就是两张表、两个详情页，不能塞进同一张「运行」表。任务页按 `task_id` 再列一栏，和 62bac21 在工作流历史页显示来源任务是对称的。工作流服务关掉时这条接口必须返回空列表而不是 503，否则 `Promise.all` 会让整个任务页打不开。压缩后的 `app.js` 才是用户真正加载的文件，只在源文件上做字符串检查不够。

**后续想法**：
- 子运行失败时里层的 `detail` 仍是 Claude 或提供商的原文，比如限流、额度用完。可以复用 `policy.Classify` 的分类，给出「限流，稍后重试」这类本地化提示。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。


### 2026-11-19：子运行失败时，限流等提供商原文会按界面语言给出提示（BUG / 一致性）

- **问题**（11-03 起多次列在「后续想法」顶部）：工作流子运行失败时，里层的 `detail` 仍是 Claude 或提供商的原文，例如 `claude exited with status 1 after rate limit`。目录只能剥开「步骤 a：步骤运行失败：…」这一层，里面的限流、额度、认证失败等没有本地化提示。运行页上同类原文同样直接显示。
- **改法**（不改数据库，英文原文仍保存在 `error` / `detail` 里，读接口时附上 `error_info`，历史记录也能翻译）：
  - 目录模式和依赖检查短语都匹配不上时，复用 `policy.Classify` 给剩余原文分类，得到 `run_rate_limit`、`run_overloaded`、`run_billing_error` 等码。已经认识的稳定文案仍走原目录，不让分类抢先。
  - 「ok / unknown」不编码，继续显示原文；`Classify` 以后若新增类别，没有对应码时也不臆造文案。
  - 前端不用改：已有的 `errInfoText` 会递归翻译 `cause`，工作流执行页会显示「步骤 a：步骤运行失败：限流，稍后重试。」运行页和会话走同一套 `error_info`。
- 测试：`TestErrInfoRealErrors` 覆盖嵌套限流和各类提供商原文，稳定文案（如「已手动停止」）仍优先；未知短句（如 `claude exited 1`）仍不编码。`TestClassifiedRunCodesCoverPolicy` 核对 `Classify` 能给出的类别都有展示码。`TestErrInfoCatalogTranslated` 纳入新码；`TestErrInfoTextInPage` 核对中文提示；`TestRunAPIErrorInfo` 确认已存运行记录带上 `error_info`，英文 `error` 仍在。`go test ./internal/webui/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试 `go test -race -count=3` 通过。
- 截图：`/workspace/tidebot-shots/2026-11-19-0800-run-classify-{zh-CN,en}.png`（1024×655，石墨主题，工作流执行页 `#/workflow-runs/<id>` 或运行详情 `#/runs/<id>` 露出限流失败提示：「步骤 …：步骤运行失败：限流，稍后重试。」 / “Step …: Step run failed: Rate limited, retry later.”）。
- 耗时：不是性能改动。

**心得**：展示层目录适合稳定的本系统文案；提供商原文变化多，不必为每种措辞写正则，复用已经拿来决定是否重试的 `policy.Classify` 即可。分类只做回退，不能插到目录前面，否则「已手动停止」这类句子会被拆错。短提示替换里层 `detail` 后，完整原文仍在接口的 `error` 里。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。

### 2026-11-19：任务改用户目录时也会记下改动的文件，运行页可以查看和撤销（BUG / 业务逻辑矛盾）

- **问题**（11-13 那轮起一直列在后续想法：10-31 的想法 2）：运行对话框的可修改 / 可执行运行、以及工作流节点，在 git 工作树里会拍快照并写入 `file_changes` / `file_patch`，运行页可以看改了哪些文件并撤销。任务运行（手动「立即运行」和定时触发）走另一条入口 `runTaskTriggerOn`，只占住目录、不挂 `changeTracker`。于是定时任务改完用户目录后，运行详情没有「改动的文件」，也不能撤销。旧任务没有 `run_mode` 时按可修改跑，同样不记。任务在 tidebot 家里的默认目录本来就不跟踪（和目录锁的范围一致）。
- **改法**：在同一条件（`mode != "read"` 且是用户自己的目录）下挂上和运行对话框、工作流节点同一套 `changeTracker`：开始前快照、结束后写入并清理。前端不用改，运行页已有的改动列表和撤销会自己出现。
- 测试：`TestTaskRunRecordsChangedFiles` 覆盖遗留（`""`）、可修改、可执行三种档都会记下新增文件和补丁，快照事后清掉；只读、非 git 目录、任务自己在 tidebot 家里的目录仍不记。`go test ./internal/app/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试与已有 `TestEditRunRecordsChangedFiles*`、`TestTaskRunModes`、`TestTaskRunHoldsItsFolder` `go test -race -count=3` 通过。
- 截图：未拍——改动发生在任务运行收尾写入，界面沿用已有的运行详情「改动的文件」；本机浏览器经常打不开 localhost，也没有现成带文件改动的任务运行可打开。
- 耗时：不是性能改动。

**心得**：同一条「改了用户目录就要能看见、能撤销」的规则，运行对话框和工作流补上了，最老的任务入口反而漏了。目录锁和改动跟踪的范围应当一致：只对用户自己的目录，tidebot 家里的任务目录不跟踪。

**后续想法**：
- 会话一轮在用户目录里改了文件，仍然不记 `file_changes`，运行页 / 会话页也就不能按轮次撤销。多轮会话的 diff 和撤销范围要另定，不能直接套单次任务运行。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 定时运行等目录时界面上看不到。

### 2026-11-19：定时运行等目录或记账时，任务页会显示等待（BUG）

- **问题**（11-13 / 11-14 起一直列在后续想法）：定时运行碰到忙目录（`guard.ErrDirBusy`）或未完成的花费账本写入（`errAccountingPending`）时，会在建运行行之前于 `runWithPolicy` 里等待。等待本身是对的（不记熔断，非并行任务后续触发会被吸收），但界面上任务详情和列表仍像空闲，只有日志一行 `task waits before running`，用户看不出为什么还没开始。并行任务连内存里的 waiting 标志都没有，更无法查询。
- **改法**：
  - `markPolicyWaiting` 记下等待原因（`dir_busy` / `accounting_pending`），并行任务也记（仍不改重叠语义：非并行后续触发继续吸收为一次运行）。等待结束、任务被暂停 / 删除、或应用开始关闭时清掉。中途原因变化会更新。
  - `GET /api/tasks` 和 `GET /api/tasks/:id` 在等待时带 `policy_wait`，空闲时省略。任务详情、列表和侧栏用已有的 compact pill 显示「等目录空出 / 等记账写入」（中英文）。
  - 等目录发生在运行行之前，`total_changes()` 看不到。把等待指纹附在 `/api/rev` 和 `/api/events` 的 `rev` 上，已打开的任务页沿用现有 liveFollow / 变更流即可出现和消失，不另做轮询架构。
- 测试：`TestPolicyWaitVisibleIncludingParallel`；`TestPolicyWaitReasonExposedWhileScheduledRunWaits`（忙目录、等记账、中途改原因、暂停 / 关闭时清除、并行可见、正常路径不标记）；原有 `TestWaitingScheduledRunAbsorbsLaterFirings` 仍覆盖非并行吸收。`TestPolicyWaitAPI`、`TestPolicyWaitRev`、`TestPolicyWaitUI`（含转义）。`go test ./internal/app/ ./internal/webui/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试 `go test -race -count=3` 通过。
- 截图：未拍——徽章要在定时运行正在等目录或记账时才能看到，本机浏览器经常打不开 localhost，这一轮没有起完整界面去造这个状态。
- 耗时：不是性能改动。变更流在有人打开时每秒多读一次内存里的等待表。

**心得**：等待发生在运行行之前，所有靠运行表或 `total_changes()` 判断「有没有在跑」的地方都会失明。要让界面看见，等待本身必须可查询，门铃（rev）也要把这份内存状态算进去。并行任务没有重叠锁，但等目录时同样需要可见，不能把「可查询」绑在锁上。

**后续想法**：
- 会话一轮在用户目录里改了文件，仍然不记 `file_changes`，运行页 / 会话页也就不能按轮次撤销。多轮会话的 diff 和撤销范围要另定，不能直接套单次任务运行。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。

### 2026-11-19：扫描 Git 技能仓库时一次遍历汇总候选，不再按技能数重复走整棵树（资源占用）

- **问题**（11-03 Git 技能仓库批量读文件那轮的后续想法）：扫描时每个带 `SKILL.md` 的目录都调用一次 `summarize()`，而 `summarize()` 会把整棵 `ls-tree` 再走一遍。复杂度是候选数 × 条目数。仓库稍大时，光是汇总就会占掉扫描的一大部分：本机 1000 个技能 × 每个 40 个文件（约 4.2 万条目）要 673 ms；400 × 50 要 142 ms。嵌套技能还要求子目录里的文件同时计入父技能，不能按目录简单切成互斥区间。另外，按路径字符串排序时，`skills/s000-extra` 会插在 `skills/s000` 和 `skills/s000/…` 之间，不能假定「同一目录的条目在字符串序里连续」再切片。
- **改法**：扫描先收集候选目录，再对整棵树走一遍：每个普通文件沿父目录向上，加进所有命中的候选（嵌套技能仍计入每一层祖先）。哈希顺序、报错覆盖规则和原来对每个根调用 `summarize()` 相同。`summarize()` 仍留给按单个根读取快照和单测。取消上下文每 1024 条检查一次。
- 测试：`TestSummarizeByRootMatchesEachRoot`（前缀兄弟目录、嵌套技能、仓库根、限定扫描根，TreeHash / 文件数 / 大小 / 错误与逐个 `summarize()` 一致）；`TestSummarizeByRootPreservesErrors`；`TestSummarizeByRootStopsAtScanRoot`；`TestPrefixSiblingSkillsAreIsolated`（真实 Git 仓库）；`TestSummarizeByRootHonorsCancel`。原有扫描 / 安装 / 路径碰撞测试照常。`go test ./internal/skillrepo/`、`go vet`（含 GOOS=windows/darwin）通过；上述包 `go test -race -count=3` 通过。`go test -bench=BenchmarkSummarizeByRoot` 可单独跑计时。
- 截图：未拍——没有界面改动。
- 耗时：本机 Linux amd64、8 核。只测汇总（不含 Git fetch）：

| 场景 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 50 个技能 × 10 个文件（601 条） | 0.90 ms | 0.49 ms |
| 200 个技能 × 10 个文件（2401 条） | 15.1 ms | 2.0 ms |
| 20 个技能 × 300 个文件（6041 条） | 6.3 ms | 6.1 ms（候选少，大致持平） |
| 400 个技能 × 50 个文件（20801 条） | 142 ms | 19.4 ms |
| 1000 个技能 × 40 个文件（42001 条） | 673 ms | 39.6 ms |

含 fetch / init 的完整扫描：400 × 50 从 642 ms 降到 491 ms；1000 × 40 从 1.668 s 降到 1.037 s。小仓库扫描仍主要花在 `fetch` 上，50 / 200 / 20×300 的完整扫描时间在一次取样里几乎没变（74→66 ms、178→208 ms、350→355 ms），波动来自 Git 进程本身。

**心得**：`ls-tree` 的目录区间连续，指的是树遍历顺序，不是路径字符串排序。`s000` 和 `s000-extra` 这种前缀兄弟会把字符串序打乱；按父目录向上累加既是线性的，也不依赖条目顺序，嵌套技能的「子文件也算进父技能」自然成立。TreeHash 必须和原来逐个汇总的顺序一致，否则技能版本去重会对不上。

**后续想法**：
- 会话一轮在用户目录里改了文件，仍然不记 `file_changes`，运行页 / 会话页也就不能按轮次撤销。多轮会话的 diff 和撤销范围要另定，不能直接套单次任务运行。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。

### 2026-11-20：卸载能力包时只校验本包 lock 完整性，其他包只取技能 id（资源占用）

- **问题**（11-10 能力包卸载计划那几轮的后续想法）：`planSkillCleanup` 在卸载 / 预览的写锁里读出**全部**能力包全部版本的 `lock_json`，逐份校验 SHA-256 再解码成完整 `Lock`（含扫描结果、配方等）。本包完整性必须核对，但别的包只是为了知道「这个技能是不是还被另一份快照引用」。能力包一多、lock 稍大，卸载和扩展页预览会占着唯一数据库连接做无关的哈希和整树解码；另一个包的 digest 对不上，还会拒绝卸载当前这个包。
- **改法**（`internal/capability/uninstall_cleanup.go`）：抽出 `loadSkillRefs`。本包版本仍校验 SHA-256，并用瘦结构只取 `components` 里的 skill / version id；其他包改用 SQLite `json_each` 只返回组件 `skill_id`，不再把扫描 / 配方正文读进 Go，也不再核它们的 digest。别的包 lock 损坏不再挡住本次卸载；JSON 语法坏掉时 `json_each` 仍会失败，卸载拒绝（失败封闭）。`capability_run_bindings` 计数本来就已经在循环外。
- 测试：`TestAddOwnLockSkillsIntegrity`（本包 digest 错或 JSON 坏会拒绝）；`TestUninstallRefusesOwnLockIntegrityMismatch`（本包另有一份 digest 不对的版本时卸载拒绝，技能和状态不动）；`TestUninstallIgnoresOtherLockIntegrity`（其他包 digest 不对：共享技能仍保留，无关技能仍删除）。`TestPlanSkillCleanupLockScanPerf` 对照旧路径（读出全部 lock、全量哈希、解码完整 `Lock`）与新路径，技能引用集合一致。原有共享 / 独占 / 已审卡片卸载测试照常。`go test ./internal/capability/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试 `go test -race -count=3` 通过，整包 `-race -count=1` 通过。
- 截图：未拍——没有界面改动。
- 耗时：本机 Linux amd64、8 核。只测 lock 扫描（预览里的历史扫描另计）。80 个其他能力包、每份 lock 约含两段 32 KB 扫描/配方正文，合计 5165 KB；`TIDEBOT_PERF=1` 取 7 次最好：

| 场景 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 80 份大 lock：哈希 + 完整 `Lock` 解码 | 13.5 ms（2064 次分配） | 2.9 ms（318 次分配） |

同场景下一次卸载预览（含历史扫描、写锁）约 3.6 ms。

**心得**：别的包在这次卸载里只贡献「出现过哪些 skill_id」。把整份 lock 拉进进程再哈希、再解码成含扫描和配方的结构，是在写锁里做不必做的工。SHA-256 只保护正在拆除的那一份；全局完整性检查留给存储清理那种本来就要看每一份 `resolved` 的路径。

**后续想法**：
- 会话一轮在用户目录里改了文件，仍然不记 `file_changes`，运行页 / 会话页也就不能按轮次撤销。多轮会话的 diff 和撤销范围要另定，不能直接套单次任务运行。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 设置 › 数据的存储清理在收集托管依赖引用时，仍会读出全部能力包的 lock、校验 SHA-256 并解码完整 `Lock`（它需要每份里的 `resolved`）。若以后清理变慢，可以只解码 `resolved`，不必做成整棵树。

### 2026-11-20（续）：存储清理先隔离目录再量大小，不再占着数据库写锁走完整棵树（资源占用）

- **问题**（11-07 起多次记下的「`GC` 在删除事务里量目录大小」；上一轮后续想法里的 lock 解码也先测过）：「扩展 › 工具」的立即清理在持有唯一数据库写锁时，会对每个待删的托管目录做符号链接核查、再 `treeSize`、再 `RemoveAll`，还会遍历 npm/uv 缓存和中断安装的暂存目录。Node 运行时动辄上万个文件，这段时间调度器、运行写入和其它请求都在等这一个连接。上一轮候选的「只解码 `resolved`」在同一夹具上只从 13.0 ms 降到 11.0 ms（哈希本身就要 4.8 ms），所以这轮改真正挡住连接的磁盘遍历。
- **改法**：
  - 收集引用、核对无正在安装的提议仍在写锁里。列出待删版本时只读 ownership 标记（创建时间），不再为「保留的上一份」走完整棵树。
  - 待删的版本目录和中断安装残留先 `rename` 到 `<data>/.gc-pending/<id>/`（同一文件系统上是元数据操作），再调用 `AfterPrepare` 提交事务、放开写锁。
  - 之后才做符号链接核查、量大小、删除隔离目录、清缓存。核查失败的目录会搬回原处并拒绝清理，外部链接目标不动。新安装若复用了刚腾出的版本路径，只会删隔离副本，不会碰到新目录。
  - 启动时 `PurgeGCPending` 清掉上次崩溃留下的隔离目录。
- 测试：`TestGCAfterPrepareRunsBeforeDiskWork`（先 AfterPrepare 再走磁盘）；`TestPurgeGCPendingRemovesLeftoverTrash` / `TestGCPurgesLeftoverPendingFromEarlierRun`；`TestGCDoesNotDeleteReuseAtLivePath`；`TestGCRestoresTamperedTreeAndLeavesLinkTarget`。`TestCapabilityStorageGCReleasesDBBeforeDiskWalk`：写锁放下后并发 `SELECT 1` 立刻成功。原有清理保留 / 拒绝安装中 / 损坏引用 / 残留配额测试照常。`go test ./internal/capability/managed/ ./internal/app/ -run 'TestCapabilityStorage|TestCapabilityManaged|TestGC|TestPurgeGC|TestLeftover|TestSweep'`、`go vet`（含 GOOS=windows/darwin）通过；`go test -race -count=3` 对 `managed` 整包和上述 app 测试通过。
- 截图：未拍——没有界面改动。
- 耗时：本机 Linux amd64、8 核。80 份大 lock（5188 KB）哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms，故未改解码。清理路径（2 个各 5000 个文件的未引用版本）改前并发 `SELECT 1` 要等 73 ms（整段清理约 75 ms）；改后 2 个各 3000 个文件的同类夹具在 `AfterPrepare` 之后等待 16 µs，磁盘遍历仍发生，只是不再占着连接。

**心得**：写锁要保护的是「不会有新的安装抢在引用快照之前落地」，不是「趁锁还在把整棵树量一遍再删」。先把待删目录从活路径上挪走，引用集合和安装互斥就已经成立；后面的 WalkDir 可以交给没有数据库锁的时间去做。

**后续想法**：
- 会话一轮在用户目录里改了文件，仍然不记 `file_changes`，运行页 / 会话页也就不能按轮次撤销。多轮会话的 diff 和撤销范围要另定，不能直接套单次任务运行。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。

### 2026-11-20（续 2）：卸载时历史定义里用 JSON Unicode 转义的技能 id 也会保留（BUG）

- **问题**：卸载能力包时，技能清理要看历史任务 / 技能组合版本、工作流版本、工作流快照、会话绑定和仍可执行的提议里有没有点名这个技能。现行定义的引用检查（`mentionsAny`）已经能识别 JSON 把 id 写成 `\u005f` 这类转义（现行路径的测试也覆盖了），但历史扫描只用 `strings.Contains` 搜字面 id。一份只在旧版本里引用该技能、且把 id 转义写下的定义会漏掉：卸载会删掉技能注册，历史版本却还指着它。tidebot 自己的 `json.Marshal` 不会转义 id 里的字符，但导入或其它写入的 JSON 可以。提示词里常见的 `\u003c` / `\u0026`（`<` / `&`）本来就不会被当成 id。
- **改法**（`internal/capability/uninstall_cleanup.go`）：历史扫描改走和现行引用同一套 `mentionsAny` 门槛，再解析 JSON 叶子做精确比对；损坏的 JSON 仍按「可能含转义 id」失败封闭。现行定义的拦截没有改。
- 测试：`TestUninstallHistoryScanRetainsEscapedSkillID`（当前版本不提该技能、上一份定义把 id 全部写成 `\uXXXX`，卸载仍保留）；`TestUninstallHistoryScanIgnoresHTMLEscapesWithoutSkill`（只有提示词里的 HTML 转义，不保留）。原有子串误报、无关积压和 perf 测试照常。`go test ./internal/capability/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试 `go test -race -count=3` 通过，整包 `-race -count=1` 通过。
- 截图：未拍——没有界面改动。
- 耗时：不是性能改动。8 个候选技能 × 80 份无关的 32 KB 定义，一次扫描仍约 2.5–2.8 ms（对照旧的按技能全量解析约 40 ms）。

**心得**：两条路径都在同一份 JSON 里找技能 id，门槛却不一致。字面包含过不了 JSON 转义；现行检查已经处理了 `\u00`，历史扫描只要复用，不必再写一套。

**后续想法**：
- 会话一轮在用户目录里改了文件，仍然不记 `file_changes`，运行页 / 会话页也就不能按轮次撤销。多轮会话的 diff 和撤销范围要另定，不能直接套单次任务运行。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。

### 2026-11-20（续 3）：设置关于页的更新说明显示纯文本，演示工作区放到 home 外（BUG）

- **问题**：设置 › 关于里，可用更新的说明把 `last.notes` 原样塞进 `<pre class="changelog">`，Markdown 标记（标题、列表、加粗、链接）会直接露出来。通知摘要那边已经用 `notesPlain()` 剥掉这些标记。另外，`scripts/demo-webui.sh` 把演示工作区建在 `$H/ws`（tidebot home 里面），应用会按内部目录拒绝，演示任务建不出来，周发版拍 README 截图也会受影响。这两处修复原先已经写在失败的 v0.2.9 发版工作区里，但当时没有合入 main，也没有打出标签或发布。
- **改法**（`internal/webui/src/settings-security.js`、打包后的 `internal/webui/static/app.js`、`scripts/demo-webui.sh`）：关于页改为 `esc(notesPlain(last.notes))`，源文件与打包文件保持同步。演示脚本把工作区改到 `$H-ws`（home 的同级目录），创建任务时用这个路径。未提交的发版说明、README 和版本号仍留在 `/workspace/tidebot`，本轮不发版，以便之后重试发版时能带上这两处已经在 main 上的修复。
- 测试：`TestNotesSummary` 增加断言，静态资源里必须出现 `esc(notesPlain(last.notes))`。`go test ./internal/webui/` 通过（含该断言）；`go vet`（含 GOOS=windows/darwin）通过；`go test -race -count=3 ./internal/webui/ -run TestNotesSummary` 通过。演示脚本已核对：不再使用 `$H/ws`，默认及自定义 home 下 `$H-ws` 都不是 home 的子目录。
- 截图：未拍——有界面改动（设置 › 关于的更新说明由原始 Markdown 改为纯文本），本轮无法驱动浏览器，未另拍截图。
- 耗时：不是性能改动。

**心得**：更新通知和关于页展示的是同一份 release notes，剥离 Markdown 的方法却不一致。关于页用已经有的 `notesPlain` 即可，不必再写一套。演示数据的工作区也要落在应用现在接受的位置，不能还按旧规则建在 home 里面。

**后续想法**：
- 会话一轮在用户目录里改了文件，仍然不记 `file_changes`，运行页 / 会话页也就不能按轮次撤销。多轮会话的 diff 和撤销范围要另定，不能直接套单次任务运行。
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。

### 2026-11-21：会话一轮改用户目录时记下改动的文件，可按轮次查看和撤销（BUG / 业务逻辑矛盾）

- **问题**（11-13 起、任务运行补上跟踪后一直列在后续想法）：运行对话框、工作流节点和任务运行在 git 工作树里会拍快照并写入 `file_changes` / `file_patch`，运行页可以看改了哪些文件并撤销。会话每一轮已经是一次普通运行（有自己的 run 行，也会在用户目录上占目录锁），却不挂 `changeTracker`。于是会话在用户目录里改完文件后，该轮运行详情没有「改动的文件」，也不能按轮次撤销。
- **改法**（`internal/app/chatsession.go`）：在同一条件（`mode != "read"`，且是用户自己的目录，不是会话临时目录、也不是 tidebot 家里的任务目录）下，给这一轮挂上同一套 `changeTracker`：开始前快照、结束后写入并清理。每一轮是一次独立运行，快照和记录都只覆盖这一轮；撤销仍走运行页已有的按次补丁（只回退本轮 hunk，其它轮次改过的文件会冲突并拒绝，不改任何文件）。前端不用改，打开该轮运行页即可看到改动列表和撤销。
- 测试：`TestChatTurnRecordsChangedFiles`（可修改 / 可执行都会记下本轮新增文件和补丁；两轮各写一个文件，撤销后一轮不影响前一轮，再撤销前一轮；快照事后清掉）；`TestChatTurnSkipsChangeTracking`（只读、非 git 目录、空白会话的临时目录即使是 git 仓库、任务在 tidebot 家里的默认目录仍不记）。`go test ./internal/app/`、`go vet`（含 GOOS=windows/darwin）通过；上述相关测试与已有 `TestEditRunRecordsChangedFiles`、`TestTaskRunRecordsChangedFiles`、`TestUndoRunChanges`、`TestChatTurnFreesBeforeIdle` `go test -race -count=3` 通过；整包 `go test -race -count=1 ./internal/app/` 通过。
- 截图：未拍——改动发生在会话轮次收尾写入，界面沿用已有的运行详情「改动的文件」；会话页本身仍是打开该轮运行页再撤销，没有新的界面。
- 耗时：不是性能改动。快照范围与运行对话框、任务运行相同，只在用户 git 目录的可修改 / 可执行轮次上发生。

**心得**：每一轮已经是一次普通运行，按轮次记录和撤销就是「每次运行自己的补丁」，不必再做会话级的总 diff。目录锁可以覆盖 tidebot 家里的任务目录（多路同时改同一目录），改动跟踪的范围仍应只对用户自己的目录。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话页的轮次卡片还没有改动摘要或撤销入口，要看或撤销这一轮改过的文件，需要打开该轮的运行页。若要在会话时间线里直接看、直接撤，需要把该轮的 `file_changes` 摘要带到 `turn_list`（指纹也要算上）。
- 已经积累的空会话（`origin='chat'`、0 轮、无提议、无绑定、超过 N 天）可以考虑纳入数据保留清理；要先确认不会误删用户刻意留着的空白会话。

### 2026-11-21（续）：会话轮次卡片直接显示改动摘要并可撤销（BUG / 业务逻辑矛盾）

- **问题**（上一轮补上会话按轮次记录 `file_changes` 后留下的 UI 缺口）：会话时间线的轮次卡片没有改动摘要或撤销入口，要看或撤销这一轮改过的文件，必须再打开该轮运行页。记录已经在，入口却不在会话里。
- **改法**：`GetChatSession` 给 `turn_list` 带上与运行列表相同的改动摘要（文件数、+/− 行、是否已撤销 / 部分撤销、补丁是否被截断），不带文件列表。`ChatSessionSig` 把这些字段算进指纹，会话页 1.5 秒轮询在撤销后会刷新。轮次卡片（会话页和运行页续聊共用 `rcTurnHtml`）在头栏显示紧凑徽章（点开该轮运行页并滚到改动列表）和撤销 / 恢复图标按钮；确认框沿用运行页的应用内对话框和同一套 `/api/runs/{id}/undo-changes`。补丁被截断时按钮禁用并说明原因；进行中的轮次不显示。1024 窄宽度下头栏允许折行。
- 测试：`TestChatSessionTurnChangeSummary`（可修改 / 可执行会带上摘要和撤销状态；只读、无效 JSON、空记录、已删运行都没有摘要）；`TestChatSessionSigTracksDetail` 增加记下改动和撤销两步。前端：`TestRunChatUI`（徽章、撤销 / 恢复 / 撤销剩余、截断禁用、零文件和进行中不显示、异常 run id 不链接）；`TestChatPageUI` 会话线程也会画出徽章和撤销。`go test ./internal/app/ ./internal/webui/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。
- 截图：需要——会话页 `#/chat/<id>`（中英界面各一张），选一个在用户 git 目录里改过文件的轮次，卡片头栏应有改动徽章和撤销按钮；点撤销应弹出应用内确认框。本执行器没有浏览器/桌面控制权，未拍。
- 耗时：不是性能改动。摘要用 SQL 从 `file_changes` 抽出计数，不把文件列表或补丁装进 `turn_list`。

**心得**：每一轮已经是一次普通运行，会话时间线只要复用运行列表的摘要和运行页的撤销接口，不必再做一套会话级 diff。指纹必须把撤销状态算进去，否则轮询会继续拿旧卡片、按钮也不会变成「恢复改动」。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 已经积累的空会话（`origin='chat'`、0 轮、无提议、无绑定、超过 N 天）可以考虑纳入数据保留清理；要先确认不会误删用户刻意留着的空白会话。

### 2026-11-21（续 2）：会话轮次撤销前先预检并标出已改动的文件（BUG）

- **问题**（上一轮在轮次卡片上加上撤销后留下的缺口）：运行页在画出改动卡片和窗口重新回到前台时会先走 `GET /api/runs/{id}/undo-check`（`git apply --check`，不写盘），把运行之后又改过的文件打上「已改动」、并把会失败的撤销按钮标灰。会话时间线只有徽章和整体撤销按钮，点下去才调用 `undo-changes`，冲突要等接口拒绝后才知道。若在每次 1.5 秒轮询里对每个有改动的轮次都预检，会把 git check 打得很重。
- **改法**：复用同一套 undo-check 接口，不新加 API。指针移到撤销按钮（悬停 / 聚焦）或点击时才检查：冲突时按钮标灰，头栏加上与运行页相同的「已改动」标记（提示里带上文件名）；点撤销后会再拉一次新鲜结果，应用内确认框正文列出这些文件，无法整体撤销时确定按钮禁用（不能提交）。恢复改动若预检失败则 toast 说明，不直接 POST。检查结果短缓存，轮询重绘卡片时只恢复标记、不发请求；窗口重新聚焦后下次悬停或点击再查。检查失败时回退为原来的确认再提交。
- 测试：新增 `TestChatUndoCheckUI`（冲突时按钮标灰并打标、文件名以文本进入提示和确认框、busy / none / 已禁用按钮的处理、点击先走 undo-check 且确认框 OK 禁用、点击必再查、恢复冲突只 toast、检查失败仍出普通确认、从缓存恢复不发请求；轮询 `load()` 不含 undo-check）。`TestRunChatUI` 增加接口与事件断言；`TestChatPollSkipsUnchanged` 为抽出的 `paint` 补上桩。`go test ./internal/webui/ ./internal/app/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。
- 截图：需要——会话页 `#/chat/<id>`（中英界面各一张），选一个之后文件又被改过、本轮补丁已对不上的轮次：先悬停或点击撤销，头栏应出现「已改动」标记、撤销按钮标灰；再点撤销，应用内确认框应写出冲突文件且确定不可用。本执行器没有浏览器/桌面控制权，未拍。
- 耗时：不是性能改动。预检按按钮按需触发，不随会话轮询放大。

**心得**：会话卡片没有逐文件列表，预检结果只能落在按钮、头栏标记和确认框上；确定按钮在会失败时禁用，比点下去再被接口拒绝更早说明原因。检查必须离开轮询：只在用户碰到那个按钮时才问，和 cline 在「用到 Restore 时再查可用性」是同一思路。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话轮次卡片仍然只能整体撤销；要单独撤销某一个已改动以外的文件，还是得打开该轮运行页。若要在时间线上也提供按文件撤销，需要把文件列表带到卡片或确认框里，并处理部分撤销后的摘要刷新。

### 2026-11-21（续 3）：超过日志保留期且从未用过的空会话会自动清理（资源占用）

- **问题**（11-17 起一直列在后续想法）：点「新会话」就会留下一行 `origin='chat'` 的空白会话。数据保留已经会清闲置转录和临时工作目录，但会话行、列表里的空卡片一直留着。用户没有刻意保留的空会话会越积越多。
- **改法**：沿用「设置 › 数据」里的运行日志保留天数（默认 30 天，0 = 永久保留），在同一套清理（每 6 小时自动，或点「立即清理」）里删除同时满足以下条件的空会话：`origin='chat'`、0 轮（计数和 `chat_session_turns` 都为空）、没有标题、没有自己的工作目录、没有技能/能力绑定（含会话默认能力）、没有能力提议、磁盘上没有技能草稿、没有 `claude_session_id` 和花费，且 `created_at`、`updated_at` 都已超过保留期、状态为 idle。起过名字、绑过技能或能力、有草稿、从运行续聊、改过权限档（会更新 `updated_at`）的会话都会保留。删除前会再预检一遍，避免清理过程中刚开始用的会话被删。设置文案、预览和确认框会说明这一点；只有空会话、没有过期文件时也可以点「立即清理」。
- 测试：`TestEmptyChatSessionRetention`（过期空会话会进预览并删除，带文件夹一并去掉；标题/续聊/运行中/工作目录/绑定/轮次/花费/Claude 会话/草稿/提议/新近改动/LogDays=0 全部保留）；`TestEmptyChatSessionRetentionRechecks`（列出之后改了标题或补了轮次则不删）；`TestEmptyChatSessionRetentionKeepsDefaultBindings`（经 API 新建的空白会话、无默认绑定时才符合条件）；`TestCleanupRecordsEmptyChatSessions`（自动清理会记入上次清理）。`TestStorageEmptyChatCleanupUI` 检查设置页文案和预览接线。`go test ./internal/app/ ./internal/webui/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。
- 截图：需要——设置 › 数据（中英界面各一张），日志保留说明和「立即清理」预览应提到未使用的空会话。本执行器没有浏览器/桌面控制权，未拍。
- 耗时：不是性能改动。每轮最多删 200 条，大堆积分几次清完。

**心得**：空会话能不能删，不能只看「0 轮 + 过期」。标题、绑定、草稿、工作目录和「从运行续聊」都是用户在保留它的信号；改权限档会刷新 `updated_at`，所以最近还在调整的也不会被清掉。列表只读不会碰 `updated_at`，所以单纯一直挂在列表里、从未命名也从未用过的，到期仍会清理。

**参考**：沿用已有数据保留（Uptime Kuma `server/jobs/clear-old-data.js` 的「保留 N 天，0 = 永久」），把同一期限从闲置转录/临时目录扩到从未用过的空会话行。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话轮次卡片仍然只能整体撤销；要单独撤销某一个已改动以外的文件，还是得打开该轮运行页。若要在时间线上也提供按文件撤销，需要把文件列表带到卡片或确认框里，并处理部分撤销后的摘要刷新。

### 2026-11-21（续 4）：设置 › 数据的用量条计入扩展占用的磁盘空间（资源占用 / 可见性）

- **问题**：设置 › 数据的用量条只算运行日志、产物、会话文件夹和转录、数据库和备份。扩展里的工具、运行时、环境、缓存和快照（往往比日志大得多）不在总数里。装过能力包之后，条上的「共 xx」会偏小，磁盘实际占用对不上。扩展页自己有一份用量和清理，但设置页看不出来。
- **改法**：`StorageUsage` 增加 `capabilities` 分段，复用扩展页同一套测量：`CheckQuota`（工具 / 运行时 / 环境 / 缓存，带目录 mtime 缓存，不持有数据库）和 `SnapshotUsage`（快照）。测量失败只记日志，不影响其他分段。「立即清理」仍不删除扩展文件，文案指向扩展页清理。用量条、图例、说明和提示按界面语言显示分项。
- 测试：`TestStorageUsageIncludesCapabilities`（工具、运行时、环境、缓存、快照计入分段和总数；二次调用命中配额缓存）；原 `TestStorageUsageIncludesSessionsAndTranscripts` 的合计含新分段。`TestStorageSessionsUsageUI` 检查用量条分段、提示文案和中英说明。`go test ./internal/app/ ./internal/webui/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。本机夹具：未计入扩展时 1 763 276 字节，计入后 1 901 516 字节（扩展 135 KiB 漏计）；配额缓存命中后第二次 `StorageUsage` 约 292 µs。
- 截图：需要——设置 › 数据（中英界面各一张），用量条和图例应出现「扩展 / Extensions」分段。本执行器没有浏览器/桌面控制权，未拍。
- 耗时：冷启动会走一遍扩展目录（与打开扩展页用量相同）；目录未变时走缓存，不再整棵树。

**心得**：设置页的「一共用了多少」必须和数据目录里真正占空间的大头对齐。扩展已经有单独的用量和清理，但不能因此从总数里消失，否则用户会以为问题出在日志或数据库。测量要复用已有缓存、且不能占着数据库写锁走树。

**参考**：沿用设置 › 数据用量条（Uptime Kuma `server/jobs/clear-old-data.js` 一类「看得到占用、按类展示」），把扩展页已有的 `CheckQuota` / `SnapshotUsage`（`internal/capability/managed/storage.go`、`internal/app/capability_storage.go`）接到同一条上，避免再扫一遍。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- `workflow_runs` 的按保留期清理其实在 2026-11-07 已经做了（已结束 90 天，软删工作流 7 天）；还没做的是把保留天数放到「设置 › 数据」里可配。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话轮次卡片仍然只能整体撤销；要单独撤销某一个已改动以外的文件，还是得打开该轮运行页。若要在时间线上也提供按文件撤销，需要把文件列表带到卡片或确认框里，并处理部分撤销后的摘要刷新。
- 设置 › 数据的用量条仍未计入技能仓库克隆（`<data>/skill-repositories`）、技能暂存（`skillstage`）以及运行过程中的临时目录（`runsnap`、`run-mcp`、`run-work` 等）。这些通常比扩展小，或用完即删；若以后发现偏差，可以再加「其他」分段。

### 2026-11-21（续 5）：设置 › 数据可配置工作流运行保留天数（资源占用）

这是 2026-11-21 20:00 Asia/Shanghai 的 4 小时优化。

- **问题**（2026-11-07 起一直搁着）：`workflow_runs` 清理已经有了（已结束 90 天，软删工作流 7 天），但保留天数写死在 `rowprune.go`，不能像运行日志 / 产物那样在「设置 › 数据」里改。默认 90 天对多数人合适，想永久保留或缩短只能改代码。
- **改法**：`RetentionPolicy` 增加 `WorkflowRunDays`（json `workflow_run_days`），默认仍是 90，0 表示永久保留，校验 0..3650，和 `LogDays` / `ArtifactDays` 同一套部分更新与回退。`pruneRows` 接收策略：已结束的工作流执行按这个天数删（排队中 / 进行中不动）；软删工作流的 7 天回收改为 `min(7, N)`，不再比正式保留期更长；`N=0` 时工作流相关规则全部跳过（含软删的执行、版本、绑定和空壳）。登录记录、通知、预算事件、能力提议的固定规则不变。设置 › 数据在日志 / 产物旁加一项，自动清理和「立即清理」都用新设置。
- 测试：`TestStorageSettingsValidateAndPersist` 覆盖 0 / 默认 90 / 3650、拒绝 -1 和 5000、只改这一项、旧存档缺字段仍是 90 天；`TestStorageGetIncludesWorkflowRunDaysDefault` 确认 `storage.get` 的 policy / defaults。`TestPruneWorkflowRunsHonorsRetentionPolicy`（N=3 删掉超期已结束执行并按 min(7,3) 回收软删空壳，较新的和排队 / 进行中保留；N=10 时软删仍按 7 天；N=0 不删任何工作流行，其他表照常清）；`TestCleanupHonorsWorkflowRunDaysSetting` 确认自动清理读已存设置。原 `TestPruneRowsKeepsRecentAndQueued`、`TestPruneWorkflowRunsReclaimsNodeOutput` 等在默认 90/7 下仍通过。`TestStorageWorkflowRunDaysUI` 核对控件和中英文案。`go test ./internal/app/ ./internal/webui/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。
- 截图：需要——设置 › 数据（中英界面各一张），日志 / 产物保留旁应出现「工作流运行保留 / Keep workflow history」，默认 90 天。本执行器没有浏览器/桌面控制权，未拍。
- 耗时：不是性能改动。清理路径与原来相同，只是工作流规则改读设置。

**心得**：已经在跑的清理如果用户看不见、也改不了，就会一直留在待办里。保留期一旦可配，0 必须真的表示永久，连「软删后一周再回收」也不能再走，否则用户以为留下的历史会被提前清掉。软删宽限期可以继续短于正式保留期，但不能比它更长，所以用 `min(7, N)`，不必再加一个设置项。

**参考**：沿用设置 › 数据里运行日志 / 产物的保留天数（Uptime Kuma `server/jobs/clear-old-data.js`：保留 N 天，0 = 永久），接到已有的 `rowprune.go` 批删，不另做一套清理。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话轮次卡片仍然只能整体撤销；要单独撤销某一个已改动以外的文件，还是得打开该轮运行页。若要在时间线上也提供按文件撤销，需要把文件列表带到卡片或确认框里，并处理部分撤销后的摘要刷新。
- 设置 › 数据的用量条仍未计入技能仓库克隆（`<data>/skill-repositories`）、技能暂存（`skillstage`）以及运行过程中的临时目录（`runsnap`、`run-mcp`、`run-work` 等）。这些通常比扩展小，或用完即删；若以后发现偏差，可以再加「其他」分段。
- 「立即清理」的预览仍只统计将删除的文件和空会话，不会预先列出将删除多少条工作流运行；行数要等清理完成后才出现在结果里。软删工作流的 7 天宽限期也没有单独的设置项，只是不超过用户选定的保留天数。

### 2026-11-21（续 6）：「立即清理」预览会列出将删除的工作流运行等行记录（BUG）

这是 2026-11-21 23:45 / 2026-11-22 00:00 Asia/Shanghai 的 4 小时优化。

- **问题**：`workflow_run_days` 可配之后，自动清理和「立即清理」都会按策略删掉过期的已结束工作流运行，以及登录记录、过期通知等行。但设置 › 数据的预览只统计将删除的文件和空会话。行数要等清理完成后才出现在 toast / 上次清理里。若只有行记录到期、没有文件或空会话，清理按钮会被禁用，用户没法手动清，尽管定时清理会删它们。
- **改法**：`StorageView.Preview` 增加 `rows`。`previewPruneRows` 用与 `rowRules` + `workflowRowRules` 相同的保留截止和匹配条件做 `COUNT`（不执行 `DELETE`）。`WorkflowRunDays=0` 时工作流相关规则不计入；排队中 / 进行中的工作流执行不计入；软删回收仍按 `min(7, N)`。同一表上重叠规则用 `UNION` 去重（例如同时命中 30 天已读通知和 180 天通知的一行只计一次）。预览统计全部匹配行，不受单次 `pruneBatch×pruneMaxBatches`（每表每轮最多 10 万行）上限限制：积压很大时可能要多轮才能删完，确认框显示剩余总数，清理后的 toast 仍报告本轮实际删除数。软删工作流的版本 / 绑定 / 空壳若会在同一轮里因前面先删掉执行而变为可回收，预览也计入，与 `pruneRows` 本轮结果一致。副标题和确认框在只有行记录、或与文件 / 空会话同时存在时都会提到条数；只有行记录到期时清理按钮也可点。仍只用应用内 `confirmDialog`。
- 测试：`TestStorageUsagePreviewPruneRows`（N=3 预览与删除数一致且预览不删数据，含按 `min(7,3)` 回收的软删空壳，默认 90 天只预览超期登录记录；N=10 时软删仍按 7 天；N=0 只预览其他表、不计入工作流行）；`TestStorageGetPreviewWhenOnlyRows`（无文件、无空会话时 `storage.get` 的 `preview.rows>0`，进行中 / 排队中的执行不计）；`TestPreviewPruneRowsDoesNotDoubleCountOverlaps`。`TestStorageCleanupPreviewRowsUI` 核对按钮在只有行记录时可用、副标题和确认文案含 `{r}`、中英键齐全。`go test ./internal/app/ ./internal/webui/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。
- 截图：需要——设置 › 数据（中英界面各一张），「立即清理」副标题或确认框应出现将删除的历史记录条数。本执行器没有浏览器/桌面控制权，未拍。
- 耗时：不是性能改动。预览是按已有规则做的廉价 `COUNT`，不加写锁。

**心得**：预览如果只报文件和会话，清理按钮的启用条件也会漏掉「只有行记录可删」的情况，用户看见的和自动清理实际会做的就不一样。预览数字必须和 `pruneRows` 用同一套条件，还要处理同一轮里先删执行、后回收软删空壳的顺序，否则确认框会少计。条数按全部剩余匹配行显示，比按本轮上限截断更老实：清完若还有积压，按钮仍可用。

**参考**：沿用设置 › 数据里文件 / 空会话的预览方式（先预览再确认，不另做一套清理入口）。行删除规则仍是已有的 `rowprune.go`，与 Uptime Kuma `server/jobs/clear-old-data.js`（保留 N 天，0 = 永久）同一思路。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 版本内容（任务 / 工作流定义的 `workspace_dir`）是不可变的、按哈希去重，没有改；换机恢复后可以在恢复后列出「目录不存在的任务」提示一次。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话轮次卡片仍然只能整体撤销；要单独撤销某一个已改动以外的文件，还是得打开该轮运行页。若要在时间线上也提供按文件撤销，需要把文件列表带到卡片或确认框里，并处理部分撤销后的摘要刷新。
- 设置 › 数据的用量条仍未计入技能仓库克隆（`<data>/skill-repositories`）、技能暂存（`skillstage`）以及运行过程中的临时目录（`runsnap`、`run-mcp`、`run-work` 等）。这些通常比扩展小，或用完即删；若以后发现偏差，可以再加「其他」分段。
- 软删工作流的 7 天宽限期也没有单独的设置项，只是不超过用户选定的保留天数。


### 2026-11-22：设置 › 数据的用量条计入技能仓库、技能暂存和运行临时目录

这是 2026-11-22 03:45 Asia/Shanghai 的 4 小时优化。

- **问题**：设置 › 数据的用量条在上一轮已经计入扩展（工具、运行时、环境、缓存和快照），但仍漏掉技能仓库克隆（`<data>/skill-repositories`）、技能暂存（`skillstage`）和运行过程中的临时目录（`runsnap`、`run-mcp`、`run-work`，以及同类的 `run-sandbox`）。装过远程技能仓库或运行留下暂存/快照时，条上的「共 xx」会偏小，和数据目录对不上。这些目录通常比扩展小，或用完即删，但不代表可以在总数里消失。
- **改法**：`StorageUsage` 增加 `other`（其他）分段。按已有的 `dirSize` 分别统计技能仓库、技能暂存、运行临时目录（含 `run-sandbox`），并把数据目录顶层里尚未被其他分段计入的剩余项记入 `rest`（例如 `dependency-check`）。运行日志、产物、会话文件夹、`claude-config` 里已计入会话的转录、扩展目录和数据库文件（含 WAL / SHM / journal）全部排除，避免重复计算。备份仍在数据目录外，不进这一段。「立即清理」仍不删除这些树：暂存和运行临时目录在运行结束或启动时清理，技能仓库在技能仓库页管理。用量条、图例和提示按界面语言显示分项（技能仓库 / 技能暂存 / 运行临时目录 / 其余），颜色用已有的 `--hue-orange`，石墨 / 潮汐 / 午夜都已定义。
- 测试：`TestStorageUsageIncludesOther`（仓库 48 KiB、暂存 16 KiB、运行临时 34 KiB、其余 6 KiB 计入分段和总数；`tools` / `chat-sessions` / `artifacts` / 运行日志仍留在原来的分段，不进「其他」）；原会话和扩展合计测试也带上新分段。`TestStorageSessionsUsageUI` 检查用量条分段、提示文案和中英说明。`go test ./internal/app/ ./internal/webui/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。本机夹具：未计入「其他」时 1,809,356 字节，计入后 1,915,852 字节（其他 104 KiB 漏计：技能仓库 48 KiB、暂存 16 KiB、运行临时 34 KiB、其余 6 KiB）。
- 截图：需要——设置 › 数据（中英界面各一张），用量条和图例应出现「其他 / Other」分段。本执行器没有浏览器/桌面控制权，未拍。演示：在数据目录放入非空的 `skill-repositories`、`skillstage` 或运行临时目录后打开该页即可看到橙色分段。
- 耗时：不是性能改动。只额外走这几棵本来就不大的目录，不持有数据库写锁。

**心得**：用量条要回答的是「数据目录现在到底占了多少」。已经单独管理的扩展、技能仓库，不能因为有自己的页面就从总数里消失；运行期的暂存和快照用完会删，崩溃或进行中的运行却会留下，条上没它们用户会对不上磁盘。新分段必须明确排除已经在别的段里的路径，否则总数会偏大，比漏计更难解释。

**参考**：沿用设置 › 数据用量条已有分段方式（cc29792 计入扩展；Uptime Kuma `server/jobs/clear-old-data.js` 一类「看得到占用、按类展示」），把数据目录里尚未入条的树接到同一条上，不另做清理入口。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话轮次卡片仍然只能整体撤销；要单独撤销某一个已改动以外的文件，还是得打开该轮运行页。若要在时间线上也提供按文件撤销，需要把文件列表带到卡片或确认框里，并处理部分撤销后的摘要刷新。
- 软删工作流的 7 天宽限期也没有单独的设置项，只是不超过用户选定的保留天数。
- `claude-config` 里除已计入会话分段的转录以外的文件（隔离运行留下的配置等）仍未单独计入，避免和会话分段重复。若以后这部分明显变大，可以把差额补进「其他」。

### 2026-11-22（续）：换机恢复备份后，列出工作目录不在这台电脑上的任务并提示一次

这是 2026-11-22 08:00 Asia/Shanghai 的 4 小时优化。

- **问题**：`agentd restore` 会把旧 tidebot home / 数据目录里的路径改到新位置，但用户自己选的工作目录本来就不在安装目录里，版本内容又按哈希去重、不可改写，所以这些路径会原样留下来。换机后目录往往不在，任务却还会按这个路径跑（没有目录时第一次运行还会去创建）。之前一直把「恢复后列出这些任务、提示一次」放在后续想法里。
- **改法**：恢复成功后在 `settings` 里记下 `restore.missing_workspaces=pending`（同一台电脑、home 路径没变也会记，因为用户目录同样不会被改写）。登录后 WebUI 请求 `GET /api/tasks/missing-workspaces`：只在待提示时扫描当前任务（归档除外），工作目录的取法和运行一样（当前版本非空就用版本里的，否则用任务行）；空目录和已经落到新 home 里的默认目录不列入（第一次运行会创建）；其余路径若不存在或不是目录，就在应用内对话框里按界面语言列出任务名和路径，点任务打开详情，点「知道了」后不再出现。本次关掉对话框但没点「知道了」，下次打开还会出现。列表为空则自动取消待提示。不改版本内容。
- 测试：`TestMissingWorkspacesAPI`（未恢复不提示；缺目录的任务列入、默认/已存在/home 内/已归档不列入；当前版本的目录优先；扫描和关闭都不改版本；关闭后不再出现；目录都在时 GET 自行取消待提示；无 CSRF 的 POST 拒绝）；`TestMissingWorkspacesUI`（中英文案、转义、应用内对话框、无原生弹窗）；`TestRestoreRemapsPathsFromAnotherMachine` 和 `TestRestoreMarksMissingWorkspaceNoticeWhenHomeUnchanged` 确认恢复后会记下待提示。`go test ./internal/app/ ./internal/webui/`、`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过；相关测试 `go test -race -count=3` 通过。
- 截图：需要——恢复后首次打开的提示对话框（中英界面各一张）。本执行器没有浏览器/桌面控制权，未拍。演示：换机恢复一份带自定义工作目录的备份后登录，或在设置里留下 pending 后刷新即可看到。
- 耗时：不是性能改动。只在恢复后待提示时对当前任务各做一次 `Stat`，不持有数据库写锁。

**心得**：安装目录里的路径可以在恢复时改写，用户自己的项目目录不能。版本按内容去重，更不能在恢复时改历史。要让用户自己选新目录，就得在恢复后把「现在会用到、但这里没有」的路径一次性说清楚；提示不能每打开都跳出来，也不能在目录其实都在时还挡一次。

**参考**：本仓库 2026-11-14 起的换机恢复路径改写（`internal/app/backup_paths.go`，明确不改版本内容）；一次性说明沿用设置花费页的不限额提示（`internal/tasksvc/unlimited_notice.go`）和首次使用说明的应用内对话框（Uptime Kuma `src/components/Confirm.vue` 同类做法，不抄代码）。

**后续想法**：
- 会话本身还没有推理强度选择器，只能沿用源运行的值；从空白会话存为任务、以及运行对话框新开一次运行，仍是「默认」。若要在会话或运行对话框里改强度，需要像权限档那样加一档设置。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做。
- 草稿起点落后时可以提供「把当前版本的改动合进草稿」（三方合并 SKILL.md），现在只能提醒后替换或重新「改技能」。
- 一个会话仍只能有一份草稿。
- 依赖检查的 AI 报告正文（摘要其余部分、模型写的理由）仍按提示词用中文生成，英文界面里除稳定前缀外仍会看到这部分中文；若要整份报告跟界面语言走，需要改生成提示词或另做翻译，不能只靠展示层目录。
- 任务页「查看全部」节点运行仍跳到 `#/runs?task=`（全局运行列表），工作流运行没有对应的全局列表，只能看任务运行页或工作流自己的历史。
- 扫描的大头在中小仓库里仍是 `fetch`。可以考虑 `--filter=blob:none` 部分克隆，只按需拉要读的 blob，大仓库会省流量，但要先确认服务端支持，以及失败时怎么回退。
- 存储清理收集托管依赖引用时仍会读出全部 lock、校验 SHA-256 并解码完整 `Lock`。本轮实测 80 份共 5188 KB：哈希 + 完整解码 13.0 ms，只解码 `resolved` 11.0 ms（哈希约 4.8 ms 省不掉），暂不改；若以后 lock 更大再看。
- 会话轮次卡片仍然只能整体撤销；要单独撤销某一个已改动以外的文件，还是得打开该轮运行页。若要在时间线上也提供按文件撤销，需要把文件列表带到卡片或确认框里，并处理部分撤销后的摘要刷新。
- 软删工作流的 7 天宽限期也没有单独的设置项，只是不超过用户选定的保留天数。
- `claude-config` 里除已计入会话分段的转录以外的文件（隔离运行留下的配置等）仍未单独计入，避免和会话分段重复。若以后这部分明显变大，可以把差额补进「其他」。
- 工作流定义里用户自选的 `workspace_dir` 同样不会在恢复时改写；本轮只提示了任务。若工作流也会在换机后对不上目录，可以用同一套一次性说明补上。

### 2026-11-22（续）：运行对话框可以选推理强度，选技能时沿用它上次的强度

这是 2026-11-22 13:00 Asia/Shanghai 的 4 小时优化。

- **问题**：运行和会话会记下 `--effort`，任务表单也能选，但运行对话框没有选择器：新开一次运行只能是「默认」，「编辑后重跑」只是把源运行的值原样带过去，看不到也改不了。用户在运行里把技能调顺后存为任务，强度往往还是默认，要再去任务表单里补。
- **改法**：运行对话框「服务商」右侧（`rn-two` 原本空着的第二列）加「推理强度」下拉，选项与任务表单相同（默认（自动）/ 低 / 中 / 高，说明放 tooltip），两处共用新的 `effortOptions`。提交按下拉的值；「编辑后重跑」从源运行的值开始，改动会让「还原」出现，点「还原」恢复。`GET /api/runs/defaults?skill_id=` 新增 `effort`：该技能最近一次运行对话框运行（有无工作目录都算，走 `idx_runs_skill_created`）的强度，无效值或没有记录时为 `""`；不带技能时不返回。选技能时只在你没动过下拉、且不是「编辑后重跑」时自动填入，换到没有记录的技能会回到默认。不加任何默认限制，默认仍是不传 `--effort`。
- 测试：`TestRunDefaultsSkillEffort`（取同技能最新的运行对话框运行，忽略定时等其他来源和其他技能；无效值、无记录返回 `""`；不带技能不返回；查询走索引）；`TestRunDialogEffortPicker`（下拉、提交、还原、「已改动」判断、只填未动过的下拉、任务表单共用选项）；`TestRunDialogUI` 改为检查下拉从 `pre.effort` 开始。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`node --check`、`check-i18n.py` 通过。
- 截图：`/workspace/tidebot-shots/2026-11-22-1600-run-effort-{zh-CN,en}.png`（1024×655，石墨主题，headless Chrome + 演示数据；选中带历史的技能后下拉自动为「高」）。
- 耗时：不是性能改动。选技能时多一次按 `(skill_id, created_at)` 索引取一行的查询。

**心得**：一个已经记录、也能在任务里设置的参数，如果在最常用的入口里看不到，用户就只能靠事后补；「先在运行里调好，再存成任务」这条路上每个参数都应该能当场看见、当场改。自动填只在用户没碰过时生效，否则换技能会把手动选的值冲掉。

**参考**：沿用本对话框已有的「选技能填上次的目录 / 权限 / 服务商」做法（`handleRunDefaults`）；把推理强度放在发起对话的地方当场可改，参考 Open WebUI `src/lib/components/chat/Settings/Advanced/AdvancedParams.svelte` 里每次对话可调的 `reasoning_effort`（默认不传、由模型决定；只借思路，不抄代码）。

**后续想法**：
- 会话本身仍没有推理强度选择器，空白会话和从会话存为任务仍是「默认」；可以在会话输入框旁加同样的下拉，并在续轮时传给 `chatTurn`。
- 工作流节点的强度目前跟节点任务走，工作流编辑器里不单独显示；若用户需要按节点覆盖，再考虑。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。
- 工作流定义里用户自选的 `workspace_dir` 在换机恢复后仍不提示（任务已提示）。

### 2026-11-22（续）：会话输入框可以选推理强度，存为任务时带上

这是 2026-11-22 16:00 Asia/Shanghai 的 4 小时优化。

- **问题**：上一轮让运行对话框能选 `--effort`，但会话里还没有：每一轮都沿用源运行的值（`runEffort(origin_run_id)`），空白会话只能是「默认」，从会话「存为任务」也只能带源运行的值。「在会话里把技能调顺→采用→存为任务」这条主路径上，推理强度既看不到也改不了。
- **改法**：`chat_sessions` 加 `effort` 列（迁移 049，旧会话按源运行的有效值回填，空白会话、源运行已删或值无效的为 `""`）。建会话时可带 `effort`（不带＝沿用源运行；`""`＝默认），`PUT /api/chat-sessions/{id}/effort` 随时改（登录 + CSRF；运行中不能改，回 409 `busy`；值只接受 `""`/low/medium/high，坏值在 handler 就拒绝）。每一轮按会话的值传 `--effort`（`""` 不传），「存为任务」预填会话的值。输入框标签栏在权限档右边加一个小下拉（默认强度 / 低 / 中 / 高强度，紫色图标，说明放 tooltip），改动后 toast「下一轮生效」；未建会话前随创建请求一起发。默认仍不传 `--effort`，没有引入任何限制。
- **顺带**：标签栏的两个小下拉原本继承全局 `select` 的 34px 箭头留白，而且原生下拉按最长选项定宽，英文界面 1024 宽时加上新下拉会把「No web」压到「1 turns」上。改为 12px 小箭头 + 按当前选项文字宽度定宽（`rcFitSelect`，canvas 量字，WebKit/WebView2/Chrome 一致；字体晚到时再量一次），权限档下拉也有了可见的下拉箭头。
- 测试：`TestChatSessionSetEffort`（改强度后下一轮传新值、改回默认后不传、存为任务带会话值、建会话显式值覆盖源运行、空白会话带强度、坏值/不存在/运行中拒绝、库里无效值读作默认）；`TestChatSessionInheritsEffort`（不带强度建会话仍沿用源运行）；`TestChatSessionEffortBackfill`（049 回填）；`TestChatEffortAPI`（建会话带/不带/默认、PUT 四种值、坏 body 不到 app、GET 405、无 CSRF 403、busy 409、无 setter 404）；`TestChatEffortUI`（node 下渲染与选中、转义、标签顺序、运行页取会话或运行的值、接线、CSS、中英文案）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`node --check`、`check-i18n.py` 通过。另用 headless Chrome 实测：改下拉后会话 `effort` 变为 low；新建空白会话选「中」后发送，会话带 medium。
- 截图：`/workspace/tidebot-shots/2026-11-22-1600-session-effort-{zh-CN,en}.png`（1024×655，石墨主题，悬停显示 tooltip）、`2026-11-22-1600-session-effort-midnight-en.png`（午夜深色）。
- 耗时：不是性能改动。会话行多读一列；改强度是一条按主键的 UPDATE。

**心得**：会话是调技能的主场，凡是「存为任务」会带走的参数，都应在会话里当场可见、可改，否则存出来的任务和调的时候不一样。原生下拉按最长选项定宽，在紧凑标签栏里很容易把右侧挤出界，得按当前选项量宽。

**参考**：沿用本仓库会话权限档的做法（`SetChatMode`、`PUT …/mode`、运行中不可改）；在对话输入区就近调推理强度，参考 Open WebUI `src/lib/components/chat/MessageInput.svelte` 输入框旁的对话级设置与 `Settings/Advanced/AdvancedParams.svelte` 的 `reasoning_effort`（默认不传；只借思路，不抄代码）。

**后续想法**：
- 运行页（续聊框）在会话建立前显示的是运行的强度，建立后跟会话走；如果用户想在运行页就看到「这一轮实际用了什么强度」，可以在每轮卡片的 tooltip 里加上该轮运行记录的 `effort`。
- 工作流节点的强度仍跟节点任务走，编辑器里不单独显示。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿；工作流 `workspace_dir` 换机恢复后仍不提示。
- 本机 box 缺 `socat`，可执行命令档的会话发送会报「command sandbox unavailable」，截图时只能用可修改档；这是环境问题，不是回归。

### 2026-11-22（续）：换机恢复后的工作目录提示也列出工作流

这是 2026-11-22 20:00 Asia/Shanghai 的 4 小时优化。

- **问题**：上一轮（00f240c）恢复备份后只提示了工作目录不在这台电脑上的任务。工作流定义里用户自选的 `workspace_dir` 同样不会在恢复时改写（版本按内容存），而工作流没有「第一次运行再建」的默认目录，`prepareWorkflow` 会直接以 `not_found` 拒绝，用户只能等到点「运行」才发现。另外任务检查直接 `os.Stat` 原始路径，保存成 `~/proj` 的目录（运行时按 `ExpandHome` 展开）即使存在也会被误列。
- **改法**：`GET /api/tasks/missing-workspaces` 增加 `workflows`：未删除的工作流按当前版本定义的 `workspace_dir`（空则跳过），像运行一样展开 `~` 后不存在或不是目录就列入（名字、路径，按名字排序，最多 200 个）；只有工作流缺目录时也保持待提示，任务和工作流都不缺时才自动取消。任务检查改为同样先展开 `~`。对话框标题和说明改为「工作目录」通称，按「N 个任务 / N 个工作流」分两段列出（空段不显示，单复数分开），工作流链接到 `#/workflows/{id}`，点链接关闭对话框。不改任何定义或版本内容。
- 测试：`TestMissingWorkspacesWorkflows`（缺目录的工作流和 `~/nope` 列入；无目录、目录存在、`~/proj` 存在、已删除、旧版本缺但当前版本已改的不列入；只有工作流时仍 pending；版本定义未被改写；`~/proj` 任务不再误列；全部补齐后自动取消且 `workflows` 为空数组）；`TestMissingWorkspacesUI` 增加只有工作流、两段并存（任务在前）、链接与转义、单复数键的检查。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过。
- 截图：`/workspace/tidebot-shots/2026-11-22-2000-missing-ws-workflows-{zh-CN,en}.png`（1024×655，石墨主题，headless Chrome + 演示数据：2 个任务、1 个工作流的目录已删除）。
- 耗时：不是性能改动。只在恢复后待提示时多读一次工作流列表，并对有目录的工作流各做一次 `Stat`。

**心得**：「恢复后路径对不上」这类提示要覆盖所有保存了用户目录的实体，否则用户会以为提示里没列的都没事。检查目录是否存在必须和运行时取路径的方式完全一致（这里是 `~` 展开），否则会误报。

**参考**：沿用 00f240c 的一次性说明和应用内对话框（Uptime Kuma `src/components/Confirm.vue` 同类做法，只借思路）。

**后续想法**：
- 会话（`chat_sessions.workspace_dir`）在恢复时会按 home 改写，但用户自选目录同样可能不在；会话打开时已标红，暂不进这个对话框。
- 工作流库列表卡片上还看不出目录缺失（编辑器里已有目录检查）；若常见，可在卡片上加一个提示标签。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-23：会话每轮卡片显示该轮实际的推理强度，卡片头部的 tooltip 不再被裁掉（业务逻辑矛盾 / BUG）

这是 2026-11-23 00:00 Asia/Shanghai 的 4 小时优化。

- **问题**：会话的推理强度可以在轮与轮之间改（上一轮 129c60c），但时间线上每一轮只显示花费，看不出这一轮到底用的是什么强度；输入框下拉显示的是「下一轮」的值，用户回看调技能的过程时容易把两者混淆。顺带发现：回答卡片 `.rc-a` 有 `overflow: hidden`，头部所有向上弹出的 tooltip（花费、复制、撤销、改动徽标、打开运行）都被裁成卡片顶边的一道黑线，会话页和运行页续聊区都一样。
- **改法**：`GetChatSession` 的轮次查询多取 `runs.effort`，`ChatTurn` 增加 `effort`（不是 low/medium/high 的值、运行已删的都按「默认」，空值不输出）。花费的 tooltip 追加「推理强度：高 / 默认（自动）」；正在回答的轮次挂在「正在回答」标签上。运行记录已删的轮次不显示强度。`effort` 写入后不变，会话指纹不需要改。CSS 去掉 `.rc-a` 的 `overflow: hidden`，改由最后一个子元素（实时日志 / 回答 / 报错）自己圆角（12px − 1px 边框 = 11px）；头部间隔符右边的 tooltip 改为向左展开，避免在会话线程里撑出横向滚动。不引入任何限制。
- 测试：`TestChatTurnEffort`（两轮间改强度后每轮各报自己的值、第 0 轮为源运行的值、库里无效值读作默认、运行已删时为空）；`TestRunChatUI` 增加花费 tip 带强度、无值为默认、怪值不回显、进行中挂在「正在回答」上、运行已删不显示；`TestRunChatTurnTipsNotClipped`（`.rc-a` 不再有 overflow、最后子元素圆角、右侧 tip 向左、中英文案含 `{e}`）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过。另用 headless Chrome 实测：两轮分别为「高」「默认（自动）」，tooltip 完整显示，会话线程 `scrollWidth == clientWidth`（619/619，无横向滚动）。
- 截图：`/workspace/tidebot-shots/2026-11-23-0000-turn-effort-{zh-CN,en}.png`（1024×655，石墨主题，悬停花费显示该轮强度）。
- 耗时：不是性能改动。轮次查询多读一列。

**心得**：「之后可改」的会话级设置，历史里必须能看到每一轮当时的值，否则存为任务前回看调优过程会对不上。容器上的 `overflow: hidden` 只为圆角，代价是吞掉所有 CSS tooltip；圆角交给最后一个子元素更安全。

**参考**：Open WebUI `src/lib/components/chat/Messages/ResponseMessage.svelte` 在每条回答的信息 tooltip 里列出这一条的用量等元数据（只借思路，不抄代码）。

**后续想法**：
- 每轮 tooltip 还可以带上该轮实际的模型（`runs.model`），但模型可能在运行中才写入，需要一并进会话指纹。
- 其他带 `overflow: hidden` 的卡片里如果也有 `data-tip`，可能有同样的裁切；可以写一个 headless 检查遍历所有 tip 是否落在可见区域。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿；工作流库卡片上看不出目录缺失。

### 2026-11-23（续）：会话每轮卡片显示该轮实际用的提供商和模型，头部 tooltip 改为向下展开

这是 2026-11-23 04:00 Asia/Shanghai 的 4 小时优化。

- **问题**：上一轮在花费 tooltip 里加了每轮的推理强度，后续想法里留了「每轮还应带上实际的模型」。会话可以跨很长时间续聊，期间用户可能改了默认提供商或提供商的默认模型，时间线上却看不出每一轮是哪个模型答的，回看调技能的过程、决定「采用」和存为任务时容易对不上。另外 tooltip 变成三行后，最上面一轮向上弹出的 tooltip 会被会话线程的滚动容器裁掉顶边。
- **改法**：`GetChatSession` 的轮次查询多取 `runs.provider_name`、`runs.model`，`ChatTurn` 增加 `provider`、`model`（运行已删为空，不输出）。`runs.model` 在运行结束时会随 `UpdateRunFinish` 再写一次，所以两列一并加进 `ChatSessionSig` 的轮次指纹（`%q` 编码），轮询能看到变化。花费 tooltip 改为分行：「这一轮的花费 · 时间 / 推理强度：… / 模型：k3-256k（kimi-coding）」；没有模型名时显示「提供商默认模型」；正在回答的轮次同样挂在「正在回答」标签上；运行已删的轮次不显示。提供商名、模型名都经 `esc` 转义。CSS 让 `.rc-a-head` 里的 tooltip 向下展开（盖在回答正文上），不再被线程顶边裁掉。不引入任何限制。
- **测试**：`TestChatTurnModel`（每轮与运行行一致、改模型后指纹变化且详情更新、`model` 为 NULL 读作空、运行已删为空）；`TestRunChatUI` 增加花费 tip 带模型和提供商、无模型为「提供商默认」、怪值转义、运行已删不显示，原有强度断言改为分行格式；`TestRunChatTurnTipsNotClipped` 增加向下展开的规则和中英文 `rc.turn_model` 含 `{m}`/`{p}`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过。headless Chrome 实测：两轮 tooltip 中英文完整显示在卡片下方，会话线程 `scrollWidth == clientWidth`（619/619）。
- **截图**：`/workspace/tidebot-shots/2026-11-23-0400-turn-model-{zh-CN,en}.png`（1024×655，石墨主题，悬停第一轮花费）。
- **耗时**：不是性能改动。轮次查询和指纹查询各多读两列短文本。

**心得**：会话里「之后可变」的东西（强度、模型）都要按轮次从运行行读，而不是读会话当前值；只要列会在运行结束时再写一次，就必须进指纹，否则 1.5 s 轮询会一直回「未变化」。多行 tooltip 在滚动容器顶部要向下开。

**参考**：Open WebUI `src/lib/components/chat/Messages/ResponseMessage.svelte` 在每条回答头部标出这条回答所用的模型（只借思路，不抄代码）。

**后续想法**：
- 运行实际用到的模型可能不止一个（`modelUsage` 里的子代理 / 小模型），现在只显示启动时的主模型；若要列全，可以从 `cost_ledger` 按运行汇总模型名。
- 其他带 `overflow: hidden` 的卡片里如果也有 `data-tip`，可能有同样的裁切；可以写一个 headless 检查遍历所有 tip 是否落在可见区域。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿；工作流库卡片上看不出目录缺失。

### 2026-11-23（续）：工作流库卡片标出运行会被拒的工作目录

这是 2026-11-23 08:00 Asia/Shanghai 的 4 小时优化（两周「只做优化」窗口已过，进入通用改进）。

- **问题**：工作流的工作目录只在编辑器里有检查；换机恢复后的一次性提示关掉之后，或者目录后来被移走 / 删除、`~` 路径在这台机器上不存在、目录被换成文件或指进敏感目录时，工作流库的卡片看起来一切正常，要点了「运行」、在运行对话框里提交后才报「这个目录不存在」。定时任务跑这个工作流也会直接失败。
- **改法**：`GET /api/workflows` 和 `GET /api/workflows/{id}` 的每一项多一个 `workspace_problem`，用的是运行前 `prepareWorkflow` 同一套检查（`guard.ExpandHome` + `guard.CheckRunDir`：解析符号链接、拒绝敏感目录 / 根目录 / tidebot 自己的目录）。只 `Stat`，不建目录、不改已保存的定义；没设目录（每次运行用临时目录）或目录正常时不输出。卡片标题行在版本标签前显示红色小标签「目录：不存在」/「Folder: Not found」，原因、保存的路径和「运行前请编辑工作流，换一个目录」放进 tooltip；标签本身链接到编辑器。未知的问题代码回落到「不存在」文案，路径和名称都经 `esc` 转义。不加任何限制，运行按钮照旧可点（报错文案不变）。
- **测试**：`TestWorkflowListWorkspaceProblem`（无目录 / 存在 / `~/proj` 不标；已删、`~/nope` 为 `not_found`；文件为 `not_dir`；`~/.ssh` 为 `sensitive`；列表与单个 GET 一致；检查后缺的目录仍不存在）；`TestWorkflowCardWorkspacePill`（卡片调用、无原生弹窗、中英 `wf.ws_bad` 含 `{s}`、`wf.ws_bad_tip` 含 `{why}`/`{p}`、各问题代码都有文案；node 执行：无问题不出标签、链接和 class、转义、敏感目录文案、未知代码回落）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过。headless Chrome 1024×655：三张卡片 `scrollWidth == clientWidth`（392/392），页面无横向滚动；石墨 / 潮汐 / 午夜深色都正常。
- **截图**：`/workspace/tidebot-shots/2026-11-23-0800-wf-ws-missing-{zh-CN,en}.png`（1024×655，石墨主题，悬停标签显示 tooltip）、`…-tide-zh-CN.png`、`…-midnight-zh-CN.png`。
- **耗时**：不是性能改动。每个有目录的工作流在列表时多一次检查：目录存在约 64 µs（含敏感目录比对），缺失约 1.1 µs；100 个工作流最多约 6 ms。

**心得**：「之后才会失败」的状态应该在列表上就能看到，而且判断必须和运行前的检查是同一个函数，不然会出现卡片说没问题、运行却被拒（或反过来）。只读检查要能证明自己不留痕：测试里顺手确认缺的目录没有被建出来。

**参考**：GitHub Actions 的 workflow 列表会在被禁用 / 配置无效的 workflow 旁直接标出状态，而不是等触发时才报错（只借思路，不抄代码）。

**后续想法**：
- 任务列表的卡片同样看不出工作目录缺失（只有换机恢复后的一次性提示），可以复用这一字段的做法。
- 工作流库不会跟着文件系统变化自动刷新；目录补回来后要重新打开页面标签才消失。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿；带 `overflow: hidden` 的卡片里 `data-tip` 被裁切的 headless 检查仍未做。

### 2026-11-23（续 2）：任务列表标出工作目录有问题的任务

这是 2026-11-23 15:00（Australia/Sydney）的一轮优化，接上一轮「工作流库卡片标出运行会被拒的工作目录」的后续想法。

- **问题**：任务的工作目录只在保存和运行时检查（`runTaskTriggerOn` 里的 `guard.CheckPlannedDir`）。换机恢复后的一次性提示关掉以后，或者目录后来被删 / 移走、换成文件、换成指向 `~/.ssh` 的链接时，任务列表一切正常；手动或定时运行时才被拒绝。更隐蔽的是「跑过的任务目录被移走」：运行不会被拒，而是在原路径新建一个空目录再跑，结果和用户预期不符。
- **改法**：`GET /api/tasks` 每一行多一个 `workspace_problem`（只读，只 `Stat`，不建目录、不改版本）：
  - 与运行前同一个 `guard.CheckPlannedDir` 的问题代码（`not_dir`、`sensitive`、`contains_sensitive`、`internal`、`relative`、`root` 等）→ 运行会被拒，名称旁显示红色小标签「目录：不是目录 / 敏感目录…」。
  - `missing`：跑过的任务（`last_run_at` 非空）目录不在了 → 黄色小标签「目录：不存在」，tooltip 说明下次运行会新建空目录、项目搬了请编辑任务换目录。从没跑过、保存时就是「将新建」的路径不标，免得新任务一建好就报警。
  - tidebot 分配的默认目录（空目录字段、数据目录、`TaskWorkspace`）不检查，和运行时一致；工作流任务不标（目录在工作流定义里，工作流库卡片已经标出）。
  - 原因、保存的路径放进 tooltip；标签 `flex: none` 不被压扁，名称过长时由名称省略。未知代码回落到「不存在」文案，路径经 `esc` 转义；无原生弹窗，不加任何限制，「立即运行」照旧可点。
- **测试**：`TestTaskListWorkspaceProblem`（默认目录 / 正常 / 没跑过的将新建路径不标；跑过后删掉为 `missing`；换成文件为 `not_dir`；换成指向 `~/.ssh` 的链接为 `sensitive`，没有符号链接权限的 Windows 回落为不标；列表后缺的目录仍不存在）；`TestTaskRowWorkspacePill`（行里调用、无原生弹窗、中英文案占位符、各问题代码有文案；node 执行：无问题不出标签、黄 / 红两种 class、转义、未知代码回落）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过。headless Chrome 1024×655：页面无横向滚动（1024/1024），石墨 / 午夜、中英文都正常。
- **截图**：`/workspace/tidebot-shots/2026-11-23-1500-task-ws-pill-{zh-CN,en,midnight-zh-CN}.png`（悬停红色标签显示 tooltip）。
- **耗时**：不是性能改动。每个用自己目录的任务列表时多一次检查：目录正常约 66 µs、缺失约 74 µs（本机 benchmark），100 个任务约 7 ms。

**心得**：任务和工作流的目录语义不同——工作流缺目录直接拒绝，任务缺目录会被「好心」新建。所以任务这边要区分两种状态：会被拒（红）和会悄悄换成空目录（黄），后者只对跑过的任务有意义，否则每个「将新建」的新任务都会误报。

**参考**：沿用上一轮工作流库的 `workspace_problem` 做法；思路同 GitHub Actions workflow 列表在配置无效的条目旁直接标状态（只借思路，不抄代码）。

**后续想法**：
- 任务详情页目录一栏还没有同样的标记；工作流任务可以在任务行上转述它所用工作流的目录问题。
- 列表不会随文件系统变化自动刷新，目录补回来后要重新打开页面。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-23（续 3）：任务详情页和工作流任务也标出工作目录问题

这是 2026-11-23 19:00（Australia/Sydney）的一轮优化，接上一轮「任务列表标出工作目录有问题的任务」的后续想法。

- **问题**：上一轮只在任务列表行上标出目录问题。从通知、按钮或链接直接进任务详情时，概览里的「工作目录」一栏照样只显示路径，看不出下次运行会被拒或会在空目录里跑。工作流任务在列表和详情里都不标：它跑的是所选工作流版本里保存的目录，固定在旧版本时，即使工作流库卡片（只看当前版本）没有标红，任务的运行也会因为旧版本的目录不在而被拒。
- **改法**：
  - `GET /api/tasks/{id}` 也带 `workspace_problem`，和列表同一套判定，并且在空目录换成默认目录之前对保存的路径检查（默认目录照旧不标）。详情回答没有 `last_run_at`，「跑过才算 missing」改为只在目录确实不在时才用 `SELECT EXISTS(SELECT 1 FROM runs WHERE task_id=?)`（走 `idx_runs_task_created`）查一次。
  - 工作流任务（列表和详情）：按任务固定的版本（跟随当前版本时取当前版本）读工作流定义，用工作流运行同一个 `guard.CheckRunDir` 检查其中的目录，有问题时带 `workspace_problem` 和 `workflow_workspace`（该目录）。列表里按「工作流 id@版本」缓存，多个任务共用一个工作流只读一次；工作流已删或版本不在则不标（详情页已显示「工作流已删除」）。
  - 前端复用 `taskWsPill`：普通任务的标签放在详情「工作目录」路径旁；工作流任务的标签放在「工作流」一栏的版本标签后，tooltip 用工作流库同一句「运行前请编辑工作流，换一个目录」并列出工作流的目录。只读，不建目录、不改定义；无原生弹窗，不加任何限制。
- **测试**：`TestTaskDetailWorkspaceProblem`（详情与列表一致：跑过后目录不在为 `missing`、没跑过的计划路径和默认目录不标、默认目录仍返回 `workspace_default`；工作流任务固定在目录已删的 v1 为 `not_found` 并带该目录、跟随当前 v2 不标；列表和详情都不建目录）；`TestTaskDetailWorkspacePill`（概览两处调用；node 执行：工作流任务红色标签、tooltip 用工作流的目录并转义、不出现任务自己的目录、未知代码回落）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过。headless Chrome 1024×655：无横向滚动，石墨 / 潮汐 / 午夜、中英文都正常。
- **截图**：`/workspace/tidebot-shots/2026-11-23-1900-task-detail-ws-{sync-issues,workflow-task,missing}-zh-CN.png`、`…-sync-issues-{en,midnight-zh-CN,tide-zh-CN}.png`。
- **耗时**：不是性能改动。演示实例（6 个任务、1 个工作流任务）30 次：详情 p50 0.84 / p95 1.29 ms，列表 p50 1.66 / p95 1.79 ms。

**心得**：工作流任务的「目录」有两层：任务自己的默认目录（概览里照旧显示，但工作流运行不用它）和固定版本里的目录。只看工作流库卡片会漏掉「固定在旧版本」这种情况，所以要按任务实际跑的版本查。

**参考**：沿用前两轮的 `workspace_problem` 做法；思路同 GitHub Actions 在 workflow 详情页顶部直接显示该文件的配置错误，而不只在列表里标（只借思路，不抄代码）。

**后续想法**：
- 工作流任务的概览仍显示任务自己的默认工作目录，而工作流运行用的是工作流里的目录；可以考虑工作流任务直接显示工作流（固定版本）的目录，或把默认目录那行隐藏，避免误解。
- 标签不会随文件系统变化自动刷新，目录补回来后要重新打开页面。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-23（续 4）：工作流任务的「工作目录」显示工作流的目录，打开文件夹不再新建用不到的默认目录（业务逻辑矛盾）

这是 2026-11-23 23:00（Australia/Sydney）的一轮优化，接上一轮后续想法「工作流任务的概览仍显示任务自己的默认工作目录」。

- **问题**：工作流任务的运行只用所选工作流版本里保存的目录（`prepareWorkflow`；没设目录时只读步骤各用空目录、可修改 / 可执行步骤每次共用一个临时目录），任务自己的目录从不用。但任务详情概览的「工作目录」一栏仍显示任务行的目录，空时显示 tidebot 分配的 `workspaces/<task>` 并标「默认」；桌面版「在 Finder 中打开」还会先 `MkdirAll` 这个运行永远用不到的默认目录再打开。换机恢复后的一次性提示也会因为任务行里残留的旧目录把工作流任务列进来（工作流本身已单独列出）。
- **改法**：
  - `GET /api/tasks/{id}`：工作流任务的 `workspace` 改为任务所跑版本（固定版本，或跟随时的当前版本）里的目录，`~` 按运行规则展开；新增 `workspace_workflow: true`，不再给 `workspace_default`。工作流已删、版本不在或没设目录时 `workspace` 为空。新增 `taskWorkflowDir`，和上一轮的目录问题检查读同一个版本。
  - `POST /api/desktop/open {target: workspace}`：工作流任务打开工作流的目录，不建目录；工作流没设目录时返回 404（页面上本来就不显示按钮）。
  - 换机恢复提示：任务列表跳过工作流任务。
  - 前端：概览「工作目录」一栏显示工作流的目录和「来自工作流」标签（tooltip 说明运行用工作流版本的目录、要换请编辑工作流）；没设目录时显示「工作流未设目录」，tooltip 说明每次运行用临时目录；目录问题标签从「工作流」一栏挪到这一栏，紧挨路径。中英文案各 4 个键。不加任何限制，无原生弹窗。
- **测试**：`TestWorkflowTaskWorkspaceIsWorkflows`（固定 v1 显示 v1 目录、跟随显示当前版本 `~/proj` 展开后的路径、没设目录为空，都带 `workspace_workflow`、不带 `workspace_default`；普通任务不受影响；打开文件夹打开工作流目录、没设目录 404，任务默认目录和残留目录都不会被建；恢复提示只列普通任务）；`TestWorkflowTaskWorkspaceUI`（文案键和渲染）；`TestTaskDetailWorkspacePill` 改为检查标签在目录一栏、不再在工作流一栏。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过；相关测试 `-race -count=2` 通过。headless Chrome 1024×655：无横向滚动，中英文、石墨 / 潮汐 / 午夜正常。
- **截图**：`/workspace/tidebot-shots/2026-11-23-2300-wftask-ws-{wf-folder,wf-none}-{zh-CN,en}.png`、`…-wf-folder-{midnight,tide}-zh-CN.png`。
- **耗时**：不是性能改动。详情接口对工作流任务多读一次工作流版本定义（主键查询）。

**心得**：「显示什么」要和「运行实际用什么」读同一个来源。首次推送 CI 的 i18n 任务因 `api_dto.go` 结构体字段对齐没跑 `gofmt` 失败，随后补提交；本地检查要把 `gofmt -l` 单独看结果，不要和后续命令混在一个重定向里。工作流任务的任务行目录是个历史残留字段，只要页面或桌面动作还读它，就会出现「显示 A、跑在 B」，甚至替运行建出一个永远不用的目录。

**参考**：思路同 GitHub Actions 的 reusable workflow——调用方页面显示的是被调用 workflow 的配置而不是调用方自己的默认值（只借思路，不抄代码）。

**后续想法**：
- 任务列表行的 `workspace` 对工作流任务仍是任务行的值（列表页不显示路径，暂无影响）；若以后列表显示目录，应同样换成工作流的。
- 工作流任务的「编辑」表单已隐藏目录字段，但保存时任务行的旧目录仍保留；可以在转为工作流任务时清空，减少残留。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-24：依赖检查按工作流真实的权限和目录描述运行环境，工作流任务检查它运行的工作流（业务逻辑矛盾 / BUG）

这是 2026-11-24 03:00 Australia/Sydney 的优化。

- **问题**：依赖检查的「本次运行环境」和实际运行对不上，三处：① 工作流（库卡片、编辑器的检查）一律写死为「只读 · 工作流节点独立目录」，并按只读禁用 Bash 等工具——而新建工作流默认就是「可执行命令」、可以指定目录，结果检查报 Bash「被阻止」，且不检查系统沙箱和所选目录；② 工作流任务在任务详情页点「检查依赖」时被当成普通提示词任务：不看工作流节点的技能，用的是任务行上转为工作流任务前遗留的目录（`task_selected`），而真正运行时用的是工作流的目录；③ `dep.mode_exec` 缺少文案，默认的「可执行命令」在检查面板里显示成原始 key `dep.mode_exec`。另外任务转为工作流任务后，任务行和新版本仍保存旧目录（上一轮「后续想法」）。
- **改法**：`applyWorkflowProfile` 按 `runWorkflowNode` 的实际规则描述：权限取工作流的 `run_mode`（空值按只读，与旧工作流的运行一致），只读才带只读禁用列表，只有可执行命令不受 `--restricted`；目录为工作流目录（`~` 展开），没有目录时只读节点各用空目录、编辑 / 可执行节点共用本次运行的临时目录（新文案 `dep.workspace_workflow_shared`）。工作流目录和运行对话框的所选目录一样用 `guard.CheckRunDir` 检查（运行会拒的目录报「被阻止」）；可执行命令时检查系统沙箱。工作流任务按它固定的工作流版本（0 = 当前版本）检查节点技能和运行环境，版本已不在时报缺失，不再当作提示词任务。补 `dep.mode_exec`、`dep.workspace_workflow_selected` 中英文案。`tasksvc` 在创建 / 保存工作流任务时清空规格里的目录，`syncTaskRow` 对工作流任务始终写空目录（回滚到旧版本也一样），任务列表 DTO 对工作流任务不再带任务行目录。不引入任何限制。
- **测试**：`TestDependencyWorkflowProfileFollowsDefinition`（草稿和已保存工作流 × 5 种权限/目录组合：权限、目录类型、restricted、禁用列表、Bash 状态、沙箱检查、目录检查；tidebot 自己的目录报被阻止）；`TestDependencyWorkflowTaskChecksItsWorkflow`（任务行留有旧目录时仍报工作流目录和可执行命令、检查到节点 A 的技能上下文、不出现任务目录检查；工作流不在时报缺失）；`TestDependencyProfileValuesHaveLabels`（扫描源码里所有 `WorkspaceKind` 取值及全部权限值，中英词典都要有文案）；`tasksvc.TestWorkflowTaskKeepsNoWorkspace`（创建、转换、回滚到带目录的旧工作流版本均不留目录，回滚到提示词版本恢复目录）。新测试在旧代码上失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`（单独检查，为空）、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-24-0300-dep-wf-exec-{zh-CN,en,midnight-zh-CN,tide-zh-CN}.png`（1024×655，工作流库「检查依赖」：权限「可执行命令（系统沙箱，可联网）」、工作目录为工作流目录；修改前同一工作流显示「只读 / 工作流节点独立目录」）。
- **耗时**：不是性能改动。工作流任务的检查多读一次工作流版本（主键查询）。

**心得**：检查面板描述的「运行环境」必须和运行代码读同一份配置，否则它会对用户默认的设置给出假阳性（「Bash 被阻止」），反而劝人降权限。前端用 `T('dep.mode_'+p.mode)` 这种拼接 key，`check-i18n.py` 只比对两种语言是否一致，发现不了两边都缺的 key；用一个扫描源码取值的测试补上。

**参考**：rhysd/actionlint `rule_shell_name.go` 检查 `shell:` 时先从该 job 实际的 `runs-on` 推出运行平台（`getPlatformFromRunner`），再按那个平台判断可用的 shell，而不是假定一个默认环境；这里同样先按工作流实际的权限和目录建运行环境，再判断工具（只借思路，不抄代码）。

**后续想法**：
- 可执行命令下 Bash 仍是「未确认」：可以在沙箱可用时直接判为可用。
- 编辑表单里「检查依赖」（`kind: draft, execution: task`）对工作流任务仍按提示词任务预览；工作流任务的表单可以改为检查所选工作流。
- 其它拼接 key（如 `rn.ws_*`、`wf.*`）也可以用同样的扫描测试覆盖。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-24（续）：「可执行命令」下依赖检查把 Bash / WebFetch / WebSearch 判为可用（业务逻辑矛盾）

这是 2026-11-24 07:00（Australia/Sydney）的一轮优化，接上一轮后续想法的第一条。

- **问题**：默认的「可执行命令」运行由 `applyExecSandbox` 给 `--allowedTools` 加上 Bash（Windows 还有 PowerShell）、WebFetch、WebSearch，但依赖检查的 `checkTool` 只看任务策略的预授权列表，这几个工具在可执行命令下一律显示「尚未核实 / 待核实」——用户默认设置下一个声明需要 Bash 的技能永远拿不到「可用」，和运行实际行为矛盾。
- **改法**：
  - 新增 `commandRun()`：目标是可执行命令（工作流或运行 `mode=exec`，或提示词任务——表单所选或已保存的 `run_mode=exec`）。原来判断要不要查沙箱的条件也改用它，两处一致。
  - `execRunTools(GOOS)` 与 `applyExecSandbox` 加的工具保持同一份清单；命中时按沙箱状态判断：可用 → `present`（依据「系统沙箱中放开，命令只能写工作目录」）；原生 Windows 没有系统沙箱 → `present`（依据说明只受权限规则和运行后配置检查保护）；Linux 缺 bwrap/socat、macOS 缺 sandbox-exec → `blocked`（运行确实会被拒，依据复用「缺少 …，可执行命令的运行会被拒绝」）。
  - 沙箱缺失时不再额外报「当前目标模式禁止 shell」那条（建议改用 MCP 不对，沙箱自己的 blocked 发现已给出安装命令）。
  - 不在清单里的工具（如 Write）照旧「尚未核实」；只读模式的 deny 规则仍优先。不加任何限制，没有新弹窗；两条依据文案中英文都进了 `dep.txt.*` 目录。
- **测试**：`TestDependencyExecModeToolsAvailable`（运行对话框 exec、任务表单 exec、已保存的 exec 任务三种请求：Bash/WebFetch 为 present 且依据正确，Windows 用无沙箱依据；Write 仍 unchecked；任务表单 edit 仍 unchecked、只读运行仍 blocked 且不查沙箱；非 Windows 下沙箱缺失时 Bash blocked、只有沙箱一条 blocked 发现）。原有两条工作流画像测试固定沙箱可用（以前依赖 CI 机器是否装了 bwrap），工作流任务的 Bash 期望从 `unchecked` 改为 `present`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`build-webui.py --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-24-0700-dep-exec-bash-{zh-CN,en,midnight-zh-CN,tide-zh-CN}.png`（1024×655，可执行命令工作流的「检查依赖」：Bash、WebFetch 显示「已发现」及沙箱依据；修改前同一画面这两项为「尚未核实」）。页面无横向滚动（1024/1024）。
- **耗时**：不是性能改动。exec 下每个工具类依赖多一次 `DetectSandbox`（几次 `LookPath`）。

**心得**：检查器要和「授予权限的代码」读同一份清单——这里把 exec 加的工具抽成 `execRunTools`，否则运行端加了工具，检查端还按旧列表判，就会出现「默认设置永远待核实」。

**参考**：kubernetes/kubectl `pkg/cmd/auth/cani.go` 的 `kubectl auth can-i` 不自己推断权限，而是发 SelfSubjectAccessReview 让真正做授权的组件回答；这里同样以运行时实际加工具的规则来回答「能不能用」（只借思路，不抄代码）。

**后续想法**：
- `execRunTools` 与 `applyExecSandbox` 里的清单还是两处字面量，可以让 `applyExecSandbox` 直接调用 `execRunTools`（本轮未动运行路径，避免影响运行）。
- 编辑表单里「检查依赖」对工作流任务仍按提示词任务预览；任务列表接口给工作流任务返回的仍是任务自己的目录。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。
- 推送后 Windows CI 上 `TestListRunsByTask` 偶发失败：同一毫秒里启动的几次工作流运行 `created_at` 和 id 的时间前缀都相同，排序由随机后缀决定。测试里给三次运行写入不同的开始时间修好。产品侧：`now()` 用 `RFC3339Nano` 会去掉末尾的 0，整秒时间（`…:00Z`）在字符串排序里会排到同一秒带小数的时间之后，可以改成定长小数格式（需迁移旧行，先记下）。

### 2026-11-24（续 2）：工作流时间改为定长格式，同一秒内的执行不再排错（BUG）

这是 2026-11-24 11:00（Australia/Sydney）的一轮优化，接上一轮记下的「`RFC3339Nano` 去掉末尾的 0 导致排序不对」。

- **问题**：`internal/workflow` 的 `now()` 用 `time.RFC3339Nano`，它会去掉小数末尾的 0，整秒时直接写成 `…:05Z`。执行列表、任务详情里的「该任务启动的工作流运行」、工作流库都按这些列做文本排序（`ORDER BY created_at DESC` / `updated_at DESC`），而 `'.'` 排在 `'Z'` 前面，所以整秒的 `…:05Z` 会排到同一秒更晚的 `…:05.3Z` 之后——更早的执行显示成「最新」。上一轮 Windows CI 上 `TestListRunsByTask` 偶发失败就碰到了同一类问题。
- **改法**：
  - `now()` 改为定长 `2006-01-02T15:04:05.000000000Z`（新函数 `stamp`，始终 UTC、9 位小数），和 `internal/optimize` 的 `nowUTC` 同一个格式。仍是合法的 RFC 3339，前端 `new Date()` 和 Go `time.Parse(time.RFC3339Nano, …)` 照常解析，接口字段不变。
  - 迁移 `050_workflow_fixed_width_times.sql`：把 `workflows.created_at/updated_at`、`workflow_versions.created_at`、`workflow_runs.created_at/started_at/finished_at`、`workflow_run_nodes.started_at/finished_at` 里形如 `YYYY-MM-DDTHH:MM:SS[.f{1,8}]Z` 的旧值补齐到 9 位小数；空串和其他形状的值不动。纯 SQL，参数化无关（无外部输入），不改表结构、不重建索引。
- **测试**：`TestStampSortsLikeTime`（整秒、末尾带 0、1 ns 等 6 个时间的文本顺序与时间顺序一致；非 UTC 输入转成 UTC；可被 RFC3339Nano 解析回原值。用旧的 `RFC3339Nano` 跑会失败）；`TestRunTimesFixedWidth`（真实执行后 run、节点、工作流的时间都是定长）；`TestWorkflowFixedWidthTimesMigration`（迁移前同一秒的整秒执行排在前面——复现 BUG；迁移后补齐为 9 位、顺序正确，空串、`t`、带空格的旧值不动）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）通过。
- **耗时**：不是性能改动。迁移一次性执行：内存库 10,000 次执行 + 100,000 个节点约 306 ms（Python sqlite3 实测），常见数据量是毫秒级。
- **不是 UI 改动**，没有截图。

**心得**：只要时间按文本比较，就必须定长。`RFC3339Nano` 适合展示和解析，不适合当排序键；仓库里 `optimize` 早就踩过同一个坑（`tsLayout`），这次把工作流也对齐了。

**参考**：go-gitea/gitea `modules/timeutil/timestamp.go` 把时间存成整数 `TimeStamp`，排序和比较不依赖字符串格式；这里保留 TEXT 列，用定长格式达到同样「文本序 = 时间序」的效果（只借思路，不抄代码）。

**后续想法**：
- `rowprune` 的截止时间用 `time.RFC3339`（无小数），与定长的工作流时间比较时，截止那一秒内的行会被当作「更早」，最多提前不到 1 秒删除，影响可忽略；以后可让清理规则按表用同一定长格式。
- `capability` 包里的 `proposals`、`lifecycle`、`store` 也用 `RFC3339Nano` 写时间，`rowprune` 用 `created_at < ?` 清理 `capability_proposals`；如有按这些列排序的列表，可同样改定长并迁移。
- 上轮候选仍在：运行时直接复用 `execRunTools`；编辑表单「检查依赖」对工作流任务仍按提示词任务预览；任务列表接口给工作流任务返回的仍是任务自己的目录。

### 2026-11-24：能力包的版本、事件、提案时间改为定长格式并迁移旧数据（BUG）

这是 2026-11-24 15:00 Australia/Sydney 的优化，接上轮候选 (1)。

- **问题**：`capability` 包写 `capabilities`、`capability_versions`、`capability_events`、`capability_proposals` 的时间用 `RFC3339Nano`（会去掉末尾的 0），设置里「会话默认启用 / 停用」写的事件又用 `RFC3339`（无小数）。版本历史（`ORDER BY v.created_at DESC`）、事件记录（`ORDER BY created_at DESC`）、会话里的提案卡片（`ORDER BY created_at DESC`，也是轮询签名的来源）都按文本排序，同一秒内整秒的行（`…:05Z`）会排在更晚的小数行（`…:05.3Z`）前面，例如先切会话默认、同一秒内装了新版，事件里「安装」显示在下面；快速更新再回滚时版本列表也会颠倒。`ClaimProposal` 用 `expires_at>?` 文本比较、清理引用扫描用 `strftime('%…%fZ')`（3 位毫秒）比较，同一秒内也会判错。
- **改动**：
  - 新增 `internal/capability/timestamp.go`：`TimeLayout`（9 位小数定长 UTC，和 workflow / optimize 一致）、`Stamp`、`Now`，以及 SQL 侧的 `sqlNow`（`strftime` 毫秒后补 6 个 0，同样定长）。包内所有写时间的地方改用它；`app/capability_defaults.go` 的两条事件也改用 `capability.Now()`，不再混用 `RFC3339`。
  - 迁移 `051_capability_fixed_width_times.sql`：把上述四张表的时间列（含 `decided_at`、`expires_at`）补成 9 位小数；只改形如 `YYYY-MM-DDTHH:MM:SS[.f{1,8}]Z` 的值，空值和其他值不动。版本和事件表有只追加的保护触发器，迁移在同一事务里先删 `…_no_update` 触发器、更新、再原样重建（只改同一时刻的文本形式，`lock_json`、`lock_sha256` 不动；`backup_paths.go` 的路径映射已有同样做法）。`capability_bindings` 不按时间排序且由 `chat_sessions` 触发器写入，不动。
  - 不加任何限制，没有界面改动。
- **测试**：`TestStampFixedWidthOrdersAsText`（定长、文本序 = 时间序、`RFC3339Nano` 可解析）；`TestCapabilityWritesFixedWidthTimes`（安装和提案写入的各列、`sqlNow` 都是定长且接近当前时间）；`TestVersionsAndEventsOrderWithinOneSecond`（同一秒内两条版本 / 事件，`Versions`、`Events` 都是新的在前）；`TestCapabilityFixedWidthTimesMigration`（迁移前复现排序错误；迁移后各列补齐、`lock_json`/`lock_sha256` 不变、怪值不动、排序正确，且版本 / 事件的保护触发器仍在）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过；相关测试 `-race -count=2` 通过。
- **不是性能改动**，也不是 UI 改动，没有截图。

**心得**：上轮只改了 workflow，同类问题要整包扫一遍：`rg 'RFC3339Nano'` 加上「谁按这列 ORDER BY / 文本比较」两个条件就能列全。只追加的审计表也可能需要一次性格式迁移，做法是在迁移事务里临时摘掉保护触发器并原样重建，测试里要断言触发器还在。

**参考**：pocketbase/pocketbase `tools/types/datetime.go` 把时间统一存成定长文本布局（`DefaultDateLayout`），让 SQLite 的文本排序和比较等于时间序；思路同上轮引用的 go-gitea/gitea `modules/timeutil/timestamp.go`（只借思路，不抄代码）。

**后续想法**：
- `rowprune` 的截止时间仍是 `RFC3339`（无小数），和定长列比较时截止那一秒内的行会提前不到 1 秒删除，影响可忽略；可以按表给清理规则配同一定长格式（候选 (2)）。
- `chat_sessions.updated_at`、`pointers`、`operation_log` 等仍用 `app.nowUTC()`（`RFC3339`，秒级），会话列表按 `updated_at DESC, id DESC` 排序，同一秒内顺序取决于 id；要做到毫秒内有序需要整体迁移，先记下。
- 上轮候选仍在：运行时直接复用 `execRunTools`；编辑表单「检查依赖」对工作流任务仍按提示词任务预览；任务列表接口给工作流任务返回的仍是任务自己的目录。

### 2026-11-24（续 3）：任务列表接口给工作流任务返回工作流的目录，和详情一致（业务逻辑矛盾）

这是 2026-11-24 19:00 Australia/Sydney 的优化，接前几轮候选「任务列表接口给工作流任务返回的仍是任务自己的目录」。

- **问题**：工作流任务的运行只用所跑工作流版本里的目录。`GET /api/tasks/{id}` 已经（2026-11-23 续 4）把工作流任务的 `workspace` 换成工作流的目录并标 `workspace_workflow: true`，但 `GET /api/tasks` 列表仍原样返回任务行自己的目录（转成工作流任务后通常是空串，旧数据或换机恢复时可能是残留路径），也没有 `workspace_workflow`。同一个任务在列表和详情里「工作目录」不一样，脚本 / 外部调用方按列表看会以为工作流任务没有目录或用的是旧路径。
- **改法**：
  - `task_ws_problem.go` 新增 `taskWorkflowFolder`（`taskWfFolder{problem, problemDir, dir}`）：按 `id@version` 读一次工作流版本，同时给出目录问题（和运行同一个 `CheckRunDir` 检查）和 `~` 展开后的目录。列表原有的按版本缓存改存它，所以列表不多查数据库；`taskWorkflowDir` 和旧的 `taskWorkflowWorkspaceProblem` 合并进来。
  - 列表：工作流任务的 `workspace` 改为工作流（固定版本或跟随时的当前版本）的目录，加 `workspace_workflow: true`；工作流已删、版本不在或没设目录时为空。提示词任务不变（仍是保存的目录，列表不给默认目录）。
  - 详情：问题检查和目录共用同一个缓存，工作流版本从读两次变成一次。
  - 前端不用改（列表行的目录标签对工作流任务本来就读 `workflow_workspace`）；不加任何限制，没有界面改动。
- **测试**：`TestWorkflowTaskWorkspaceIsWorkflows` 增加列表断言：固定版本、跟随（`~/proj` 展开）、没设目录三种工作流任务的 `workspace` 与详情一致且带 `workspace_workflow`，提示词任务保留自己的残留目录、不带标记、都没有 `workspace_default`。修改前这段断言失败（三个工作流任务都返回 `""` 且无标记）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动**（列表查询次数不变，详情少读一次工作流版本），也不是 UI 改动，没有截图。

**心得**：同一个字段在列表和详情两个接口各算一遍，迟早会分叉；这次把「读版本 → 目录 + 问题」收成一个带缓存的函数，两个接口都走它。

**参考**：go-gitea/gitea `services/convert/repository.go` 的 `ToRepo` 让列表和单个仓库接口共用同一个转换函数，字段口径只有一处定义（只借思路，不抄代码）。

**后续想法**：
- 运行时直接复用 `execRunTools`（`applyExecSandbox` 里清单仍是字面量）。
- 编辑表单对工作流任务隐藏了「检查依赖」，可以改成检查它运行的工作流（服务端 `kind=task` 已支持工作流任务）。
- `rowprune` 截止时间格式、`chat_sessions.updated_at` 秒级仍待做；CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-24（续 4）：工作流任务的编辑表单也能「检查依赖」，检查它要运行的工作流版本（业务逻辑矛盾）

这是 2026-11-24 22:50 Australia/Sydney 的优化，接上轮候选「编辑表单对工作流任务隐藏了『检查依赖』」。

- **问题**：任务详情页的「检查依赖」对工作流任务已经按它运行的工作流版本检查（2026-11-23），但新建 / 编辑工作流任务的表单把这个按钮直接藏了起来；表单里还可以在「固定当前版本 / 跟随当前版本」之间切换，保存前没法确认所选版本的权限、目录和技能依赖。`kind=workflow` 的检查也只会看工作流当前版本，固定在旧版本时查的不是实际要跑的那份。
- **改法**：
  - `DependencyCheckRequest` 增加可选 `version`（只对 `kind=workflow` 有效，0 = 当前版本；负数或用在其他种类上返回 400）。`kind=workflow` 改用 `Workflows.GetVersion` 读取该版本，版本不在时照常报「工作流不存在或无法读取」；填写了输入（`prompt`）时作为材料 `workflow-input` 交给 AI 补充分析（和已保存任务把提示词作为材料一致，同样先脱敏）。
  - 任务表单：工作流任务也显示「检查依赖」，点击后检查表单里所选的版本（跟随 = 当前版本），带上输入框里的内容；提示词任务不变。工作流已删时检查会如实报缺失。
  - 不加任何限制；按钮沿用原有样式和文案，无新 i18n 键。
- **测试**：`TestDependencyWorkflowVersionFromTaskForm`（v1 = 可执行命令 + 选定目录，v2 = 只读：固定 v1 得到 v1 的权限和目录，0 和 v2 得到当前版本；输入进入材料；版本 99 报缺失且空输入不加材料；`kind=task` 带 version 被拒）。修改前该测试编译失败（无 `Version` 字段），前端此前也拒绝未知字段。`TestTaskFormWorkflowDependencyCheck`（按钮对工作流任务不再隐藏、请求带所选版本和输入；`Validate` 对 version 的五种组合）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-24-2250-taskform-wf-deps-{zh-CN,en,midnight-zh-CN,tide-zh-CN}.png`（1024×655，编辑工作流任务 → 检查依赖，抽屉显示固定版本 v1 的「可执行命令」和工作流目录；无横向滚动、无脚本错误）。
- **不是性能改动**。

**心得**：一个对象能在多个入口检查时，要以「它实际会跑什么」为准，而且表单里还没保存的选择（这里是版本）也要能传给检查，否则只能先保存再查。

**参考**：argoproj/argo-workflows `workflow/validate/validate.go` 的 `ValidateCronWorkflow` 校验定时工作流时按它引用的模板去校验，而不是只看外壳（只借思路，不抄代码）。

**后续想法**：
- 运行时直接复用 `execRunTools`（`applyExecSandbox` 里清单仍是字面量）。
- 新建工作流任务（从工作流页「存为任务」）同样走这个表单，已覆盖；工作流编辑器里也可以考虑在「检查」时带上测试输入。
- `rowprune` 截止时间格式、`chat_sessions.updated_at` 秒级仍待做；CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-25：可执行命令运行直接复用 `execRunTools`，运行和依赖检查只有一份工具清单

这是 2026-11-25 02:53 Australia/Sydney 的优化，接前几轮候选「运行时直接复用 `execRunTools`」。

- **问题**：依赖检查（`preflight.go`）用 `execRunTools` 判断可执行命令下 Bash、WebFetch、WebSearch（Windows 另加 PowerShell）可用，但真正运行时 `applyExecSandbox` 里是另一份字面量清单，还包着一个永远为真的 `if opts.Web`（命令运行按 2026-11-09 的决定总是联网）。两份清单各改各的，迟早出现「检查说可用、运行却没放行」的分叉。
- **改法**：`execRunTools` 移到 `execsandbox.go`，`applyExecSandbox` 直接 `addAllowed(opts, execRunTools(runtime.GOOS))`，去掉死分支；依赖检查不变，仍调用同一函数。Windows 上 `--allowedTools` 里 PowerShell 的位置从 Bash 之后挪到末尾，集合不变。不加任何限制，没有界面改动。
- **测试**：新增 `TestExecSandboxAllowsExecRunTools`（已有清单时追加且不重复、无清单时新建，结果都等于 `execRunTools(runtime.GOOS)`；三个平台的清单都含 Bash / WebFetch / WebSearch，只有 Windows 含 PowerShell）；`TestExecSandboxEnv` 的断言改为按 `execRunTools` 生成期望值，不再写死 Linux / macOS 的顺序。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动**，也不是 UI 改动，没有截图。

**心得**：「检查」和「执行」要共用同一个事实来源；只在检查侧抽函数而执行侧留字面量，等于只做了一半，测试也应该从同一函数生成期望值，而不是各写一份。

**参考**：kubernetes/kubernetes `pkg/scheduler/framework/plugins/noderesources/fit.go` 里 `Filter`（调度前检查）和 `computePodResourceRequest` 共用同一份资源计算，避免预检和实际口径不一致（只借思路，不抄代码）。

**后续想法**：
- `rowprune` 截止时间格式、`chat_sessions.updated_at` 秒级仍待做。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿；runs / sessions 不记录 effort 来源、工作流运行不记录触发任务。

### 2026-11-25（续）：会话时间改为定长格式并迁移旧数据，会话列表在同一秒内也按最近改动排序（BUG）

这是 2026-11-25 03:51 Asia/Shanghai 的优化，接前几轮候选「`chat_sessions.updated_at` 秒级」。

- **问题**：会话列表按 `updated_at DESC, id DESC` 文本排序。会话时间用 `nowUTC()`（`RFC3339`，整秒），而在会话里安装能力包时 `capability/store.go` 用定长 9 位小数格式写 `chat_sessions.updated_at`。两种格式混在一列：同一秒里，整秒的 `…:05Z` 会排在更晚的 `…:05.4…Z` 前面（'Z' > '.'）；两个会话同一秒内被改动时（切权限档、改推理强度、发一轮），排序退回按 id（创建顺序），刚改过的会话可能排在下面。
- **改法**：新增 `chatNow()`，与能力包共用 `capability.TimeLayout`；会话的建立、切权限档 / 推理强度、发一轮开始和结束、中断恢复、绑定能力包时写 `chat_sessions.created_at/updated_at` 和 `chat_session_turns.created_at` 都改用它。迁移 052 把旧行补齐成同一定长格式（只改形如 `YYYY-MM-DDTHH:MM:SS[.f]Z` 的值，空值和其他值不动；`chat_sessions` 上的能力包触发器只在 `bindings_json` 变化时触发，不受影响）。`capability_bindings.created_at` 不参与排序，保持原样。不加任何限制，没有界面改动；前端解析这种格式与工作流、能力包时间相同。
- **测试**：`TestChatSessionFixedWidthTimes`（新建、切权限档、改推理强度、发一轮后，最近改动的会话排第一，写入的时间和轮次时间都是定长格式；修改前第一条断言即失败：`created_at "…:51Z" is not in the fixed layout`）；`TestChatSessionFixedWidthTimesMigration`（迁移前复现「整秒排在同一秒更晚的能力包时间前」，迁移后补齐、顺序正确，怪值和空值不动，会话的能力包绑定不受影响）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动**，也不是 UI 改动，没有截图。

**心得**：同一列只能有一种时间格式。之前把能力包时间改成定长时，它顺带写进了 `chat_sessions.updated_at`，让这一列成了两种格式混用；改一处格式时要顺着「谁还写这一列」查一遍。

**参考**：mattermost/mattermost `server/public/model/utils.go` 的 `GetMillis()` 与 `server/public/model/channel.go` 的 `UpdateAt` / `LastPostAt`：所有写入都走同一个时间函数、统一毫秒精度，频道列表按最近活动排序才不会在同一秒内乱序（tidebot 存文本，所以用定长格式达到同样效果；只借思路，不抄代码）。

**后续想法**：
- `pointers`、`operation_log`、`capability_bindings` 等仍用 `nowUTC()`（整秒）；目前没有按它们在秒内排序的列表，先不动。
- `rowprune` 截止时间仍是 `RFC3339`，与定长列比较最多提前不到 1 秒删除，影响可忽略。
- CI 真 bwrap e2e、`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-25（续 2）：Linux 上 bubblewrap 装了却被系统拦下时，如实报「命令沙箱无法启动」（BUG，不可用）

这是 2026-11-25 07:45 Asia/Shanghai 的优化，接延后项「CI 中端到端 bwrap 测试」。

- **问题**：`guard.DetectSandbox` 在 Linux 上只看 `bwrap`、`socat` 在不在 PATH。Ubuntu 24.04 起 AppArmor 默认限制非特权用户命名空间（`kernel.apparmor_restrict_unprivileged_userns=1`），Docker 等容器的默认 seccomp 也不允许，这时 bwrap 在 PATH 上但根本起不来。tidebot 仍报「命令沙箱可用」、依赖检查说「命令会在系统沙箱里运行」，而 Claude Code 按 `failIfUnavailable: true` 拒绝启动，每次「可执行命令」的运行都失败，报错和 tidebot 的说法对不上，用户无从下手。
- **改法**：
  - `guard.ProbeBwrap`：按 Claude Code Linux 沙箱一定会用的方式（自己的用户和网络命名空间）真正启动一次 `bwrap --unshare-user --unshare-net --dev-bind / / true`，5 秒超时。只有 bubblewrap 自己拒绝（非零退出）才算失败，结果是它 stderr 的第一行（≤200 字节）；启动不了、超时一律当「说不准」，绝不因此拦下运行。
  - `guard.DetectSandboxProbe`：两个组件都在时调用探测，失败则 `status: "broken"` + `error`。`DetectSandbox` 保持不探测（纯函数，旧测试不变）。
  - `app.SandboxStatus` 走带缓存的探测（按 bwrap 路径：成功记 10 分钟，失败记 15 秒，改好系统设置后重新打开页面即可，和「装好后重开页面」一致）；`/api/settings` 通过新的 `Deps.Sandbox` 用同一份结果。
  - 「broken」时：运行在启动 Claude Code 前就以 `ErrSandboxUnavailable` 拒绝并带上 bubblewrap 的原话；依赖检查把命令沙箱和 Bash 等判为被阻止，给出原因、证据（bubblewrap 原话）和建议（为 bwrap 加 AppArmor 配置 / 换允许它的 seccomp 配置，或改用只读 / 可修改）；设置 › 安全 的药丸显示「命令沙箱无法启动」，点开是应用内对话框（原话转义显示，无安装命令可复制）；运行 / 任务 / 工作流的「可执行命令」选项挂「无法启动」标记，运行对话框提示改用只读 / 可修改。只读、可修改的运行不受影响。
  - 没有加任何新限制：探测只把「本来就会失败」的情况提前说清楚。
  - CI：Linux 1.26.x 的 core 任务新增一步，装上真的 bubblewrap / socat 后跑 `TestProbeBwrapReal`（探测结果与直接启动 bwrap 一致，并记录结果）——这就是延后的「CI 真 bwrap e2e」的第一步。
- **测试**：`TestDetectSandboxProbe`（只在 Linux 且两个组件都在时探测；拒绝 → broken + 原话；macOS / Windows / 缺组件不探测）；`TestProbeBwrap`（替身脚本：参数正确、取第一行非空 stderr 并去空白、超长截到 200 字节、无输出用退出码、不存在 / 卡住都返回空且超时生效）；`TestProbeBwrapReal`；`TestSandboxBrokenRefusesCommandRuns`（状态、运行被拒且带原话、依赖检查 finding、只读运行照常、恢复后 ok）；`TestCachedBwrapProbe`（按路径缓存与两种过期时间）；`TestSettingsSandboxBroken`（设置接口与依赖文字本地化）；`TestSandboxBrokenUI`。`sandboxDeps` 测试助手同时把探测换成恒成功，避免在 CI 的真实内核设置下误判。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **性能**（本机 box，Linux x86_64，bwrap 可用）：`DetectSandbox` 只查 PATH 约 6.6 µs/次；未缓存的探测约 2.48 ms/次（启动一次 bwrap）；带缓存后约 11 µs/次。设置页、依赖检查、每次命令运行在 10 分钟内只真正启动一次 bwrap。
- **截图**：`/workspace/tidebot-shots/2026-11-25-0745-sandbox-broken-pill-{zh-CN,en}.png`（悬停 tooltip）、`2026-11-25-0745-sandbox-broken-help-{zh-CN,en,tide-zh-CN,midnight-zh-CN}.png`（1024×655，用替身 bwrap 复现；无横向滚动、无脚本错误）。

**心得**：「依赖在 PATH 上」不等于「能用」；沙箱这种由内核决定成败的东西，要按真正会用到的参数启动一次才算数，但探测本身失败（超时、起不来）不能反过来拦住用户。

**参考**：anthropic-experimental/sandbox-runtime `src/sandbox/linux-sandbox-utils.ts` 的 `probeUid0UserNamespace`：用 `bwrap --unshare-user --dev-bind / / true` 实际起一次、5 秒超时、取 bubblewrap 的第一行 stderr 并按 bwrap 路径缓存；以及同文件 `checkLinuxDependencies` 把依赖缺失和不可用分开报告（只借思路，不抄代码）。

**后续想法**：
- macOS 也可以同样实测一次 `sandbox-exec`（目前只看命令在不在）。
- 根据 `/proc/sys/kernel/apparmor_restrict_unprivileged_userns` 区分「Ubuntu AppArmor」和「容器」两种原因，给更具体的建议。
- CI 的真 bwrap 测试目前只验证启动；之后可以用 mock Claude 之外的方式验证 `SandboxSettings` 的写入范围。
- `dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-25（续 3）：打开数据库不再有 5 秒硬超时，慢盘 / 杀毒扫描时不会启动失败（BUG，CI 偶发失败）

这是 2026-11-25 11:47 Asia/Shanghai 的优化，接上一轮 CI 里 Windows 上 `internal/auth` 的 `TestSessionSeenThrottled` 偶发失败（run 45513703861 第 1 次尝试：`ping sqlite: context deadline exceeded`，5.21s）。

- **问题**：`db.Open` 在迁移前用 5 秒期限的 `PingContext` 检查连接。modernc 驱动打开连接时并不看 context（`driver.Open` 无 ctx），所以这个期限拦不住真正的卡死；它唯一的效果是：连接其实打开成功、只是慢了（Windows Runner 负载高、Defender 扫描新建的数据库文件、开机自启时磁盘还冷），过期的 ctx 让随后的 `select 1` 立刻失败，整个 tidebot 启动失败或测试红掉。被别的进程锁住的情况本来就由 `busy_timeout(5000)` 兜底，而且报的是 SQLite 自己的「database is locked」，比「context deadline exceeded」更说明问题；两者都是 5 秒时还会互相抢。不是测试本身的问题，生产里同样会发生。
- **改法**：改为不带期限的 `db.Ping()`，注释说明原因。迁移本来就没有期限，现在打开和迁移口径一致。不加任何限制，没有界面改动。
- **测试**：`TestOpenSlowConnection`（用 modernc 的 `RegisterConnectionHook` 让带标记目录的新连接慢 5.3 秒，模拟冷盘 / 杀毒扫描；修改前稳定复现 CI 的原话 `ping sqlite: context deadline exceeded`，修改后打开成功且迁移已应用）；`TestOpenLockedDatabase`（另一连接持有 `BEGIN EXCLUSIVE` 时，`Open` 仍会在 busy_timeout 后失败，错误里带 locked/busy）。两个测试并行，`internal/db` 包只多约 5 秒。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动**，也不是 UI 改动，没有截图。

**心得**：给一个不能被取消的操作加超时，只会把「慢」变成「失败」，拦不住「卡死」；加期限前先确认下层真的响应 context。等锁这类有原生超时的场景，用原生超时，错误信息也更准。

**参考**：golang/go `src/database/sql/sql.go` 中 `dsnConnector.Connect(_ context.Context)` 直接调用无 ctx 的 `driver.Open`，传入的 context 被丢弃——这说明给 `PingContext` 加期限拦不住打开阶段的卡死；grafana/grafana `pkg/services/sqlstore/database_config.go` 打开 SQLite 时同样只在连接串里设定模式（`mode=rwc`、`_journal_mode`），不给打开加墙钟期限（只借思路，不抄代码）。

**后续想法**：
- 其它测试里若还有对 SQLite 的短墙钟期限（例如等待某个后台写入的 2 秒轮询），在 Windows Runner 上也可能偶发，可以统一放宽或改为条件等待。
- `dangerouslyDisableSandbox` 直接实测、macOS 上实测 `sandbox-exec`、按 `apparmor_restrict_unprivileged_userns` 区分原因仍待做；一个会话仍只能有一份草稿。

### 2026-11-25（续 4）：命令沙箱无法启动时说清原因，内核设置导致的给出可复制的命令（一般改进 / 可用性）

这是 2026-11-25 15:54 Asia/Shanghai 的优化，接上一轮记下的「按 `apparmor_restrict_unprivileged_userns` 区分原因」。

- **问题**：bubblewrap 被系统拦下时，设置 › 安全的对话框和依赖检查只给一段笼统的说明（「Ubuntu 24.04 及以上可为 bwrap 添加 AppArmor 配置，或容器的 seccomp 不允许」），用户得自己判断是哪种情况、要改什么。Ubuntu 24.04+ 是最常见的情况，但界面没有给出能直接用的办法。
- **改法**：
  - `guard.DiagnoseBwrap`：只读文件，不改任何东西。先看是否在容器里（`container` 环境变量、`/.dockerenv`、`/run/.containerenv`）——容器里的 `/proc/sys` 是宿主机的，改不了，所以不给命令；再看 `user.max_user_namespaces=0`、`kernel.unprivileged_userns_clone=0`（关闭了用户命名空间）；最后看 `kernel.apparmor_restrict_unprivileged_userns=1`（Ubuntu AppArmor）。前两类给出对应的 `sudo sysctl -w …` 命令；判断不了就留空，照旧显示原来的通用说明。
  - `SandboxStatus` 新增 `cause`、`fix` 两个字段，只在 `broken` 时由 `app.SandboxStatus` 填写（`sandboxDiag` 可在测试里替换）。
  - 设置 › 安全的「命令沙箱无法启动」对话框按原因显示说明；能改的内核设置显示可复制的命令（与「缺组件」对话框共用复制块），并说明这会放宽整台电脑的一项保护、重启后恢复、长期生效要写进 `/etc/sysctl.d/`。tidebot 仍然不会替用户运行 sudo。
  - 依赖检查的建议按原因给出（AppArmor / 关闭了用户命名空间 / 容器 / 判断不了）。建议文字里**不放**命令本身：依赖检查的结果会经过密钥脱敏，`apparmor_restrict_unprivileged_userns` 这种长标识符会被当成 token 换成 `[redacted]`，所以只指向设置页。
  - 运行被拒的报错在知道命令时附上命令。
  - 没有加任何限制，也不改变是否拒绝运行，只是把原因说清楚。
- **测试**：`TestDiagnoseBwrap`（8 种文件 / 环境组合：Ubuntu AppArmor、AppArmor 已关、Debian 关闭 clone、max=0、Docker、Podman、`container` 环境变量、全都读不到；容器优先且不给命令）；`TestSandboxBrokenRefusesCommandRuns` 增加：有原因时状态带 `cause/fix`、运行报错带命令、AppArmor 和容器各自的建议、bubblewrap 能启动时不读诊断；`TestSettingsSandboxBroken` 增加每种原因对应的建议文字、建议里不含设置名、新文字能翻译；`TestSandboxBrokenUI` 增加按原因选说明、只有内核设置才给命令。`sandboxDeps` 测试助手把诊断换成空结果，避免读 CI 机器自己的内核设置。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-25-1600-sandbox-apparmor-fix-{zh-CN,en,tide-zh-CN,midnight-zh-CN}.png`（1024×655，替身 bwrap 复现被拒；本机没有 AppArmor，原因字段在截图脚本里注入到 `/api/settings` 的应答中；无横向滚动、对话框不溢出、无脚本错误）。
- **耗时**：不是性能改动。只在 bubblewrap 被拒时多读最多 5 个小文件，且仍受探测缓存约束（被拒结果缓存 15 秒）。

**心得**：报错能定位到「哪个开关」时，就直接给出开关和代价，比列出所有可能原因好用；但脱敏会改写长标识符，带命令的文字要放在不经过脱敏的地方。

**参考**：anthropic-experimental/sandbox-runtime `README.md` 的 Ubuntu 24.04+ 说明（`apparmor_restrict_unprivileged_userns` 及对应的 sysctl）和 `src/sandbox/linux-sandbox-utils.ts` 里把依赖缺失和不可用分开报告的做法（只借思路，不抄代码）。

**后续想法**：
- AppArmor 情况下也可以给「只为 bwrap 加一个 AppArmor 配置」的更窄做法（不放宽整台电脑），但需要写 `/etc/apparmor.d/` 的多行文件，界面要做成可复制的多行块。
- macOS 上实测一次 `sandbox-exec` 仍待做；`dangerouslyDisableSandbox` 直接实测仍未做；一个会话仍只能有一份草稿。

### 2026-11-25（续 5）：导入工作流包时不再把 8 MB 以上的技能文件悄悄截断（BUG，数据丢失）

这是 2026-11-25 19:45 Asia/Shanghai 的优化，换了个方向（不再继续 Linux 沙箱诊断），看工作流包（`tidebot-pack/1`）的导入。

- **问题**：`ImportPack` 读 zip 里每个文件时用 `io.LimitReader(rc, 8<<20)`，超过 8 MB 的部分直接丢掉、不报错；而技能本身允许单个文件到 10 MB（`skillpkg.MaxFileBytes`），所以一个 9 MB 文件的技能导出成包、再导入，得到的是被截短的文件，技能照样「导入成功」。超过 10 MB 的文件同样被截到 8 MB 后导入，原本应该报错。另外两处：zip 里两个条目清理后是同一路径（如 `a.md` 和 `./a.md`）时后一个悄悄覆盖前一个；技能文件先写到临时目录再用 `ImportDir` 读回，写入失败（`MkdirAll` / `WriteFile` 的错误被 `_ =` 吞掉）就会导入少文件的技能。
- **改法**：`skillstore` 新增 `CheckFiles`（与导入文件夹同一套规则：`skillpkg.CleanRel` 安全路径、最多 `MaxEntries` 个文件、单文件 `MaxFileBytes`、总量 `MaxTotalBytes`，跳过 `.git/`，清理后重名报错）和 `ImportFiles`（直接把内存里的文件存成技能版本），`ImportDir` 改为读目录后调用 `ImportFiles`，规则只有一份。`ImportPack`：单个文件按 zip 头里的大小超过 10 MB 直接拒绝，读取上限改为 `MaxFileBytes+1` 并在超出时报错；同名条目报错；所有技能先过 `CheckFiles` 再导入任何技能或建任何任务；导入时用 `ImportFiles`，不再落临时目录。没有加新的限制（10 MB 是技能已有的上限），没有界面改动。
- **测试**：`TestPackImportKeepsLargeSkillFileWhole`（9 MB 多的文件导入后逐字节一致；旧代码得到 8388608 字节）；`TestPackImportRejectsBadSkillFilesBeforeImport`（超 10 MB、Windows 设备名 `CON.txt`、同一路径两次，都报错且不建技能和任务；旧代码前一、三项不报错）；`skillstore.TestCheckFiles`。`go test ./...`、`go vet ./...`（另对 GOOS=windows/darwin vet 改动包）、`gofmt -l` 通过。
- **性能**（`BenchmarkImportPack`：一个技能 300 个 4 KB 文件 + 1 个 4 MB 文件，`-benchtime 20x -count 5`，本机 8 核 Xeon）：每次导入 46–54 ms → 28–31 ms；内存分配 27.4 MB → 14.0 MB；分配次数 25.3k → 18.0k。省下的是写临时目录再整棵读回的那一趟。

**心得**：「读到上限就停」的 `LimitReader` 只有配合「读满上限就报错」才是限额，单独用就是静默截断；限额应该和下游真正的上限一致（多读 1 字节判断超限），而不是另写一个更小的数。

**参考**：helm/helm `pkg/chart/loader/archive/archive.go` 的 `LoadArchiveFiles`：解包时直接缓冲到内存里的文件列表、不落临时目录，并在 `LimitReader` 读到的字节数少于头里声明的大小时报错而不是截断（只借思路，不抄代码）。

**后续想法**：
- `ImportPack` 在导入第二个技能失败时，第一个技能已经入库（技能有版本，不会坏数据，但会多出一个版本）；可以先全部校验后在一个事务里提交。
- 官方「每日资讯摘要」预设建任务时写死 `TimeoutMinutes: 15`，与「先不设限」矛盾，可以改成 0（用户之后可在任务里自己加时长上限）。
- `official.go` 生成摘要包仍写临时 zip 再读回，可以直接传内存里的字节。

### 2026-11-25（续 6）：官方「每日资讯摘要」预设不再写死 15 分钟超时；同样设置重复点「生成任务」不再多建任务和按钮（业务逻辑矛盾 + BUG）

- **问题 1（与「先不设限」矛盾）**：`applyDigestPack` 建任务时写死 `TimeoutMinutes: 15`，而任务表单、工作流编辑器、普通新建任务默认都是 0（不限）。摘要任务抓多个源、调用模型再发送，15 分钟到点被强行取消，用户在表单里也看不出这个限制是从哪来的。
- **问题 2（去重失效）**：`ImportPack` 按 zip 的 sha256 去重，前端也有「已生成过」的提示（`of.pack_dup`），但预设包里带 `created_at: time.Now()`，技能文件又按 map 随机顺序写入 zip，所以同样设置每次生成的字节都不同，去重从未生效：每点一次就多一个暂停的摘要任务和一个主页按钮。
- **做法**：预设任务改为 `TimeoutMinutes` 0（用户之后可在任务里自己加时长上限）；预设包不写 `created_at`、文件按名字排序，同样设置得到同样字节；`ImportPack` 拆出 `importPackBytes`，预设直接传内存里的 zip，不再写临时文件再读回。顺带检查了其他默认值：任务表单（`timeout_minutes: 0`、`budget_usd` 空）、工作流编辑器（`timeout_minutes: 0`、`budget` 0）、`app.go` 会话转任务（0）、包导入（照搬包里的值）都没有隐藏限制。
- **测试**：`TestDigestPackApply` 增加：时长为 0；隔 1 秒同样设置再点一次 → `duplicate: true`、同一个任务 ID、按钮只有一个；改了设置再点 → 新任务。旧代码分别在「preset timeout 15/15」和「second apply duplicate:false」处失败。`go test ./...`、`go vet ./...`（另对 GOOS=windows/darwin vet `internal/app`）、`gofmt -l` 通过。
- **性能**：只少一次临时文件写入和读回（包约几 KB），不单独给数据。

**心得**：「按内容哈希去重」要求生成方是确定性的——时间戳和 map 遍历顺序都会悄悄让哈希每次不同，去重代码和提示文案都在，却从不触发。写这类去重时应配一条「同样输入生成两次」的测试。

**后续想法**：
- `ImportPack` 多技能导入仍不在一个事务里（见上一条）。
- `ExportPack` 也按 map 顺序写技能文件并带 `created_at`；导出的包本来就是一次性的，不影响去重，但如果以后要比较导出包是否变化，可以同样排序。

### 2026-11-26：导入工作流包先检查所有任务再动手，导入的任务一开始就是暂停待审；中途失败不再留下半个导入（BUG，数据重复 / 未审先跑）

这是 2026-11-26 04:00 Asia/Shanghai 的优化，接上一轮记下的「`ImportPack` 多技能导入不在一个事务里」。

- **问题**：`ImportPack` 先校验了技能，但任务只在导入时才由 `Tasks.Create` / `UpdateSpec` 检查。包里第二个任务的 cron 写错、时长超过 1440 分钟、缺名字或提示词、同一技能挂两次、或挂了 16 个以上技能时：技能已经入库，第一个任务已经建好，包却没有记下「已导入」，修好包再导入就多出一份任务。更糟的是任务先以 `active` 建出来，再 `UpdateSpec` 挂技能，最后才 `Pause`（错误被忽略）：`UpdateSpec` 失败时（同一技能两次、技能过多）任务停在**启用且没有技能**的状态，带 cron 的会按时直接跑，违背「导入的任务先暂停待审」。
- **改法**：
  - `tasksvc.CheckCreate`：把 `Create` 的输入检查（名字 / 提示词、时长 0–1440、初始状态、cron 能解析）抽成不写库的函数，`Create` 自己也调它，规则只有一份；`MaxSkillBindings` 常量取代写死的 16。
  - `CreateInput.PauseKind`：以暂停状态创建时，在建任务的同一事务里写入暂停原因和时间。包导入的任务直接建成「暂停 · 来自工作流包」，不再有先启用后暂停的空档。
  - `importPackBytes`：在导入任何技能、建任何任务之前，逐个任务跑 `CheckCreate`、检查技能数和重复技能；技能按名字排序导入（结果里的技能顺序固定）。之后若仍因数据库错误失败，把本次已建的任务归档，包不记为已导入，下次导入重新开始。技能版本按内容去重、不可变，失败时留下的技能版本再导入会复用，不需要回滚。
  - 没有新增任何限制：检查的都是 `Create` / `UpdateSpec` 原本就会拒绝的情况，只是提前到动手之前。
- **测试**：`TestPackImportChecksAllTasksBeforeImport`（第二个任务 cron 错、时长 2000、时长 -1、缺提示词、缺名字、同一技能两次、17 个技能，都报错且不建任务、不导入技能；旧代码前五项留下 1 个任务，「17 个技能」留下 2 个任务——第二个是启用且无技能的，「同一技能两次」报的是内部 ID 错误）；`TestPackImportTasksStartPausedAndFailedImportArchives`（导入的任务状态 `paused`、原因 `pack`、有暂停时间；用 SQLite 触发器模拟建第二个任务时磁盘写满，第一个任务被归档，去掉故障后再导入不算重复并建出两个任务；旧代码第一个任务停在暂停而非归档）。`go test ./...`、`go vet ./...`（另对 GOOS=windows/darwin vet `internal/app`、`internal/tasksvc`）、`gofmt -l` 通过。
- **性能**：不是性能改动；多一次 cron 解析（每个任务微秒级），少一次 `Pause` 事务。

**心得**：跨多个服务的导入做不成一个数据库事务时，「先把下游会拒绝的全部检查完再动手」+「可变的东西失败时撤回、不可变的按内容复用」就够了；检查函数要从下游抽出来共用，而不是在上游另写一份规则。「先建再改状态」的写法要警惕中间态：状态应该在创建那一刻就是对的。

**参考**：helm/helm `pkg/action/install.go`：`RunWithContext` 在创建任何资源前先用 `existingResourceConflict` 检查全部资源；`failRelease` 在设了 `RollbackOnFailure` 时卸载已建的部分（只借思路，不抄代码）。

**后续想法**：
- `DuplicateTask` 建出的暂停任务没有暂停原因（`pause_kind` 为空），可以用 `PauseKind` 补上「复制后待审」。
- 包导入的任务仍是先建 v1 再 `UpdateSpec` 出 v2（挂技能）；`Create` 可以直接接受约束、允许的工具和技能，一步建成一个版本。
- `ExportPack` 仍按 map 顺序写技能文件并带 `created_at`；一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-26（续）：复制出的任务一开始就写明「副本待启用」和复制来源，不再是没有原因的「已暂停」（业务逻辑矛盾 / 可见性）

这是 2026-11-26 07:47 Asia/Shanghai 的优化，接上一轮后续想法「`DuplicateTask` 建出的暂停任务没有暂停原因」。

- **问题**：`Duplicate` 为免副本和原任务同时按计划运行，建出来就是暂停，但 `pause_kind`、`paused_at` 都是空的。列表和详情只显示一个光秃秃的「已暂停」，没有 tooltip、没有说明条，看起来像用户自己停的；而包导入的任务同样是「建出来就暂停待审」，却有「待启用」和说明。同一种状态两种表现。
- **改法**：`tasksvc` 新增 `PauseCopy = "copy"`；`Duplicate` 在插入任务的同一事务里写 `pause_kind='copy'`、`pause_detail=源任务名`、`paused_at=现在`（和 `Create` 写 `PausePack` 的方式一致）。前端 `PAUSE_KINDS` 加 `copy`：标签「副本待启用 / Copy · to review」（info 色，同包导入），tooltip「复制自「源任务名」，检查无误后再启用 · 时间」，详情页说明条讲清为什么暂停、点「恢复」启用。源任务名经 `esc` 转义。恢复时照常清空原因；之后的自动暂停（预算等）不会改写第一个原因。没有新增任何限制，副本暂停是原有行为。
- **测试**：新增 `TestDuplicateRecordsPauseReason`（返回值和数据库里都是 `copy` + 源任务名 + 时间；再触发预算暂停不改写；恢复后全部清空；源任务不受影响）；`TestDuplicateTask` 断言接口返回 `pause_kind/pause_detail/paused_at`；`pause_reason_test` 更新 `PAUSE_KINDS` 并检查中英文 `pz.pill_copy / pz.why_copy / pz.note_copy`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`scripts/check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-26-0800-copy-pause-reason-{zh-CN,en,tide-zh-CN,midnight-zh-CN,list-zh-CN}.png`（1024×655，无横向溢出）。
- **不是性能改动**（插入事务里多一条按主键的 UPDATE）。

**心得**：「状态 + 原因 + 时间」要在进入状态的那一刻一起写；任何一条创建路径漏写原因，界面就只能退回最模糊的说法。新增一种暂停原因时，前端白名单、标签/tooltip/说明条三处文案和测试里的清单要一起改。

**参考**：kubernetes/apimachinery `pkg/apis/meta/v1/types.go` 的 `Condition`：`reason` 必填且不能为空、`lastTransitionTime` 必填，`message` 给人看（只借思路，不抄代码）。

**后续想法**：
- 任务文件导入（`task_transfer.go` 的 `createImported`）在不启用时走 `applyTaskExtras` → `SetStatus`，原因被记成「手动暂停」，而且是先建成 active、再设计划、最后暂停；可以像包导入一样建出来就带「导入待审」原因。
- 包导入的任务仍是先建 v1 再 `UpdateSpec` 出 v2；`ExportPack` 仍按 map 顺序写技能文件；一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-26（续 2）：从任务文件导入的任务一开始就是「导入待启用」，不再先启用、再被记成「手动暂停」（业务逻辑矛盾 / 可见性）

这是 2026-11-26 11:50 Asia/Shanghai 的优化，接上一轮后续想法「任务文件导入（`createImported`）把原因记成手动暂停，而且先建成 active」。

- **问题**：任务列表「导入」（`POST /api/tasks/import`，`tidebot.tasks` 文件）默认不启用，但 `createImported` 先用 `Tasks.Create` 建出 **active** 的任务，再 `UpdateSpec` 挂技能、设预算、`SetSchedule`，最后 `applyTaskExtras` 里 `SetStatus(paused)`。结果：① 原因被记成 `user`，列表和详情显示「手动暂停 · 时间」，像是用户自己停的；而工作流包导入、复制出的任务同样是「建出来就暂停待审」，却有「待启用」标签和说明条——同一种状态三种表现。② 配置过程中任务处于启用状态（虽然那时还没有 cron，不会被调度，但「启用且没有技能/预算」的中间态不该存在）。
- **改法**：`tasksvc` 新增 `PauseImport = "import"`；`createImported` 用 `InitialStatus: "paused"` + `PauseKind: PauseImport` 建任务，原因和时间在建任务的同一事务里写入（复用上上轮给包导入加的 `CreateInput.PauseKind`）。选择「导入后启用」且文件里是启用的条目，照旧由 `applyTaskExtras` 在最后切成 active（原因清空）；不启用的条目 `SetStatus(paused)` 遇到已暂停的任务不改写原因。前端 `PAUSE_KINDS` 加 `import`：标签「导入待启用 / Imported · to review」（info 色，同包导入和副本），tooltip「从任务文件导入，检查无误后再启用 · 时间」，详情页说明条讲清为什么暂停、检查什么、点「恢复」启用。没有新增任何限制，导入默认暂停是原有行为。
- **测试**：`TestTaskExportImport` 增加：用 SQLite 触发器记录任务行任何一刻处于 active，导入（不启用）后为 0 次；`pause_kind` 为 `import`、有暂停时间，详情接口返回同样字段；`enable=true` 的导入是 active 且原因为空。旧代码在「import pause reason "user"」处失败。`TestPauseReasonUI` 更新 `PAUSE_KINDS` 并检查中英文 `pz.pill_import / pz.why_import / pz.note_import`。`go test ./...`、`go vet`（含 GOOS=windows/darwin vet `internal/webui`）、`gofmt -l`、`scripts/check-i18n.py`、`node --check` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-26-1150-import-pause-reason-{zh-CN,list-zh-CN,tide-zh-CN,midnight-zh-CN}.png`（1024×655，无横向溢出，无页面错误）。
- **不是性能改动**（少一次暂停事务）。

**心得**：上一轮「状态 + 原因在进入状态那一刻一起写」的修法只覆盖了包导入和复制，第三条创建路径（任务文件导入）照旧漏掉——修这类问题时应把所有「建出来就暂停」的入口一次列全（`rg 'InitialStatus|SetStatus\(.*paused'`），而不是只修报告到的那条。

**参考**：kubernetes/apimachinery `pkg/apis/meta/v1/types.go` 的 `Condition`（`reason` 必填，用机器可读的原因区分来源）——思路同上一轮，只借思路，不抄代码。

**后续想法**：
- 任务文件导入的任务仍是先建 v1 再 `UpdateSpec` 出 v2，预算、策略、标签也在建任务之后分别写；可以和包导入一起让 `Create` 一步接受约束、工具和技能。
- `applyTaskExtras` 在 `SetStatus` 之后才写策略和标签，「导入后启用」时有极短的启用但策略未写的窗口（无 cron 前不会调度，影响小），可以把启用移到最后。
- `ExportPack` 仍按 map 顺序写技能文件；一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-26（续 3）：新建 / 导入的任务把技能、运行方式和推理强度直接写进 v1，历史里不再有一个没有技能的 v1（业务逻辑矛盾）

这是 2026-11-26 15:50 Asia/Shanghai 的优化，接前几轮后续想法「包导入的任务仍是先建 v1 再 `UpdateSpec` 出 v2；`Create` 可以直接接受约束、工具和技能」。

- **问题**：`tasksvc.Create` 只接受提示词、目录、超时等基本字段，于是三条创建路径都是「先建 v1，再马上 `UpdateSpec` 出 v2」：WebUI 新建任务（带技能、运行方式或推理强度时，v2 原因「bind skill」）、任务文件导入（v2「imported」）、工作流包导入（v2「imported from pack …」）。结果：① 刚建的任务历史里就有两个版本，v1 是一个**用户从没保存过**的「没有技能、没有运行方式」的任务，点「回滚到 v1」会悄悄丢掉技能、退回旧的默认权限档；② 两次提交之间若失败，要靠「归档半成品」兜底。
- **改法**：`CreateInput` 新增 `Spec *Spec`（技能、运行方式、推理强度、约束、允许的工具、预算一起进 v1；名称、提示词、目标、提供商、目录、超时、工作流仍以输入字段为准）和 `Reason`（v1 在历史里的原因，空则仍是「create task」）。`CheckCreate` 对 `Spec` 做和 `UpdateSpec` 一样的检查（运行方式、推理强度、`NormalizeBindings`、技能组合来源格式），`Create` 规整绑定、校验技能组合来源版本、`CheckTarget`（工作流任务不能再绑技能），全部通过才在一个事务里写任务行和 v1。三条路径都改为一次 `Create`：WebUI 新建工作流任务时丢弃表单里的技能字段（原来也不会写入）；任务文件导入 v1 原因「imported」；包导入 v1 原因「imported from pack 名称」。没有新增任何限制，没有界面改动。
- **测试**：新增 `TestCreateWithSpecIsOneVersion`（只有 1 个版本，内容含技能（规整为 primary / follow）、运行方式、推理强度、约束、工具、预算，输入字段覆盖 Spec 里的提示词；原因记为「imported」，不传时仍为「create task」）、`TestCreateWithBadSpecWritesNothing`（非法运行方式 / 推理强度、重复技能、pinned 无版本、工作流 + 技能都被拒，任务表和版本表都为空）；`TestTaskCompositionEditAndTransfer` 断言 WebUI 新建和任务文件导入都只有 1 个版本且 v1 含技能；`TestPackImportKeepsLargeSkillFileWhole` 断言包导入的任务只有 1 个版本。旧代码在这两处断言失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动**：每建一个带技能的任务少一次版本提交事务；`BenchmarkImportPack`（50 次 ×3）前 22.4 / 23.1 / 24.0 ms/op，后 21.9 / 21.9 / 24.0 ms/op，差别在噪声内（耗时主要在技能入库）。不是 UI 改动，没有截图。

**心得**：「创建」和「更新」各有一套字段时，调用方自然会「先建个空壳再更新」，版本化实体里这会把空壳变成一个可回滚的假版本。创建接口应接受和更新一样完整的内容，并做同样的校验。

**参考**：healthchecks/healthchecks `hc/api/views.py` 的 `create_check` 与 `update_check` 共用 `_update(check, spec, v)`：创建时先用完整 spec 校验，再一次性保存，而不是先存一个默认 Check 再改（只借思路，不抄代码）。

**后续想法**：
- WebUI 新建、任务文件导入仍在 `Create` 之后分别写预算策略、计划、状态、执行策略和标签（`applyTaskExtras`），失败时靠归档兜底；`applyTaskExtras` 里启用仍在写策略和标签之前，可以把启用挪到最后。
- `app.EnsureTask`、`tasks.create` RPC 仍只建基本字段；agentctl 若以后要带技能建任务，可以直接用 `CreateInput.Spec`。
- `ExportPack` 仍按 map 顺序写技能文件；一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-26（续 4）：保存任务表单时先暂停、最后才启用，半途失败不再留下一个已启用的任务（BUG，未配好先跑）

这是 2026-11-26 19:50 Asia/Shanghai 的优化，接上一轮「后续想法」里的「`applyTaskExtras` 里启用仍在写策略和标签之前」。

- **问题**：WebUI 新建 / 编辑任务、从任务文件导入任务都走 `applyTaskExtras`，顺序是「预算策略 → 计划 → 状态 → 执行策略 → 标签」。
  - 新建任务不管表单开没开都先以 `active` 建出来，带 cron 的从建出来那一刻就在调度器眼里；用户没勾「启用」的任务也会先「启用」一下再被暂停。
  - 启用写在执行策略和标签之前：保存时后两步失败（磁盘满、库被锁），接口报 400，但任务已经是启用状态。新建的会被归档兜底，中间仍有一段「启用且带计划」的空档；编辑一个已暂停的任务时打开启用、保存失败，任务就停在**启用**状态，用户看到的却是保存失败。
  - 「停用并改计划」时先写新计划、再暂停：两步之间任务以启用状态挂着新的下次运行时间。
- **改法**：
  - `applyTaskExtras`：表单要停用时第一步就暂停；表单要启用时，等预算、计划、执行策略、标签都写好后最后一步才启用。任何一步失败，要启用的任务保持原来的未启用状态；暂停方向本来就安全，所以先做。
  - `createTaskLocked`：WebUI 新建的任务以 `paused` + 暂停原因「手动」建出（和以前「先建后暂停」留下的原因一样），表单要启用时由 `applyTaskExtras` 最后启用。任务文件导入本来就以「导入待启用」建出，现在启用同样挪到最后。
  - 没有新增限制，也没改任何默认值：默认仍是手动触发，计划 / 价格上限 / 时长仍由用户自己加。
- **测试**：`TestTaskFormEnablesLastPausesFirst`（用 SQLite 触发器记下任务每次变成 `active`，并让写标签失败）：新建带计划、要启用的任务写标签失败 → 400、任务归档、从未启用过；去掉故障后新建 → 启用、标签在、没有暂停原因；不启用的新建 → 暂停原因「手动」、从未启用过；已暂停任务打开启用但写标签失败 → 仍暂停；启用中的任务「停用 + 改计划」→ 先暂停再改计划。旧代码这五处分别是：启用过 2 次、不启用的也启用过 1 次、失败后停在 `active`、启用过 2 次、顺序是「先改计划再暂停」。`go test ./...`、`go vet ./...`（另对 GOOS=windows/darwin vet `internal/webui`）、`gofmt -l`、`scripts/check-i18n.py` 通过。
- **顺带**：`main` 上 CI 因 `TestTerminalPersistenceRollsBackEveryRelatedWrite` 失败（f0bf00a 起）。原因是测试断言 `cost_amount` 为 NULL，而该列是 `NOT NULL DEFAULT 0`，回滚后一定是 0；回滚本身是对的（状态仍是 `running`、结果为空、回调没写）。断言改成「费用仍为 0」，不改运行器代码。
- **不是性能改动**：新建要启用的任务多一次状态更新事务（微秒级），不要启用的少一次。不是 UI 改动，没有截图。

**心得**：一个对象要分几步写入时，「会让它开始干活」的那一步应放最后，「让它停下」的那一步应放最前；这样任何一步失败都只会停在更安全的一边，不需要靠事后归档补救。

**参考**：无外部项目参考；接的是本仓库上一轮记下的后续想法。

**后续想法**：
- `applyTaskExtras` 的几步仍是各自的事务；以后可以让 `tasksvc` 提供一次写入预算、计划、策略、标签和状态的接口，在一个事务里完成。
- `app.EnsureTask`、`tasks.create` RPC 仍只建基本字段；`ExportPack` 仍按 map 顺序写技能文件；一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做；运行 / 会话仍不记录推理强度。

### 2026-11-26（续 3）：工作流包保留任务的权限级别和推理强度；工作流任务不再被导出成普通提示词任务；技能文件按名字排序写入（业务逻辑矛盾 / 数据丢失）

这是 2026-11-26 23:45 Asia/Shanghai 的优化，接前几轮反复记下的「`ExportPack` 仍按 map 顺序写技能文件」，顺着读导出代码发现更要紧的两处丢失。

- **问题 1（与「先不设限」矛盾）**：`PackTask` 没有 `run_mode`、`effort`。一个「可执行命令」（exec）、推理强度 high 的任务导出成包再导入，变成 `run_mode=""`（按旧的 edit 运行，不能执行命令）、推理强度交给 Claude Code。用户在表单里也看不出是导入把权限降了。任务文件导出（`webui/task_transfer.go`）早就带这两个字段，包导出漏了。
- **问题 2（静默变成另一个任务）**：工作流任务（`workflow_id` 非空）导出时只写了提示词（即工作流的输入），导入后是一个拿输入当提示词、从不运行工作流的普通任务。Pack/1 没有放工作流定义的地方，现在导出直接报错并指向「导出为任务文件」，不写出半对的包。
- **问题 3**：技能文件按 map 顺序写入 zip，同样的任务每次导出条目顺序都不同。现在按技能首次出现顺序、文件名排序写入。
- **兼容**：旧包没有这两个字段，导入后仍是 `""`（不改变旧包的含义，也不替第三方包提权）。包里的权限级别 / 推理强度写错时，在导入任何技能和任务之前就报错（和 cron、时长等一起由 `CheckCreate` 检查）。
- **测试**：新增 `TestPackKeepsRunModeAndEffort`（exec + high 往返不变，未设置的任务仍为空）、`TestPackExportRefusesWorkflowTask`（报错且不写文件）、`TestPackExportSkillFilesInStableOrder`（20 个文件导出 5 次顺序一致且按名排序）；`TestPackImportRejectsBadTasksBeforeImport` 表格加「未知权限级别」「未知推理强度」两行。三条新测试在旧代码上都失败。`go test ./...`、`go vet ./...`（另对 GOOS=windows/darwin vet `internal/app`）、`gofmt -l` 通过。
- **不是性能改动，也不是 UI 改动**（包导出目前只在 RPC / `agentctl` 里），没有截图。

**心得**：同一个对象有两种导出格式时，新增字段要两边一起加；最好有一条「导出→导入→逐字段比较」的往返测试，否则漏掉的字段只会在用户发现权限变了时才暴露。格式表达不了的东西（这里是工作流）应当拒绝导出，而不是降级成看似成功的另一种东西。

**参考**：无外部项目参考；对照的是本仓库 `internal/webui/task_transfer.go` 的任务文件格式。

**后续想法**：
- 包仍不带 `max_budget_usd`、提供方名字、策略和标签（任务文件都带）；可以考虑让包的任务部分直接复用任务文件的条目格式。
- 包仍带 `created_at`，同样的任务两次导出哈希仍不同；如果要比较导出包是否变化，可以去掉或移出哈希范围。
- `app.EnsureTask`、`tasks.create` RPC 仍只建基本字段；一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做。

### 2026-11-27：悬停提示改由一个固定浮层显示，不再被卡片、表格滚动区或窗口边缘裁掉（BUG，1024×655 可用性）

这是 2026-11-27 04:00 Asia/Shanghai 的优化，接 11-23 两轮后续想法「带 `overflow: hidden` 的卡片里 `data-tip` 被裁切的 headless 检查」。

- **问题**：所有 `[data-tip]` 提示都是元素自己的 CSS `::after`，被任何 `overflow` 不是 `visible` 的祖先（首页 KPI 条 `.kstrip`、首页卡片 `.hc`、技能表 `.table-scroll`、设置里的 `small`）裁剪，靠近窗口右缘的也会伸出窗口。之前是逐个加 `left:auto; right:-4px` 之类的覆盖规则（styles.css 里已有 30 多条），新页面一加元素就再漏。新写的 `scripts/tip-check.py` 在 1024×655 下扫主要页面（首页、任务、运行、技能、工作流、会话、扩展、花费、按钮、设置 7 个分区、任务 / 运行 / 技能详情）：**中文 13 处、英文 14 处被裁**，例如首页「查看今天的运行」整条被 KPI 条盖掉 35 px、「暂停全部定时」被卡片切掉 45 px、会话「发送」按钮和运行页「继续」的提示伸出窗口、设置 › 安全里时间的完整日期被裁掉 107–126 px、技能下载按钮的提示伸出窗口。
- **改法**：新增 `src/tooltips.js`：`<body>` 上一个 `position: fixed` 的 `#tip-layer`（`role="tooltip"`，被提示元素临时加 `aria-describedby`），鼠标悬停（`pointerover`，触屏不弹）或键盘焦点（`:focus-visible`）时用 `textContent` 显示同一段 `data-tip` 文本。`tipPlace` 默认放上方；页面 CSS 把这个提示放到下方的（`top` 有值、`bottom: auto`），沿用下方；放不下就翻到另一侧，再横向 / 纵向夹到离窗口边 8 px 以内。提示文本变化（复制成功、实时计数）时跟着更新；元素被重画掉或鼠标离开（每 400 ms 查一次，只在显示期间）、Esc、切页面、窗口缩放时关闭；页面或它所在的滚动框滚动时跟着元素走，别处的日志自动滚动不影响。按钮自己的菜单打开（`aria-expanded="true"`）时不显示，等同原来 `.rr-btn` 的规则。`html.tip-js` 时 `::after` 一律 `display: none`，JS 没跑起来时仍是原来的 CSS 提示。三套主题共用 `--tip-bg` / `--tip-fg`，样式（12 px、6×8 内边距、最宽 280 px、阴影）和原来一致。原有的逐个对齐规则保留为无 JS 时的兜底，不再需要新增。
- **测试**：`TestTipLayerPlacement`（node 里跑 `tipPlace`：上方居中、要求下方、贴顶翻下、贴底翻上、右缘 / 左缘夹回 8 px、两边都放不下时夹在窗口内、比窗口还宽时贴左；另查文本用 `textContent` 不拼 HTML、`role` / `aria-describedby`、触屏不弹、键盘焦点、`::after` 让位规则和 `.tip-layer` 的 fixed / 不接收指针 / 主题色）。`scripts/tip-check.py` 改后 **27 → 0**；另用键盘 Tab 走首页 40 步，10 个带提示的元素都显示了正确文本，Esc 关闭；新建任务对话框里悬停 9 个提示，浮层都在对话框之上、没被盖住。`TestTipLayerNamesDoNotShadow`：所有源文件共用一个闭包，`tooltips.js` 的顶层名字不能和别的文件重名——第一版用了 `var tip`，覆盖了 `editors-import.js` 的 `tip()`，新建任务对话框直接报「tip is not a function」，而原有的 `go test ./...` 全部通过，是 headless 打开对话框时才发现的。`go test ./...`、`go vet ./...`、`gofmt -l`、`check-i18n.py`、`node --check` 通过。
- **体积**：app.js 763.4 KB / gzip 212.4 KB → 766.8 KB / 213.5 KB（+1.1 KB gzip）；styles.css gzip 45.1 → 45.2 KB。没有常驻定时器（只在提示显示时有一个 400 ms 检查）。
- **截图**：`/workspace/tidebot-shots/2026-11-27-0400-tip-layer-home-{zh-CN-graphite,en-tide,zh-CN-midnight}.png`（1024×655，悬停首页「今日运行」，原来整条被 KPI 条裁掉）。

**心得**：提示框挂在触发元素里，就要和它所有祖先的 `overflow` 打交道，逐个打补丁永远补不完；挂到最外层再按窗口算位置，一次解决。前端源文件拼成一个闭包，新文件的顶层名字要先查重，最好有测试兜住。检查也要能自动跑：伪元素拿不到 `getBoundingClientRect`，但可以从计算样式（`width`、`left/right/top/bottom`、`transform` 矩阵）算出它的框，再和每个裁剪祖先比较。

**参考**：radix-ui/primitives `packages/react/tooltip/src/tooltip.tsx`（内容经 Portal 挂到触发元素之外，触发元素所在区域滚动时处理提示）；floating-ui/floating-ui `packages/core/src/middleware/flip.ts` 与 `shift.ts`（放不下就换边、再夹进边界）。只借思路，不抄代码。

**后续想法**：
- styles.css 里 30 多条逐个对齐 `::after` 的规则现在只在无 JS 时生效，可以在确认没有回归后精简。
- `tip-check.py` 只扫了每个页面初始可见的元素；对话框、抽屉、工作流编辑器里的提示可以再加几步打开操作后扫一遍。
- `scripts/flicker-check.py` 仍等待早已不存在的 `.qa`，跑不起来，应改成等 `#shell` 显示。
- `app.EnsureTask`、`tasks.create` RPC 仍只建基本字段；一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做（需要真模型 key）。

### 2026-11-27（续）：任务详情切换标签或换任务时，左侧任务列表不再闪骨架屏；修好 `flicker-check.py`（BUG，闪烁）

这是 2026-11-27 07:55 Asia/Shanghai 的优化，接上一轮后续想法「`scripts/flicker-check.py` 仍等待早已不存在的 `.qa`，跑不起来」。

- **问题**：
  - `flicker-check.py` 登录后等 `.qa`，这个元素早已不存在，脚本直接超时；它还把隐藏标签页里的骨架屏也算成闪烁（技能详情未打开的「文件」页一直带着骨架屏，每次误报 59 帧）。
  - 修好脚本后实测：任务详情的左侧任务列表（宽度 ≥ 1280 默认展开，窄屏点「任务列表」展开）每次重新挂载都从 `tasks = null` 开始，先画骨架屏再请求 `/api/tasks`。切换「概览 / 需求 / 运行 / 历史」标签、在列表里点另一个任务、或者后台数据变化触发软刷新，整页重挂，列表就闪一次骨架屏。本机延迟几乎为零时只有 1–2 帧，远程 WebUI（150 ms 延迟）每次 10–18 帧。页面主体早已有 SWR 缓存（`api-connection.js`），只有这个列表绕过了它。
- **改法**：
  - `taskRailView.tasks` 跨挂载保存列表最近一次的数据；没有时用任务列表页刚加载的 `swr.cache["/api/tasks"]`（未过期、不是错误）。重新挂载时先用它立即画出列表，再照常请求一次刷新（请求数不变）；数据没变不重画，变了才重画。只有从未加载过时才显示骨架屏。列表拿到新数据时顺带 `swrPut`，回到任务列表页也是最新的。
  - `showLogin` 清空列表缓存并调用 `swrClear()`：会话失效或退出后，下次登录不会先画出登录前缓存的页面数据（原来 SWR 缓存在退出后仍保留最多 5 分钟）。
  - `flicker-check.py`：改等 `#shell` 显示；只统计真正显示在屏幕上的骨架屏（`getClientRects()`）；加上「在列表里换一个任务」这一步；`API_DELAY_MS=150` 用 Chromium 自带的网络限速模拟远程 WebUI（请求仍并行；Playwright 同步 `route` + `sleep` 会把并行请求串行化，数字失真，弃用）；优先用系统 Chrome，没有再用 Playwright 自带的。
- **数字**（演示实例，1440×900，各跑两次结果一致）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 150 ms 延迟：任务详情 6 次切换（进入、4 个标签、换任务）的骨架屏帧 | 75（10–18 / 次） | 0 |
| 150 ms 延迟：全部 28 次切换的骨架屏帧 | 90 | 6（剩下的是技能详情的版本对比，见后续想法） |
| 本机无延迟：全部 28 次切换 | 3 帧，2 次切换有闪烁 | 0 帧，0 次 |
| app.js | 766.9 KB / gzip 213.49 KB | 767.3 KB / gzip 213.62 KB |

- **测试**：`TestTaskWorkbenchNavigation` 扩充：重新挂载立即画出缓存列表、不出骨架屏、仍发一次刷新请求；刷新数据相同不重画、不同则重画并更新两份缓存；已离开的页面晚到的应答不写缓存；没有列表缓存时用任务列表页的 SWR 缓存；SWR 缓存过期或是错误时不用、显示骨架屏；`showLogin` 清空缓存。`go test ./...`、`go vet ./internal/webui`、`gofmt -l`、`check-i18n.py`、`node --check static/app.js` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-27-0800-task-rail-cached-{zh-CN,1440-zh-CN}.png`（切到「运行」标签 30 ms 后列表已有 5 项、没有骨架屏；1024×655 无横向溢出）。

**心得**：页面已经有统一的 SWR 层时，自己发请求的局部组件（这里是任务列表）最容易漏掉，测量脚本一坏就看不出来——测量工具本身也要能跑、能在 CI 外复现。限速要用浏览器自带的网络模拟，拦截请求再 `sleep` 会把并行请求变成串行，测出的是另一个问题。

**参考**：vercel/swr `src/_internal/utils/cache.ts` 与 `src/index/use-swr.ts`（组件重新挂载时先返回缓存，再在后台重新验证，数据相同不触发重画）；只借思路，不抄代码。

**后续想法**：
- 技能详情首次进入时「版本对比」区域在 150 ms 延迟下仍有约 6 帧骨架屏，可以同样先用缓存或延后 150 ms 才显示骨架屏。
- `flicker-check.py` 可以加 1024×655 一轮（列表默认收起）并纳入会话、工作流页面。
- 一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做；`app.EnsureTask` / `tasks.create` RPC 仍只建基本字段。

### 2026-11-27（续 2）：技能详情页少两次请求，打开时不再闪骨架屏；版本对比随版本列表一起返回（性能 / 资源浪费 / 闪烁）

这是 2026-11-27 11:50 Asia/Shanghai 的优化，接上一轮后续想法「技能详情首次进入时『版本对比』区域在 150 ms 延迟下仍有约 6 帧骨架屏」。

- **问题**：实测发现那 6 帧其实不是版本对比，而是**整页骨架屏**：技能详情页一打开就并发 6 个请求（技能列表、版本列表、优化设置、提案、金丝雀对比、仓库来源），再加上常驻的 `/api/events` 和通知中心，超过浏览器对同一主机 6 个连接的上限，第 6 个请求要排到第二轮，页面在 200 ms 骨架屏定时器之后才画出。其中 `skills.compare` 只有金丝雀在跑时才有结果，其余时候每次访问都被服务端以「no canary running」拒绝（意图预取也每次都多发一次）。技能有两个以上版本时，页面画出后才开始请求版本对比，「版本对比」区域还要再闪一轮骨架屏。另外切换对比版本时没有请求序号，快速切换两次可能先到的旧结果覆盖新结果。
- **改法**：
  - `GET /api/skills/<id>/versions?diff=1[&a=&b=]` 多带一个 `diff`：地址里指定的两个版本（都属于这个技能时），否则「当前版本 vs 它的父版本（没有就用最新版本的前一个）」，与前端原来的选法一致；同一版本则不读文件，直接返回空对比。不带 `diff=1` 时响应不变，`/diff` 接口不变（抽出 `skillDiff` 共用）。
  - 前端 `skillVersionsPath()` 在「版本对比」标签下请求带对比的版本列表，「文件」标签下不带；页面拿到的对比正是要显示的那对时直接画进页面，不再先放骨架屏。意图预取用同一个函数，请求的 key 一致，悬停后点击仍不发第二次。
  - `skills.compare` 改为等版本列表和提案回来后、确有金丝雀（`canary` 指针或提案状态为 canary）才请求；意图预取不再预取它。
  - 切换对比版本：加 `dgen` 丢掉过时的应答；旧对比变暗（`.diff-host.busy`，与文件浏览器同样的 0.55 透明度）保留到新对比到达，不再空白。
- **数字**（演示实例，1440×900，Chromium 网络模拟 150 ms 延迟，各跑 2–3 次）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| `flicker-check.py`：28 次切换的骨架屏帧（单版本技能） | 6–7（全在技能详情） | 0 |
| 两个版本的技能：打开到对比内容可见 | 481–488 ms | 173–184 ms |
| 两个版本的技能：骨架屏帧（整页 + 版本对比） | 16–17 | 0 |
| 打开技能详情的请求数（含通知中心等） | 8 | 6 |
| 本机无延迟：打开到对比可见 | 31–42 ms，1–2 帧骨架屏 | 23–25 ms，0 帧 |
| app.js（gzip -9） | 767.3 KB / 213.62 KB | 768.1 KB / 213.90 KB |

- **测试**：新增 `TestSkillVersionsOpeningDiff`（单版本对自己、无 `diff=1` 不带、默认是当前 vs 父版本、回滚到 v2 后是 v1→v2 而不是最新版本、地址指定的一对与 `/diff` 结果一致、不属于该技能的版本回落到默认）；`TestSkillDetailRequests`（`skills.compare` 只在金丝雀分支请求、首个对比取自版本列表、预取与页面用同一路径、过时应答被丢弃；node 里跑 `skillVersionsPath` 的 5 种地址）。`TestIntentPrefetch`、`TestReadRequestDeadlines` 按新的 4 个预取请求更新（拒绝缓存的例子改用 `skills.proposals`）。`go test ./...`、`go vet`（含 GOOS=windows/darwin 的 `internal/webui`）、`gofmt -l`、`check-i18n.py`、`node --check` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-27-1150-skill-opening-diff-{zh-CN,en}.png`（1024×655，两个版本的技能，打开即显示 v1→v2 对比；点两次「⇄」后地址和对比都正确，无横向溢出、无脚本错误）。

**心得**：先确认闪的是哪一块再动手——上一轮记的「版本对比骨架屏」按逐帧记录骨架屏所在元素一看，其实是整页骨架屏，根因是请求数超过了浏览器每主机 6 个连接。HTTP/1.1 下页面首屏的并发请求数本身就是性能预算；一个「多数时候必然被拒绝」的请求不只是浪费服务端，还会把别的请求挤到第二轮。

**参考**：无外部项目参考；思路是把依赖上一请求结果的第二个请求并入第一个（服务端按同样规则选默认值），类似 GraphQL / BFF 的「一个页面一次往返」。

**后续想法**：
- 技能详情仍为了找一个技能请求整个 `/api/skills`；可以加 `GET /api/skills/<id>` 或让版本列表带上技能本身，再省一个请求。
- `flicker-check.py` 可以记录骨架屏所在元素（本轮的 `skprobe` 做法），并加一个多版本技能的步骤；`demo-webui.sh` 里的技能只有一个版本。
- 其他详情页（运行详情、工作流编辑器）也可以按「首屏请求数 ≤ 5」检查一遍。
- 一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做；`app.EnsureTask` / `tasks.create` RPC 仍只建基本字段。

### 2026-11-27（续 3）：工作流编辑器首屏请求一轮发完、悬停即预取；切换步骤不再重复请求技能组合和版本（性能 / 资源浪费）

这是 2026-11-27 15:50 Asia/Shanghai 的优化，接上一轮后续想法「其他详情页（运行详情、工作流编辑器）也可以按首屏请求数检查一遍」。

- **问题**：
  - 工作流编辑器先等技能、技能组合、工作流、设置 4 个请求，画出页面后才请求「运行历史」，历史区总是比页面晚一个往返；这个请求还绕过了页面缓存（`swr.on` 已关），每次进入都重新请求。
  - 意图预取（`prefetchReqs`）只覆盖首页、任务、运行、技能，工作流库、编辑器和工作流执行页悬停时什么都不预取。
  - 每选中一个步骤，`skillBindingEditor` 都会重新建一次，再各发一次 `/api/skill-sets` 和每个技能的 `/versions`（页面早已拿到技能组合）；版本下拉先画成只有「最新」，应答回来再重画一次。
- **改法**：
  - 新增 `workflowEditorPaths(id)`：编辑器首屏的 5 个请求（新建时 3 个），渲染和预取共用，缓存 key 一致。运行历史和其余请求在同一刻、经页面缓存发出，页面画好后直接用同一个 Promise 填历史。
  - `prefetchReqs` 加 `#/workflows`（列表）、`#/workflows/<id>`（编辑器 5 个，`new` 3 个，不超过 `PF_MAX` 6）、`#/workflow-runs/<id>`。
  - `skillBindingEditor` 接受 `options.sets`（有就不再请求技能组合）和 `options.versions`（多个编辑器实例共用的版本表）；工作流编辑器传入已有的技能组合和一张页面级版本表。任务表单、运行对话框等其他调用不传，行为不变。
  - 没有新增任何限制，没有界面布局改动。
- **数字**（演示实例 + 一个两步工作流，1024×655，Chromium 网络模拟 150 ms 延迟，各跑 2 次）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 直接打开编辑器：页面可见 | 237–246 ms | 213–214 ms |
| 直接打开编辑器：运行历史可见 | 390–393 ms | 213–214 ms |
| 悬停 250 ms 后点击：页面可见 | 218–223 ms | 70–79 ms |
| 悬停 250 ms 后点击：运行历史可见 | 374–375 ms | 70–79 ms |
| 打开编辑器的请求数（不含 `/api/events`） | 8 | 7 |
| 在画布上切换步骤 4 次的请求数 | 8 | 0 |
| 骨架屏 / 空白帧 | 0 / 0 | 0 / 0 |
| app.js（gzip -9） | 768.1 KB / 213.90 KB | 768.6 KB / 214.06 KB |

- **测试**：新增 `TestWorkflowEditorRequests`（编辑器经 `workflowEditorPaths` 一轮发出、历史不再画完后才请求；node 里跑 `workflowEditorPaths` 的已有 / 新建两种；独立的 `skillBindingEditor` 仍自己请求技能组合和版本；传入 `sets`/`versions` 时建 3 次只请求一次版本、不请求技能组合，且下拉里显示传入的组合和版本）。`TestIntentPrefetch` 加工作流库、编辑器、新建、执行页的预取 key，`#/workflow-runs` 不预取。`go test ./...`、`go vet`（含 GOOS=windows/darwin 的 `internal/webui`）、`gofmt -l`、`check-i18n.py`、`node --check` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-27-1550-workflow-editor-prefetch.png`（1024×655，zh-CN，切换步骤 4 次后技能组合与版本下拉完整、无脚本错误；en 下同样 0 请求、无错误）。

**心得**：页面画好之后才发的请求最容易同时漏掉三件事：多一个往返、绕过页面缓存、预取够不着。能并行的请求就在渲染入口一起发出，哪怕结果要等页面画好才用。

**参考**：TanStack/router `packages/router-core/src/load-client.ts` 的 `preloadClientRoute`（由 `router.ts` 的 `preloadRoute` 调用；`defaultPreload: 'intent'` 时悬停即把目标路由所有 loader 一起跑掉，预加载与真正进入共用同一份匹配缓存）；只借思路，不抄代码。

**后续想法**：
- 运行详情页可以同样检查一遍首屏请求（日志、成本、会话轮次是否串行）。
- `skillBindingEditor` 在任务表单里仍是每次打开表单各请求一次技能组合，可以走页面缓存。
- 一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做；`app.EnsureTask` 仍只建基本字段（只在测试里用）。

### 2026-11-27（续 4）：运行详情页把「继续对话」随运行一起取回，运行绑定与运行同时请求（性能 / 闪烁）

这是 2026-11-27 19:47 Asia/Shanghai 的优化，接上一轮后续想法「运行详情页可以同样检查一遍首屏请求」。

- **问题**：新写的 `rd_open.py`（不入库）在 150 ms 延迟下实测运行详情页：一条已结束、下面接着会话（turn 0）的运行，页面要先等 `GET /api/runs/{id}`，再串行等 `GET /api/chat-sessions/{id}`（`runChatPreload`，fresh），然后才画出，比普通运行多一整个往返，还会先闪 6 帧整页骨架屏；悬停预取也只能预取运行本身，会话那一轮仍要等。`/api/capabilities/run-bindings` 则要等页面画好后才发。
- **改法**：
  - `GET /api/runs/{id}?chat=1` 在运行已结束（succeeded / failed / timeout / canceled）且是某个会话的 turn 0 时多带一个 `chat`，内容与 `GET /api/chat-sessions/{id}` 完全一致（抽出 `chatSessionDetail` 共用，含 `sig`、空 `turn_list` 为 `[]`、错误码）。不带 `chat=1`、后续轮次、未结束的运行、会话读取失败、未接会话服务时都不带，响应与原来相同。
  - 前端新增 `runDetailPath(id)`，渲染和意图预取共用同一个 key；`runChatPreload` 优先用随运行回来、id 一致的 `chat`，否则（旧服务端、读取失败）照旧单独请求。运行绑定改为与运行同时发出，`capLoadRunBindings` 接受已发出的 Promise。
  - 没有新增任何限制，没有界面布局改动。
- **数字**（演示实例，1024×655，Chromium 网络模拟 150 ms 延迟，从设置页进入，各跑 2 次）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 带会话的运行，直接打开：页面 + 对话可见 | 384–388 ms | 231–237 ms |
| 带会话的运行，悬停 250 ms 后点击 | 228–232 ms | 75–76 ms |
| 带会话的运行，整页骨架屏帧 | 6 | 0 |
| 首屏串行轮数（不含 `/events`、会话能力提议） | 3（运行 → 会话 → 绑定） | 1 |
| 普通运行（无会话），直接 / 悬停 | 约 248 / 98 ms | 211 / 72 ms（持平） |
| app.js | 768.6 KB / gzip 214.06 KB | 768.9 KB / gzip 214.20 KB |

- **测试**：新增 `TestRunDetailEmbedsChat`（`chat=1` 带出与会话接口逐字节相同的内容；无参数、`chat=0`、后续轮次、无会话、running / queued、读取失败、未接服务都不带，failed 运行带；node 下 `runChatPreload` 用随运行来的会话不发请求，缺失或 id 不一致时照旧 fresh 请求，后续轮次 / 运行中 / 无会话不请求；`runDetailPath`、`runBindingsPath` 编码）。`TestIntentPrefetch` 改为 `#/runs/<id>` 预取 `?chat=1`。`go test ./internal/webui`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`node --check` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-27-1947-run-detail-chat-embed.png`（1024×655，zh-CN，运行页下方的继续对话直接画出，无脚本错误）。

**心得**：「拿到 A 才知道要请求 B」的串行链，悬停预取也救不了（预取只知道链接本身）；在服务端顺手把 B 带回来才是一轮。用查询参数开关，其他调用方（实时轮询、刷新）的响应不变。

**参考**：TanStack/query `docs/framework/react/guides/request-waterfalls.md` 的「Single Component Waterfalls / Serial Queries」一节（依赖查询改由 API 一次返回，把瀑布拉平）；只借思路，不抄代码。

**后续想法**：
- 宽屏（≥1101 px）检查器里「当前任务」的三个请求仍等页面画好才发，150 ms 下有约 10 帧小区域骨架屏；可以在运行返回后、挂载前就发出，或在 `?chat=1` 同类参数里带上。
- 会话能力提议 `/api/capabilities/proposals?session_id=` 仍在挂载后才请求，可同样随会话一起返回。
- 一个会话仍只能有一份草稿；`dangerouslyDisableSandbox` 直接实测仍未做；`app.EnsureTask` / `tasks.create` RPC 仍只建基本字段。

### 2026-11-27（续 5）：一个会话可以同时改多个技能，每个技能一份草稿（产品模型 / 可用性）

这是 2026-11-27 23:45 Asia/Shanghai 的优化，接长期延后项「一个会话只能一个技能草稿」。

- **问题**：会话可以绑定多个技能（或从带多个技能的运行继续），但「改技能」只能建一份草稿：草稿存在时按钮被藏起来，想同时调两个配合使用的技能（比如「周报」和它调用的「数据整理」），只能先保存或丢弃前一份草稿再开下一份，前一份的改动不再参与后续轮次。后端 `StartChatDraft` 遇到另一个技能还会直接替换掉已有草稿。这与「会话里边聊边改技能 → 用户手动采用」的主路径矛盾。
- **改法**：
  - `draft.json` 改为 `drafts` 列表（按开始顺序，每个技能最多一份），每份记自己的起始版本、已保存的提案和文件夹；新草稿放在会话目录 `drafts/<技能>`（技能 id 经 `safeChatID` 处理，撞名加 `-2`）。旧文件的单份草稿读出时当作列表第一项，文件夹仍是原来的 `draft/`，不搬文件；手改文件里越界的路径不跟随。
  - 每一轮把所有草稿都换进技能暂存区；可修改 / 可执行命令会话里每份草稿各加一个 `--add-dir` 和一句说明，只读会话每份一句「不能改」。会话文件工具的根目录同样每份一个。
  - 接口：保存、采用的请求体，丢弃的 `?skill_id=` 指明技能；不指明时只有一份草稿照旧可用，多份时返回 400 `draft_which`，绝不猜。再次「改技能」同一个技能保留已有改动，不重新复制。响应新增 `drafts` 列表，顶层字段仍是本次操作的那份（否则第一份），旧页面不受影响。
  - 页面：草稿栏每个技能一行（名称、起始版本、状态、保存、采用、丢弃各自只作用于这一行）；「用草稿试跑」只在第一行出现一次（一轮会同时用上所有草稿）。只要还有没建草稿的技能，「改技能」就一直在，选择框只列这些技能。丢弃有未保存改动的草稿时，确认框写明是哪个技能、其他草稿不受影响。
  - 没有加任何限制：草稿数量只受会话本来能绑定的技能数约束；采用仍只在用户点击并确认后发生。
- **测试**：新增 `TestChatSkillDraftsSeveral`（两份草稿各自文件夹；一轮两个 `--add-dir`、两句说明、两份改动都进提示；不指明技能时保存 / 采用返回 `ErrChatDraftWhich`；保存、采用只动指明的技能；再开同一技能保留改动；丢弃一份另一份和已采用都在）、`TestChatSkillDraftLegacyState`（旧 `draft.json` + `draft/` 照常显示、暂存、保存，存回新格式仍指向旧文件夹；撞名加后缀；越界路径不跟随）、`TestChatDraftsSeveralUI`（node 下逐行渲染、名称转义、试跑只一次、保存 / 采用按状态可点、只读标记、「改技能」只列没有草稿的技能）；`TestChatDraftAPI` 补 `skill_id` 透传、过长 id 拒绝和 `draft_which` 码。原有草稿测试改用新签名后全部通过。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-27-2345-session-multi-drafts.png`（1024×655，石墨，zh-CN，两个技能各一行草稿：一份未改动、一份已存为 v2 待采用），另有 `-en-graphite`、`-zh-CN-tide`、`-zh-CN-midnight` 三张；无横向滚动、无脚本错误。

**心得**：把「单份状态」扩成列表时，保留旧字段的只读兼容（读时转成列表第一项、写时只写新格式），旧会话的文件夹原地不动，比做一次迁移更稳；操作接口在有歧义时明确报错，比默认挑一份安全。

**参考**：无外部借鉴，沿用本仓库 `skillstore.StageWith` 已支持的「技能 id → 草稿文件」多份映射。

**后续想法**：
- 草稿行目前右侧按钮宽度随「采用 vN」文案变化，多行时不完全对齐；可以考虑 CSS subgrid 让各行列宽一致（需确认 Linux WebKitGTK 版本支持）。
- 技能很多时草稿栏会变高，可考虑超过 3 行时折叠为「N 份草稿」摘要。
- `dangerouslyDisableSandbox` 直接实测仍未做（需要真模型 key）；`app.EnsureTask` / `tasks.create` RPC 仍只建基本字段。

### 2026-11-28：`agentctl tasks create` / `tasks.create` 建出与 WebUI 表单同样完整的 v1（产品模型 / 一致性）

这是 2026-11-28 03:52 Asia/Shanghai 的优化，接长期延后项「`app.EnsureTask` / `tasks.create` RPC 只建基本字段」。

- **问题**：命令行 `agentctl tasks create`（走 IPC `tasks.create`）只能传名称、提示词、定时、服务商和文件夹；`CreateInput.Spec` 是 `json:"-"`，所以建出的任务权限级别是空串——这是「三档权限之前存下的旧任务」的标记，按「可修改」跑，与新建任务默认「可执行命令」的产品模型矛盾；推理强度、技能也没法设，只能事后到 WebUI 再改一次，多出一个用户没存过的 v2。服务商写错、名称过长也不拦，第一次运行才失败。
- **改法**：
  - `tasks.create` 接受 `run_mode`（read / edit / exec，省略 = exec，与表单默认一致；显式空串或未知值拒绝）、`effort`、`skill_id`（+ `skill_version_id` 固定版本）或完整的 `skill_bindings`，全部写进 v1，不产生 v2。技能和固定的版本在创建时就用 `ResolveBindings` 查一遍，不存在直接拒绝；工作流任务不能同时绑技能。
  - 与表单同样的校验：名称 1–80 字、提示词非空且 ≤ 32 KB、服务商必须已知。`InitialStatus` / `PauseKind` 仍是内部字段，RPC 设不了。
  - 应答仍是原来的任务视图（`task` 在顶层，脚本照常解析），可执行命令任务在本机沙箱缺失或起不来时多一个 `warning`，`agentctl` 打到 stderr，提示安装或改用 `--mode edit / read`。
  - `agentctl tasks create` 新增 `--mode`、`--effort`、`--skill`、`--skill-version`；用法文本（中英）和 README 命令行示例补上。`scripts/demo-webui.sh` 显式 `--mode edit`，演示数据行为不变。
  - 没有加任何限制：默认仍无单次花费上限、无超时，只手动或按用户给的定时运行。
- **测试**：新增 `TestRPCTasksCreateFullSpec`（只给基本字段得到 exec、只有 v1、应答形状不变；read + high + 跟随技能；edit + 固定版本；空 / 未知级别、未知强度、不存在的技能或版本、只给版本、未知服务商、81 字名称、空提示词、工作流 + 技能都拒绝且不写库；内部字段传不进来）、`TestExecSandboxWarning`。另用临时 agentd + agentctl 实跑：不带 `--mode` 得到 exec，`--mode read --effort low` 生效，`--mode bogus` 退出码 1。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`bash -n scripts/demo-webui.sh` 通过。
- **截图**：无（无界面改动）。

**心得**：同一个对象有两个创建入口时，「默认值」最容易分叉：表单默认 exec，RPC 因为字段没暴露而落到旧任务的空串。把默认值写成一个常量、让入口显式填它，比依赖零值安全；警告放在应答里而不是拒绝，用户在沙箱装好之前也能先建任务。

**参考**：无外部借鉴。

**后续想法**：
- `app.EnsureTask` 仍只建基本字段，但只在测试里用（依赖空串按「可修改」跑、不需要沙箱），保持不动。
- `tasks.create` 还不能设标签、重试 / 补跑策略和费用控制，需要时可按表单的 `applyTaskExtras` 同样补上。
- 宽屏检查器「当前任务」请求、会话能力提议随会话返回、草稿行按钮对齐仍待做。

### 本轮（2026-11-28 07:45 Asia/Shanghai）：CI 里用真 Claude Code + 真 bubblewrap 端到端测命令沙箱，顺带直接实测 `dangerouslyDisableSandbox`

接 backlog 里一直挂着的两条「CI 真 bwrap e2e」「`dangerouslyDisableSandbox` 直接实测（需要真模型 key）」。

- **问题**：「可执行命令」运行的安全全靠 `guard.SandboxSettings` 生成的 `--settings` 交给 Claude Code 的系统沙箱，但测试只断言 JSON 长什么样；CI 里真 bwrap 只跑了一次 `bwrap … true` 的探测（`TestProbeBwrapReal`）。Claude Code 升级后如果改了键名或语义（比如 `allowUnsandboxedCommands`、`credentials.envVars`），我们不会知道。`dangerouslyDisableSandbox` 之前一直认为必须有真模型才能触发，所以从没测过。
- **改法**：
  - 新增 `internal/guard/sandbox_e2e_test.go` 的 `TestSandboxEndToEnd`：在 loopback 起一个假的 Messages API（`ANTHROPIC_BASE_URL` 指过去，流式 SSE 返回脚本化的 `tool_use`），让真 Claude Code 依次跑 9 条 Bash：在工作目录写文件（应成功）、写目录外、带 `dangerouslyDisableSandbox: true` 写目录外、读 `~/.ssh` 下的密钥、读 tidebot 自己的数据目录、带 `dangerouslyDisableSandbox` 读密钥、打印 `ANTHROPIC_API_KEY` 和 run 自己的密钥变量、在工作目录写 `.claude/settings.json` 和 `CLAUDE.md`、写 `~/.claude/settings.json`。参数与真实命令运行一致（`--bare`、`dontAsk`、`--allowedTools Bash`、固定危险命令拒绝规则、`SandboxSettings` 生成的设置文件）。断言看的是文件系统和工具结果：只有工作目录被写，密钥和数据库读不到，两个环境变量为空，代理配置没被写，`dangerouslyDisableSandbox` 不会让命令跑到沙箱外。
  - 对照组：同样的前 4 步用 `{"sandbox":{"enabled":false}}` 再跑一遍，必须能写到目录外、读到密钥。这样「命令其实没跑到文件」的测试框架问题不会被当成通过。
  - 用临时 HOME，绝不读写本机真实的 `~/.claude`（跑完用 `find ~/.claude -newermt` 确认未改动）。默认跳过，`TIDEBOT_SANDBOX_E2E=1` 时缺依赖直接失败而不是跳过。
  - 新增 `scripts/e2e-sandbox.sh`：Linux x64 下从 npm registry 下载固定版本的 `@anthropic-ai/claude-code-linux-x64@2.1.301`（原生二进制，不需要 Node 22），校验 sha256 后解压使用；也可用 `TIDEBOT_E2E_CLAUDE` 指定本机的 claude。只在 `CI=true` 且 Ubuntu 24.04 的 AppArmor 限制打开时 `sudo sysctl` 放开（tidebot 本身从不改内核设置）。`full-matrix.yml` 的 Linux 1.26.x core 作业在 bwrap 探测后加一步运行它（6 分钟超时）。脚本先检查 bwrap 里能否再建一层用户命名空间，CI 上不行就卸掉 AppArmor 的 `bwrap-userns-restrict` 配置（见下面「新发现」）。`docs/building.md` 补一节说明。
  - 没有改任何产品代码，也没有引入任何限制。
- **数字**：本机（Linux amd64，Claude Code 2.1.301）整个测试含对照组 1.5–2.1 s；脚本含下载约 4.4 s（120 MB tarball）。CI（ubuntu-latest）这一步约 6 s，测试本身 3.2 s。
- **实测结论**：Claude Code 2.1.301 下，`dangerouslyDisableSandbox: true` 在 `allowUnsandboxedCommands: false` 时被忽略，命令照样在沙箱里（写目录外报 Read-only file system，读密钥报 No such file）。`~/.claude` 因为在 denyRead 里被挂成空目录，命令写进去「成功」但真实文件不变。工作目录里的 `CLAUDE.md` 是 Permission denied，`.claude/` 是 Read-only file system。
- **测试**：`TIDEBOT_SANDBOX_E2E=1 go test -run TestSandboxEndToEnd ./internal/guard` 通过；不设变量时跳过。`go vet ./internal/guard`（含 GOOS=windows/darwin）、`gofmt -l .`、`bash -n scripts/e2e-sandbox.sh`、gitleaks（`internal/guard scripts .github`）通过。
- **截图**：无（无界面改动）。

**心得**：「要真模型才能测」不一定成立。Claude Code 认 `ANTHROPIC_BASE_URL`，一个几十行的假 Messages API 就能精确地让它调用哪个工具、带什么参数，连模型永远不会主动给的 `dangerouslyDisableSandbox` 都能测。安全类端到端测试一定要配一个关掉防护的对照组，否则「什么都没发生」也会被当成「拦住了」。

**参考**：用脚本化的假模型返回固定工具调用，借鉴 LiteLLM 的 `mock_completion` / `mock_tool_calls`（BerriAI/litellm，`litellm/main.py`）；只借思路，不抄代码。

**后续想法**：
- 同一个假 API 可以给 macOS CI 跑一遍 Seatbelt（需要在 macOS runner 上取 darwin-arm64 包并固定校验和）。
- 可以把整条 `App.StartRun` 的 exec 路径（`applyExecSandbox` 生成设置 + 运行结束后代理配置检查）也接到这个假 API 上，测到 tidebot 自己拼的参数，而不只是 guard 层。
- 升级固定的 Claude Code 版本时，同时更新脚本里的版本号和 sha256。
- **P1 新发现（产品）**：CI 第一次跑（`908472d`，ubuntu-latest）时，只把 `apparmor_restrict_unprivileged_userns` 设为 0 后 `ProbeBwrap` 说能启动，可是 9 条命令全部失败：`apply-seccomp: write /proc/self/setgroups (nested userns is capability-restricted; caller must provide CAP_SYS_ADMIN)`。Claude Code 在 bwrap 里还要再建一层用户命名空间（seccomp 辅助程序），而我们的探测只试了一层；在 bwrap 里再起一次 bwrap 就会报 `No permissions to create a new namespace`。也就是说在这类 Ubuntu 24.04 主机上，设置页会显示「沙箱可用」，但每次可执行命令运行都会失败。CI 里的脚本已改为先检查两层，失败时卸掉 AppArmor 的 bwrap 限制配置（仅 CI，`7178b0d`），之后通过。产品侧下一步：`ProbeBwrap` 也检查两层（例如 `bwrap … bwrap --unshare-user … true`），失败时显示为 broken，并给出原因和修复说明；需要在这种主机上实测（可以用 CI 卸载配置前的状态）。

### 本轮（2026-11-28 12:30 Asia/Shanghai）：沙箱探测也检查 bwrap 里的第二层用户命名空间，Ubuntu 24.04 上不再「显示可用、实际每次失败」（严重缺陷 / 不可用）

接上一轮的 **P1 新发现**。

- **问题**：`guard.ProbeBwrap` 只试一层 `bwrap --unshare-user … true`。Ubuntu 24.04 起自带的 AppArmor 配置 `bwrap-userns-restrict` 允许 bwrap 本身建用户命名空间，但让它的子进程以 `unpriv_bwrap` 运行、拿不到任何权限；Claude Code 沙箱的 seccomp 辅助程序（apply-seccomp）要在 bwrap 里再建一层用户命名空间，于是每条命令都报 `apply-seccomp: write /proc/self/setgroups … caller must provide CAP_SYS_ADMIN`。结果设置页显示「沙箱可用」、新建任务默认「可执行命令」，但每次运行都失败——用户看不出原因，也没有修复提示。
- **改法**：
  - `ProbeBwrap` 第一层能启动后，再在 bwrap 里起一个 `bwrap --unshare-user … true`；内层被拒时结果以 `inside bwrap: ` 开头（`BwrapNestedPrefix`），状态显示为 broken，执行命令的运行照旧提前拒绝并给出原因。第一层被拒时不再试第二层；起不来或超时仍按「判断不了」处理，不拦运行。
  - `DiagnoseBwrap` 多一个参数（探测的报错）：内层被拒且 `/etc/apparmor.d/bwrap-userns-restrict` 存在、没有放进 `disable/` 时，原因为 `apparmor_bwrap`，给出 `sudo apparmor_parser -R …`（AppArmor 那个 sysctl 还开着时前面加上把它设为 0，否则卸掉配置后 bwrap 本身又起不来）；没有这个配置时原因为 `nested`，不给命令（旧版 bubblewrap、主机策略等）。容器仍然最先判断。
  - 设置 › 安全 › 命令沙箱的说明弹窗（应用内弹窗）为两种新原因各加一段说明（中英），`apparmor_bwrap` 显示可复制的命令，下方说明「重启后恢复，想长期生效用 `ln -s … /etc/apparmor.d/disable/`」；依赖检查的建议文案同样分开。
  - CI：Linux 1.26.x 作业在只放开 sysctl、AppArmor 的 bwrap 配置还在时，用 `TIDEBOT_EXPECT_BWRAP=nested` 跑 `TestProbeBwrapReal`，要求真机探测报出内层被拒并诊断为 `apparmor_bwrap`；`scripts/e2e-sandbox.sh` 卸掉配置后再用 `TIDEBOT_EXPECT_BWRAP=ok` 跑一次。
  - 没有加任何限制：只是把「本来就会失败」提前、如实地显示出来。tidebot 仍然不运行 sudo、不改内核或 AppArmor 设置。
- **数字**：本机（Linux amd64，bubblewrap 0.12）一层探测平均 2.8 ms，第二层 3.8 ms，合计 6.6 ms；结果照旧缓存（能启动 10 分钟、被拒 15 秒），对页面和运行没有可感知影响。
- **测试**：`TestProbeBwrap` 断言两次调用的参数、内层被拒带前缀、第一层被拒不试第二层；`TestDiagnoseBwrap` 新增 6 例（配置 + sysctl 开 / 关、配置已禁用、无配置、容器内、第一层被拒时配置不影响判断）；`TestProbeBwrapReal` 同时比对两层手动启动，并支持 `TIDEBOT_EXPECT_BWRAP`；`TestSandboxBrokenRefusesCommandRuns` 确认诊断拿到探测报错、两种新原因对应新建议；`TestSettingsSandboxBroken` / `TestSandboxBrokenUI` 覆盖新文案码和弹窗分支。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py`、`bash -n scripts/e2e-sandbox.sh` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-28-1230-sandbox-nested-zh-CN-graphite.png`、`-en-graphite.png`（1024×655，模拟 `apparmor_bwrap` 状态打开说明弹窗；无横向滚动、无脚本错误）。

**心得**：探测要测「真正会用到的那条路径」，而不是它的第一步。bwrap 能启动 ≠ Claude Code 的沙箱能启动；Ubuntu 的配置恰好让第一步成功、第二步失败，是最具迷惑性的情况。上游 issue 里大多数人也把原因归到 sysctl 上，实际要看的是 bwrap 子进程的 AppArmor 配置。

**参考**：anthropic-experimental/sandbox-runtime 的 `vendor/seccomp-src/apply-seccomp.c`（注释说明 CAP_SYS_ADMIN 的两条路径及嵌套用户命名空间在 LSM 限制下失败）与其 issue #429（`bwrap-userns-restrict` 的 `unpriv_bwrap` 子配置）；只借诊断思路，不抄代码。

**后续想法**：
- 上游提到另一条路：设置 `sandbox.network.allowAllUnixSockets` 可跳过 apply-seccomp，文件和网络隔离仍在，但失去 Unix 套接字过滤。可以考虑在 `apparmor_bwrap` 时提供一个「放宽 Unix 套接字过滤后运行」的显式开关（需权衡安全，默认不开）。
- Ubuntu 24.04 自带的 bubblewrap 0.9.0 会清空子进程的能力边界集（sandbox-runtime issue #428），同样会让第二层失败，目前归为 `nested`；可在说明里点名「升级 bubblewrap 到 0.10+」。
- macOS CI 跑 Seatbelt 端到端、`App.StartRun` exec 路径接假 API、宽屏检查器「当前任务」请求、草稿行按钮对齐仍待做。

### 本轮（2026-11-28 15:47 Asia/Shanghai）：运行详情页在宽屏下把「任务当前配置」随运行一起取回（性能 / 闪烁）

接 2026-11-27（续 4）的后续想法「宽屏检查器里『当前任务』的三个请求仍等页面画好才发」。

- **问题**：窗口 ≥1101 px 时运行详情页的检查器随页面一起打开，但「任务当前配置」要等运行返回、页面画好后才发 `GET /api/tasks/{id}`、`/amendments`、`/form` 三个请求，比页面晚一整个往返，期间检查器里闪约 10 帧骨架屏；悬停预取也只预取到运行本身。
- **改法**：
  - `GET /api/runs/{id}?task=1` 在运行属于某个任务时多带 `current_task: {task, amendments, form}`：`task` 与 `GET /api/tasks/{id}` 相同（抽出 `taskDetail` 共用，含工作目录问题、工作流目录、标签、策略等待），`amendments` 与 `/amendments` 相同（空列表为 `[]`，读不出为 `null`，页面据此显示「无法读取」），`form` 是 `/form` 里的 `form`（读不出为 `null`）。不带参数、`task=0`、没有任务的运行、任务已不存在时都不带，响应与原来相同。
  - 前端 `runDetailPath` 只在 `(min-width: 1101px)`（与 `bindRunWorkspace` 和 styles.css 的断点一致）时加 `&task=1`；悬停预取共用同一个 key。检查器打开时优先用随运行来的数据（用一次即清掉，之后再打开照旧请求），在页面第一次绘制前就画好。1024×655 下检查器默认关着，请求和以前一样，不多花服务端时间。
  - 没有新增任何限制，没有界面布局改动。
- **数字**（演示实例，Chromium 网络模拟 150 ms 延迟，从设置页进入一条属于任务的已完成运行，各跑 2 次；1280×655）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 直接打开：「任务当前配置」可见 | 389–402 ms | 228–240 ms |
| 悬停 250 ms 后点击：「任务当前配置」可见 | 243 ms | 76–81 ms |
| 检查器骨架屏帧 | 10–11 | 0 |
| 首屏 API 请求数（含 `/events`） | 6 | 3 |
| 1024×655 打开（检查器关着） | 3 个请求 | 3 个请求（不变，223 / 75 ms） |
| 服务端：运行详情中位耗时（无延迟，40 次） | 1.7 ms | 2.1–2.2 ms（仅宽屏带 `task=1`） |
| 运行详情响应体（未压缩） | 2197 B | 3551 B（仅宽屏） |
| app.js | 769.9 KB / gzip 214.49 KB | 770.2 KB / gzip 214.58 KB |

- **测试**：新增 `TestRunDetailEmbedsTask`（`task=1` 带出的 `task` / `amendments` / `form` 与三个接口逐项相同，有无修改提议两种；空提议为 `[]`；不带参数、`chat=1` 单独、`task=0`、无任务运行、任务已不存在都不带）、`TestRunInspectorTaskEmbedUI`（node 下无 `window`、窄屏、宽屏三种路径，宽屏询问的媒体查询与检查器一致；检查器用嵌入数据的分支；styles.css 断点未变）。原有 `TestRunDetailEmbedsChat`、`TestIntentPrefetch`、`TestRunChat*` 通过。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-28-1600-run-inspector-task-embed-zh-CN-graphite.png`（1024×655，石墨，zh-CN，手动打开检查器走原请求路径，「任务当前配置」正常显示；无横向滚动、无脚本错误）。

**心得**：「依赖查询」的数据是否随主请求带回，要看下游组件出现的概率：宽屏下检查器必然打开，值得带；窄屏下多数人不打开，带了就是白算。用客户端已知的条件（媒体查询）决定查询参数，比服务端猜更准。

**参考**：TanStack/query `docs/framework/react/guides/prefetching.md` 的「Dependent Queries & Code Splitting」一节（能改 API 就让上游请求在需要时顺带返回下游数据；是否带上取决于下游出现的可能性）；只借思路，不抄代码。

**顺带核实（不改代码）**：上一轮后续想法提到「Ubuntu 24.04 的 bubblewrap 0.9.0 会清空能力边界集、让第二层失败，可提示升级到 0.10+」（sandbox-runtime issue #428）。本机从源码编译 bubblewrap 0.9.0 与系统 0.12.0 对照：两者在沙箱内 `CapBnd` 都是 0，但都能再建用户命名空间、`unshare --user --map-root-user` 能写 `setgroups` / `uid_map`（apply-seccomp 走的同一条路径）。即边界集清零在两个版本行为一致，不是 0.9.0 特有，也不会单独导致失败；该 issue 的环境里同时装着 AppArmor 的 bwrap 配置，更可能是我们已诊断的 `apparmor_bwrap`。因此**不加**「升级 bubblewrap」的提示，避免给出无效修复。另：GitHub 的 `ubuntu-latest` 现已是 bubblewrap 0.11.1。

**后续想法**：
- 1024×655 下点「检查器」仍要一个往返；可在悬停 / 聚焦检查器按钮时预取那三个请求（复用意图预取的缓存）。
- 会话能力提议 `/api/capabilities/proposals?session_id=` 仍在挂载后才请求，可同样随会话一起返回。
- `allowAllUnixSockets` 显式开关（默认关）、macOS CI 跑 Seatbelt 端到端、`App.StartRun` exec 路径接假 API、草稿行按钮对齐仍待做。

### 2026-11-28（续）：会话的扩展提议随会话一起取回，回答中的轮询从每次两个请求变成一个（性能 / 资源浪费 / 一轮往返）

这是 2026-11-28 20:00 Asia/Shanghai 的优化，接上一轮后续想法「会话能力提议 `/api/capabilities/proposals?session_id=` 仍在挂载后才请求，可同样随会话一起返回」。

- **问题**：会话页每画一次会话就紧跟着请求一次 `GET /api/capabilities/proposals?session_id=`。打开会话时提议卡片要等会话回来后再一轮往返才出现；回答进行中每 1.5 s 的会话轮询后面都跟着一个提议请求（即使带 `since` 拿到的是 `{unchanged}`），请求数翻倍。
- **改法**：
  - `GET /api/chat-sessions/{id}?caps=1[&cap_since=<sig>]` 多带一个 `cap_proposals`，内容与 `GET /api/capabilities/proposals?session_id=<id>&since=<sig>` 逐字相同（`{proposals, sig}` 或 `{unchanged, sig}`），完整应答和会话没变的 `{unchanged}` 短应答都带。不带 `caps=1`、没有扩展模块、读取失败时不带，页面照旧自己请求。`GET /api/runs/{id}?chat=1` 嵌入的会话也带上（运行页同样显示提议卡）。登录 + CSRF 不变，没有新路由。
  - 前端：会话页打开、运行页回退读取和轮询都加 `caps=1`；轮询带上当前卡片的 `cap_since`（框加载失败时不带，取整份）。`capRefreshSession` 新增 `embedded` 参数：整份列表直接画（只换变化的卡片，沿用原有逻辑），`{unchanged}` 且 sig 与手上一致时什么都不做；sig 对不上、自己的请求还在途中、强制刷新（确认 / 取消后）时照旧请求。用过的 `cap_proposals` 从会话对象上删掉，后续重画不会拿旧数据。
  - 不加任何限制，行为不变，只少请求。
- **数字**（本机，当前 main 构建 vs 本次，headless Chrome，1024×655，演示数据，同一会话测 3 次）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 150 ms 延迟下打开会话：提议区就绪 | 335–378 ms | 168–176 ms（与对话同一帧） |
| 打开会话的 API 请求（不含 events / 通知） | 4 | 3 |
| 一轮回答（约 3.4 s）期间的提议请求 | 3 | 0（会话请求 4 次，不变） |
| 回答中卡片在后台被取消 | 下一次提议请求后更新 | 下一次会话轮询即更新（实测 2.5 s 内显示「已取消」，0 个提议请求） |
| app.js | 770.2 KB / gzip 214.58 KB | 771.0 KB / gzip 214.78 KB |

- **测试**：新增 `TestChatSessionEmbedsProposals`（不带 `caps=1` 不问扩展模块；完整应答与提议接口逐字相同；会话和提议都没变时整段应答为两个 `{unchanged}`；会话没变、提议变了时带整份列表且不读轮次；扩展模块报错或未接入时不带字段；不存在的会话 404 且不问）、`TestRunDetailChatEmbedsProposals`、`TestSessionProposalsEmbeddedUI`（node 下：嵌入列表直接画、无请求；`{unchanged}` 不请求不重画并计入节流；新列表只加新卡；对不上的 `{unchanged}`、强制刷新照旧请求；自己的请求在途时不用嵌入数据；加载失败后查询不带 `cap_since`，嵌入列表能恢复）。`TestRunDetailEmbedsChat`、`TestCapabilityUI` 的字符串断言跟着更新。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-28-2000-session-proposals-embed-zh-CN-graphite.png`（1024×655，石墨，zh-CN，打开会话时提议卡与对话同时画出；无脚本错误）。

**心得**：轮询里「主请求 + 跟随请求」最容易悄悄翻倍；把跟随数据的 `since` 指纹一起交给主请求，服务端两个指纹各自判断，短应答依然很短。客户端用嵌入数据时要守住两条：自己的请求在途时让位给它，用过的数据从对象上拿掉，避免旧数据被再次套用。

**参考**：TanStack/query `docs/framework/react/guides/prefetching.md` 的「Dependent Queries & Code Splitting」（能改 API 就让上游请求顺带返回下游数据）；只借思路，不抄代码。

**后续想法**：
- 会话页打开时 `/api/chat-sessions/{id}/draft` 仍晚一轮往返（150 ms 延迟下约多 160 ms），可同样用 `drafts=1` 随会话返回。
- 会话列表 `/api/chat-sessions?limit=200` 每次打开会话都整份取回，可加 `since` 指纹或改由事件流增量更新。
- `allowAllUnixSockets` 显式开关、macOS CI 跑 Seatbelt 端到端、草稿行按钮对齐仍待做。

### 2026-11-28（续）：会话的技能草稿随会话一起取回，打开会话时草稿栏与对话同一帧画出，一轮回答后不再单独请求草稿（性能 / 一轮往返）

这是 2026-11-28 23:45 Asia/Shanghai 的优化，接上一轮后续想法「会话页打开时 `/api/chat-sessions/{id}/draft` 仍晚一轮往返，可同样随会话返回」。

- **问题**：会话页先取会话，画完后 `csDraftBar` 再请求 `GET …/draft`，草稿栏（「用草稿试跑 / 保存为版本 / 采用」）比对话晚一轮往返出现；每轮回答结束（会话从 running 变回 idle）还要再请求一次草稿，才能看到模型这一轮改过的草稿状态。
- **改法**：
  - `GET /api/chat-sessions/{id}?drafts=1` 多带一个 `draft`，内容与 `GET …/draft` 逐字相同。只在完整应答、且会话不在回答中时带：回答中草稿按钮本来就是禁用的，1.5 s 轮询（以及所有 `{unchanged}` 短应答）不读草稿，保持和以前一样轻；显示「这一轮结束」的那次完整应答正好带上这一轮留下的草稿。不带 `drafts=1`、应用没有草稿功能、读取失败时不带，页面照旧自己请求。登录 + CSRF 不变，没有新路由。
  - 前端：会话页打开时请求 `?caps=1&drafts=1`；`bindChat` 新增 `o.query()` 钩子，会话页的轮询带上 `drafts=1`。`csDraftBar` 用随会话来的 `draft`（用一次就从会话对象上删掉；自己的保存 / 采用 / 丢弃请求在途时不用，以它的应答为准）；没带（旧服务端、会话在回答中打开）时照旧请求。顺带让 `wasBusy` 从打开时的状态开始。
  - 不加任何限制，行为不变，只少请求。
- **数字**（本机，HEAD 构建 vs 本次，headless Chrome，1024×655，演示数据，同一会话打开 3 次 × 2 组）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 150 ms 延迟下打开会话：草稿栏就绪 | 323–332 ms | 169–201 ms（与对话同一帧） |
| 打开会话的 API 请求（不含 events / 通知） | 3 | 2 |
| 一轮回答（约 3.6 s）的草稿请求 | 1 | 0（会话轮询 4 次，不变） |
| 服务端：会话 + 草稿（本机，无网络延迟，200 次平均） | 1.01 + 0.62 ms 两个请求 | 1.19 ms 一个请求 |
| app.js | 771.0 KB / gzip 214.78 KB | 771.3 KB / gzip 214.88 KB |

- **测试**：新增 `TestChatSessionEmbedsDrafts`（不带 `drafts=1` 不读草稿；完整应答与 `…/draft` 逐字相同、JSON 已转义；`{unchanged}` 和回答中都不读草稿；回答结束的那次应答带上；草稿读取失败或应用不支持时不带字段、会话照常返回；不存在的会话 404 且不读）、`TestSessionDraftsEmbeddedUI`（node 下跑 `csDraftBar`：打开带草稿直接画、无请求、用后即删；回答中禁用按钮；结束应答带草稿时不请求、换成新行；没带时照旧请求一次；回答中打开后第一次空闲应答直接用；无变化重画不动 DOM）。`TestSessionProposalsEmbeddedUI` 的字符串断言跟着更新。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-28-2345-session-drafts-embed-zh-CN-graphite.png`（1024×655，石墨，zh-CN，打开会话时草稿栏与对话同时画出；无脚本错误）。

**顺带核实（只读，不改仓库设置）**：上轮 push 时远端打印的 `remote: - Cannot update this protected ref.` 来自规则集「main: only the owner pushes」（`update` 规则，仓库管理员角色 `bypass_mode: always`）。所有者推送是「绕过规则」而不是被拒，GitHub 仍会把被绕过的规则列出来，所以 main 照常更新；另一条「main: no force-push or delete」对所有人生效、无人可绕过。无需处理。

**心得**：嵌入「跟随数据」时要按它何时可能变化来决定带不带：草稿只会在一轮回答里被改，所以只在空闲的完整应答里带，轮询的成本完全不变，又刚好覆盖「回答结束」这一次需要刷新的时机。

**参考**：TanStack/query `docs/framework/react/guides/prefetching.md`「Dependent Queries & Code Splitting」（让上游请求顺带返回下游数据，按需决定是否带上）；只借思路，不抄代码。

**后续想法**：
- 会话列表 `/api/chat-sessions?limit=200` 每次打开会话都整份取回，可加 `since` 指纹或由事件流增量更新（现在是打开会话剩下的唯一额外请求）。
- 运行页的续聊会话（`/api/runs/{id}?chat=1`）没有草稿栏，不需要；若以后运行页也显示草稿，可沿用 `chatDraftEmbed`。
- `allowAllUnixSockets` 显式开关、macOS CI 跑 Seatbelt 端到端、草稿行按钮对齐仍待做。

### 2026-11-29：会话草稿栏多行时按钮逐行对齐（UI 一致性）

这是 2026-11-29 03:48 Asia/Shanghai 的优化，接 2026-11-27（续 5）起一直挂着的「草稿行按钮对齐」。

- **问题**：一个会话同时改多个技能时草稿栏每个技能一行，按钮是 flex 行里靠右排的。「采用」与「采用 v2」宽度不同、「用草稿试跑」只在第一行，于是各行的「保存为版本」「采用」左缘错开，看上去像没排好。
- **改法**：
  - 每行改成「标签格（技能名、起始版本、状态、过期提示都在里面）+ 每个按钮一格」，去掉 `rc-sp` 占位；第一行带 `has-try`。
  - `@supports (grid-template-columns: subgrid)` 时 `.cs-drafts` 是 `minmax(0,1fr) + 4×auto` 的网格，每行 `grid-template-columns: subgrid`，试跑 / 保存 / 采用 / 丢弃固定在第 2–5 列；没有试跑的行把第 2 列让给标签（`grid-column: 1 / 3`），长技能名不会因为对齐而多截断。
  - 不支持 subgrid 的旧 WebKitGTK 照旧是 flex 行（标签格 `flex: 1` 把按钮推到右侧），与改前一样能用，只是不对齐。macOS WKWebView（Safari 16+）、Windows WebView2、浏览器 WebUI 都走 subgrid。
  - 只改布局；文案、按钮行为、提示浮层不变，`[hidden]` 仍优先于网格的 `display`。
- **数字**（1024×655，三份草稿、其中一份已存为 v2；`tb-measure/cs_draft_align.py` 量各行按钮左缘的最大差）：

| | 保存为版本 | 采用 | 丢弃 |
|---|---|---|---|
| 改前 zh-CN | 16 px | 16 px | 0 |
| 改后 zh-CN | 0 | 0 | 0 |
| 改前 en | 16 px | 15 px | 0 |
| 改后 en | 0 | 0 | 0 |

  无横向滚动、无脚本错误；关掉 subgrid 模拟旧引擎时回到改前的 16 px，布局不坏。
- **测试**：`TestChatDraftRowsAligned` 在 node 里解析行 HTML，断言第一行直接子元素为「标签格、试跑、保存、采用、丢弃」，其他行没有试跑、过期提示在标签格里、只有第一行带 `has-try`、不再有 `rc-sp`；并检查打包后的样式里 subgrid 块的列定义与各按钮的列号、`[hidden]` 规则仍在。`go test ./...`、`go vet ./internal/webui`、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-29-0400-draft-rows-align-zh-CN.png`、`-en.png`（1024×655，石墨）。

**心得**：几行「同一组按钮」要对齐，靠给按钮定宽会在另一种语言里破；让各行共享父级的列轨道（subgrid）才是根治，且能用 `@supports` 干净地退回原来的 flex。CSP 不允许内联样式，测回退时要用元素的 `style.setProperty` 而不是注入 `<style>`。另：首次推送时 Windows CI 失败——Windows 检出的 `static/styles.css` 是 CRLF，测试只去掉了 `\n`，`}\r}` 找不到块尾；已在后续提交里同时去掉 `\r` 并在找不到块尾时明确报错（本地把样式改成 CRLF 复现并验证）。

**参考**：mdn/content `files/en-us/web/css/guides/grid_layout/subgrid/index.md` 的「Subgrid for columns」（子网格沿用父网格的列轨道和间距）；只借思路，不抄代码。

**后续想法**：
- 技能很多时草稿栏会变高，可考虑超过 3 行时折叠为「N 份草稿」摘要（仍待做）。
- 同样的「多行同一组按钮」还出现在扩展提议区，可检查是否也需要 subgrid。
- 会话列表 `/api/chat-sessions?limit=200` 增量更新、`allowAllUnixSockets` 显式开关、macOS CI 跑 Seatbelt 端到端仍待做。

### 2026-11-29（续）：草稿操作进行中发出的消息等它做完再开始，不再把正被删掉的草稿文件夹交给这一轮（BUG，并发 / 状态不一致）

这是 2026-11-29 07:52 Asia/Shanghai 的优化。

- **问题**：草稿操作（开始、保存、采用、丢弃）在 `chatDraftMu` 下先看会话是否空闲，再动草稿；删除会话、清理空会话也拿这把锁。但 `SendChatTurn` 把会话改成 `running` 时不拿锁。于是「草稿操作已确认空闲 → 这一刻发出消息 → 一轮开始并暂存草稿、给草稿文件夹加 `--add-dir` → 草稿操作继续」可以交错：丢弃时这一轮仍带着正被删除的草稿（暂存了它的内容，`--add-dir` 指向已删的文件夹，模型若照提示去改，会在 `drafts/` 下写出 draft.json 不认识的孤儿文件夹）；保存 / 采用也可能和刚开始的一轮同时读写同一份草稿。两个标签页、或点「丢弃」后立刻回车发送都能碰到。
- **改法**：`SendChatTurn` 只在把会话改成 `running` 的那一条 `UPDATE` 前后拿 `chatDraftMu`。草稿操作要么整体在这一轮开始前做完，要么看到 `running` 直接拒绝（409 `busy`，原有行为）；这一轮之后读 draft.json、暂存草稿都在 `running` 之后，不必再拿锁。锁只罩一条语句，正常发送不受影响；只有恰好撞上草稿操作时才等它结束（保存 / 采用是本地写库，毫秒级）。没有加任何限制。
- **测试**：新增 `TestChatTurnWaitsForDraftChange`：通过测试钩子 `chatDraftIdleHook` 在丢弃已确认空闲后发消息，断言这一轮的参数里没有被丢弃的草稿文件夹、文件夹没有被重建、这一轮正常跑完。改动前该测试稳定失败（参数里带着 `--add-dir …/drafts/<技能>` 和「Its draft is the folder …」说明），改动后通过；`-race` 下草稿 / 会话相关测试通过。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。

**心得**：「先检查状态、再做事」要么整段在同一把锁里、要么靠带条件的 `UPDATE` 一步完成；两种做法混用时，另一方的状态切换也得进同一把锁，否则检查结果在做事时已经过期。只锁状态切换那一条语句就够，不必把整轮都锁住。

**参考**：无外部借鉴，沿用本仓库 `DeleteChatSession` 已有的「在 `chatDraftMu` 下检查并删除，草稿操作不会再重建文件夹」做法。

**后续想法**：
- `capability_recovery.go` 确认技能优化提议时也把会话改成 `running`，目前不碰草稿所以无害；以后若分析过程要读草稿，同样要进这把锁。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、会话列表增量更新、`allowAllUnixSockets` 显式开关、macOS CI 跑 Seatbelt 端到端仍待做。

### 2026-11-29（续 2）：会话列表按技能 / 扩展去重取名，不再每行每个绑定各查一次（性能 / 资源浪费）

这是 2026-11-29 12:00 Asia/Shanghai 的优化，接 2026-11-28 起的后续想法「会话列表 `/api/chat-sessions?limit=200` 每次打开会话都整份取回」。先看服务端这一份取回本身的开销。

- **问题**：会话页每次打开（含从列表切换会话）都请求 `GET /api/chat-sessions?limit=200`。`ListChatSessions` 对每一行调用 `chatBindingViews`，每个技能绑定一条 `SELECT name FROM skills`，每个扩展绑定一次 `caps().Get`（查表 + 解析 lock JSON + 读本地技能状态）。各行绑定的通常是同几个技能 / 扩展，200 个会话 × 6 个绑定就是约 1200 次查询，全部排在单连接的数据库池上，会和正在跑的运行抢连接。
- **改法**：新增 `chatBindNamer`，一次列表内每个技能 / 扩展 id 只查一次（查不到也记住，同一列表里各行都显示为「已删除」，与原来逐行查询的结果一致）。单个会话的 `chatBindingViews` 改为用一次性的 namer，行为不变。没有缓存跨请求：删掉技能后下一次列表立即显示为缺失。查询仍是参数化的单条语句。接口、页面不变，没有加任何限制。
- **数字**（本机 Linux 8 核，`go test -bench BenchmarkListChatSessions200 -benchmem -count=3`，200 个会话，每个绑定 3 个技能 + 1 个已删技能 + 1 个扩展 + 1 个已删扩展）：

| | 改动前 | 改动后 |
| --- | ---: | ---: |
| 每次列表耗时 | 14.1–17.7 ms | 1.23–1.45 ms |
| 内存 / 次 | 2.15 MB | 0.76 MB |
| 分配次数 / 次 | 35 270 | 7 007 |

- **测试**：新增 `TestListChatSessionsBindingNames`（120 个会话的绑定名称与单个会话详情逐项相同，已删技能 / 扩展标为缺失；删掉一个技能后下一次列表即显示缺失）和 `BenchmarkListChatSessions200`；`importSkill` 测试辅助改收 `testing.TB` 以便基准复用。`go test ./...`、`-race`（会话 / 扩展相关）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。

**心得**：列表接口里「每行补一个名字」是最常见的 N+1；即使 SQLite 单条查询只要几十微秒，乘上行数 × 绑定数、再排在单连接池上，也会到十几毫秒，并挤占运行写库的连接。先在一次请求内按 id 去重是最小、最安全的改法（不引入跨请求缓存的失效问题）。

**参考**：无外部借鉴；与本仓库 `skillrepo` 用一次 `git cat-file --batch` 代替按文件起进程是同一思路（按批而不是按条目）。

**后续想法**：
- 列表本身仍每次整份返回 200 行；可仿照会话详情的 `since` 指纹，给列表加 `?since=<sig>` 返回 `{unchanged}`，或由事件流增量更新。
- 列表行其实不显示绑定（只在打开的会话里用），可考虑列表接口加 `?bindings=0` 完全跳过，需先确认没有其他调用方依赖。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关、macOS CI 跑 Seatbelt 端到端仍待做。

### 2026-11-29（续 3）：macOS CI 也用真 Claude Code + 真 Seatbelt 端到端测命令沙箱（测试缺口 / 安全）

这是 2026-11-29 15:52 Asia/Shanghai 的优化，接 2026-11-28 起一直挂着的「macOS CI 跑 Seatbelt 端到端」。

- **问题**：命令沙箱的端到端测试（`TestSandboxEndToEnd`：只能写工作目录、读不到密钥和 tidebot 自己的数据、看不到服务商 key、写不了 agent 配置、`dangerouslyDisableSandbox` 逃不出去，外加关掉沙箱的对照组）本身支持 macOS，但 CI 只在 Linux 上跑（bubblewrap）。macOS（Apple Silicon，Seatbelt）是主力平台之一，沙箱设置在 Seatbelt 上走的是另一条实现，回归在 CI 里看不见。
- **改法**：
  - `scripts/e2e-sandbox.sh` 按 `uname` 选固定版本的 Claude Code 包：Linux x64 与 macOS arm64（同为 2.1.301，各自的 sha256；macOS 包的 sha1 与 npm 登记一致），校验改用两边都有的 `shasum -a 256 -c`。bwrap 两层命名空间检查、CI 专用的 AppArmor 处理、`TestProbeBwrapReal` 只在 Linux 上跑；macOS 只确认 `sandbox-exec` 在。
  - `full-matrix.yml` 的 `core` 作业在 macOS 上加一步「real Claude Code + Seatbelt」，6 分钟超时（仓库公开，macOS 分钟不计费）。
  - 新增 `TestSandboxE2ECoversSandboxedRunners`：读工作流与脚本，断言 Linux、macOS 各有一步运行该脚本、各有带 64 位 sha256 的固定包，且校验命令在 macOS 上可用；去掉 macOS 那一步时测试失败（已手动验证）。Windows 检出的 CRLF 先归一。
  - 产品代码不变，没有加任何限制。
- **测试**：本机 Linux 跑 `bash scripts/e2e-sandbox.sh`（下载固定包 → `shasum` 校验 OK → 两层命名空间 OK → 9 步全部按预期、对照组逃出）通过；`go test ./...`、`go vet ./internal/guard`（含 GOOS=windows/darwin）、`gofmt -l` 通过。macOS 一步以本次推送后的 CI 结果为准。

**心得**：端到端测试「支持某平台」和「在该平台上真的跑」是两回事；把 CI 覆盖本身写成一个便宜的单元测试，才不会在改工作流时悄悄丢掉一个平台。下载校验要用各平台都自带的工具（`sha256sum` 在 macOS 上没有）。

**参考**：anthropic-experimental/sandbox-runtime `src/sandbox/sandbox-utils.ts`（`getDefaultWritePaths`：沙箱默认只放开 `/tmp/claude` 而不是宿主的 `$TMPDIR`，所以测试把假 HOME 放在 `t.TempDir()` 下在 macOS 上同样能测出越界写）；只借理解，不抄代码。

**后续想法**：
- Windows 没有系统沙箱，可在 CI 上跑同一套步骤验证「无系统沙箱」时权限规则至少挡住 `~/.claude` 的 Edit/Write 工具（Bash 挡不住，属已知）。
- 固定的 Claude Code 版本可由 price-catalog 那样的定时工作流提醒升级、自动跑一遍 e2e。
- 会话列表 `?since=<sig>` / `?bindings=0`、草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-29（续 4）：会话页历史列不再每次整份取回 200 行（性能 / 资源浪费）

这是 2026-11-29 19:48 Asia/Shanghai 的优化，接（续 2）的后续想法「会话列表 `?since=<sig>` / `?bindings=0`」。CI 最近 10 次在 main 上全绿（含新加的 macOS Seatbelt 一步），本轮不需要修 CI。

- **问题**：会话页每次切换会话都重新请求 `GET /api/chat-sessions?limit=200`，整份返回最多 200 行，每行带上已解析名称的绑定列表。历史列只显示标题、时间、轮数、状态和花费，从不显示绑定（打开的会话自己带绑定），绑定名称是白算白传；列表没变时也整份重传、重新解析。
- **改法**：
  - 服务端：`GET /api/chat-sessions?bindings=0` 走新的可选接口 `ListChatSessionSummaries`，不查技能 / 扩展名称，`bindings` 为 `[]`（不是 `null`）；应用没有该接口时退回完整列表再清空绑定。只在 `bindings=0` 时带 `sig`：把要发出的 JSON 本身做 sha256（取 12 字节），所以状态、轮数、显示币种下的花费、新建 / 删除会话都一定改变指纹，不会漏；`?since=<sig>` 仍相同时只回 `{"unchanged":true,"sig":…}`（`no-store`，52 字节）。不带 `bindings=0` 的老请求逐字节不变（不加 sig、不多算一次 JSON），登录 + CSRF 不变，没有新路由。
  - 前端：`chat-page.js` 记住上一次的列表和指纹（只在内存里，刷新页面即清空），请求 `?limit=200&bindings=0[&since=<sig>]`，`{unchanged}` 时直接用记住的列表；指纹对不上、旧服务端没有 `sig` 时下次照旧整份取。
  - 不加任何限制，行为不变，只少传、少算。
- **数字**（本机，HEAD 构建 vs 本次，演示数据 + 200 个会话、每个 1 个技能 + 3 个已删绑定；curl 200 次取 p50）：

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 列表应答（未压缩） | 133,924 B | 79,957 B（`bindings=0`）/ 52 B（未变） |
| 列表应答（gzip，线上） | 4,390 B | 3,925 B / 52 B（未变） |
| 服务端 + 本机往返 p50 | 2.24 ms | 1.82 ms / 1.65–1.68 ms（未变） |
| Go 基准：列表 + JSON（200 × 6 绑定） | 1.50–1.53 ms，151.0 KB | 0.90–0.94 ms，63.4 KB |
| 切换会话时列表请求的线上字节（headless Chrome，含响应头，12 次切换） | 4,627 B | 256 B |
| 切换会话到历史列就绪（中位数） | 82.8–88.4 ms | 78.6–86.7 ms（基本不变，主要是重画） |

  演示标题高度重复，gzip 后差距小；真实标题、路径各不相同时压缩率更低，未变时省得更多。
- **测试**：新增 `TestChatSessionListSince`（不带 `bindings=0` 是完整列表、无 sig、标题 JSON 转义；`bindings=0` 走摘要接口、`bindings` 为 `[]`；同一指纹回 `{unchanged}` 且 `no-store`、≤64 字节；过期 / 伪造 / 截断的指纹回完整列表；状态、轮数、花费、标题、新建、删除都换指纹；只改绑定不换；没有摘要接口时退回并清空绑定；空列表 `[]`；错误码照旧）、`TestChatListSinceUI`（node 下跑 `csListPath` / `csListFrom`：首次不带 since、之后带转义后的 sig、未变复用同一数组、旧服务端无 sig 不带 since、失败为空）、`TestListChatSessionSummaries`（除绑定外与完整列表逐字段相同、`limit` 生效）、`BenchmarkChatSessionListJSON200`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-29-2000-chat-list-since-zh-CN-graphite.png`（1024×655，石墨，zh-CN，200 个会话的历史列，切换 12 次无脚本错误；外观不变）。

**心得**：指纹直接取「将要发出的那份 JSON」，比另写一条只读部分列的指纹查询更稳：以后列表多一个字段也不会忘了算进去；代价是仍要组出列表，但省下的是传输、解析和绑定名称查询。推送后 CI 的 ubuntu 1.26 一格挂在新测试上：按顺序依赖的改动写成了 map，遍历顺序随机，本机和其他三格碰巧过了；改成切片后本机 `-count 30` 通过。有先后依赖的表驱动用例一律用切片。

**参考**：open-webui/open-webui `backend/open_webui/models/chats.py`（`ChatTitleIdResponse`：侧栏的会话列表只返回 id / 标题 / 时间等少量字段，完整会话另取）；只借思路，不抄代码。

**后续想法**：
- 历史列在别的会话回答中时不会自己更新（只有打开的会话那一行跟着轮询），可由事件流在会话状态变化时带上 `sig`，页面再按需刷新。
- 不带 `bindings=0` 的完整列表现在没有前端调用方，可以确认命令行 / 桌面都不用后再决定是否保留。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关、Windows CI 验证权限规则挡住 `~/.claude` 的 Edit/Write 仍待做。

### 2026-11-30：会话页历史列跟着别的会话变（可见性 / 状态不一致）

这是 2026-11-29 23:51 Asia/Shanghai 的优化，接（续 4）的后续想法「历史列在别的会话回答中时不会自己更新」。

- **问题**：会话页左侧历史列只在进页面 / 切换会话时取一次，之后只有当前打开的那一行跟着轮询变。别的会话在另一个标签页或命令行开始回答、答完、新建、被删，这一列一直停在旧状态（没有「正在回答」、轮数不变、新会话不出现），要切一次会话才对上。
- **改法**：
  - 不加新接口，复用已有的变更流（`/api/events`）：`busy`（排队 / 运行中的运行）变了就立刻问一次，`rev`（有数据写入）变了最多每 3 s 问一次；流刚连上 / 重连后问一次（断线期间可能漏了变化）。没有变更流时，会话页可见期间每 15 s 检查一次（第一次打开会话页才启动，不在脚本加载时起定时器）。
  - 每次都带 `?since=<sig>`：没变时只回 `{unchanged}`（线上约 256 B 含头）；变了才按行打补丁——HTML 没变的行保留原节点、只挪顺序，变了的行替换，删掉的行移除；当前行的高亮、焦点和滚动位置不变，不重画整列、不闪。认不出的 `{unchanged}` 丢掉指纹、下次整份取；请求失败或列表被清空时不动这一列。
  - 请求进行中又被提醒时，结束后再补问一次，不并发、不堆积。不引入任何限制。
- **数字**（1024×655，演示数据 + 假 Claude Code，一轮约 3.2 s；页面停在会话 A，另一个客户端新建会话 B 并发一轮；`tb-measure/cs_list_live.py`，各 3 次）：

| | B 出现在历史列 | 显示「正在回答」 | 显示答完 |
|---|---|---|---|
| 改前 | 20 s 内不出现 | 不出现 | 不出现 |
| 改后 | 0.50–0.55 s | 0.50–0.55 s | 3.52–3.55 s |

  这一轮里历史列只多问 2 次（开始、答完）。页面空闲 125 s 共问 5 次，每次 256 B。无脚本错误，当前会话始终保持高亮。
- **测试**：新增 `TestChatListLive`（node 下跑真实的 `csListPoke` / `csListRefresh` / `csListPatch`：since 带上、`{unchanged}` 不动任何节点、变了的列表只换变了的行且其余是同一节点、删掉的行移除、高亮和焦点保留、指纹前进；rev 提醒等够间隔且不叠加、busy 提醒插队、请求中的提醒结束后只补一次、认不出的 `{unchanged}` 丢指纹、失败 / 空列表不清空、离开页面不请求；并检查定时器不在加载时启动）；`TestEventsClient` 加上连上时 / rev / busy 三种提醒。`go test ./...`、`go vet`、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-0000-chat-list-live-zh-CN.png`、`-en.png`（1024×655，石墨；另一个客户端发起的一轮在历史列显示「正在回答」）。

**心得**：已经有一条「门铃」式的变更流时，列表跟随不需要新的推送内容，只要「有变化就带指纹问一次」，没变的代价是几十字节。第一次写成脚本加载时就 `setInterval`，结果所有在 node 里整段执行 `chat-page.js` 的测试都因定时器不退出而挂住 10 分钟；页面级定时器应在页面第一次打开时再起。

**参考**：open-webui/open-webui `src/lib/components/layout/Sidebar.svelte`（`chatActiveEventHandler` 按 socket 的 `chat:active` / `chat:list` 事件更新侧栏行，`refreshChatRows` 在重连时刷新；打开的对话自管状态）；只借思路，不抄代码。

**后续想法**：
- 空闲时 `rev` 仍每分钟变（带当前分钟），历史列一分钟约问 2 次；若想更省，可让变更流单独带一个会话表的指纹，只在它变时提醒。
- 历史列从空变成有（第一次在别处建会话）仍要重进页面才出现侧栏。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30：会话页没有历史时也跟着出现历史列；空闲时不再按分钟问列表

这是 2026-11-30 03:50 Asia/Shanghai 的优化，接上一轮（实时历史列）的两条后续想法。推送前 CI 最近一次（61fc7ac）四格全绿。

- **问题**：
  - 第一次用会话页时没有历史，页面不画历史列（欢迎语和输入框居中）。这时在别的标签页 / 命令行建了第一个会话，这一页没有 `#cs-list`，变更流的提醒直接被丢掉，定时检查也不启动，要重进页面才出现历史列。
  - 变更流的 `rev` 是 `<写入数>.<分钟>[.<等待>]`，空闲时每分钟都变；历史列每次都去问一次，答案一定是 `{unchanged}`（列表里没有随分钟变的字段），空闲 125 s 问 5 次。
- **改法**：
  - `chat-page.js`：历史列 HTML 抽成 `csSideHtml`；提醒 / 定时检查以 `#cs`（会话页本身）为准，没有历史列的页面也照样带 `?since=<sig>` 问。列表从空变成有时由 `csListAdd` 在原处插入历史列并去掉 `cs-no-history`（与重进页面画出的一样，当前会话行照样高亮），输入框、已输入的文字和焦点都不动；之后的变化照旧按行打补丁。列表仍为空时什么都不动。定时检查在第一次打开会话页时启动（不再要求已有历史）。
  - `live-session.js`：只有 `rev` 的写入数部分变了（或 `busy` 变了）才提醒历史列；只是分钟或等待后缀变了不问。其他页面对 `rev` 的用法不变。
  - 不加任何限制，没有新接口。
- **数字**（1024×655，演示数据 + 假 Claude Code，一轮约 3 s；`tb-measure/cs_list_first.py`：页面停在没有历史的会话页、输入框里写了一半，另一个客户端建第一个会话并发一轮；之后停在该会话空闲 125 s；HEAD 构建与本次各跑）：

| | 历史列出现 | 显示答完 | 空闲 125 s 列表请求 |
|---|---|---|---|
| 改前 | 20 s 内不出现 | 不出现 | 5 次 |
| 改后 | 0.45–0.50 s（4 次） | 3.44–3.50 s | 0 次 |

  改后输入框文字、焦点保持，无脚本错误。
- **测试**：`TestChatListLive` 加上没有历史的页面：空列表不加列、`since` 照带；第一个会话出现时插入历史列、去掉 `cs-no-history`、行带上 `_h`；之后按行打补丁复用同一节点；打开的会话不在列表里时插入的列能标出当前行；并检查 `renderChat` 总是启动定时检查。`TestEventsClient` 加上只变分钟 / 只加等待后缀时不提醒。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-0400-chat-list-first-zh-CN.png`、`-en.png`（1024×655，石墨；另一处建的第一个会话出现在历史列，输入框里的半句话还在）。

**心得**：「页面某块不存在就不处理」的守卫（`if (!$("#cs-list")) return`）在列表从无到有时正好挡掉了最需要的那次刷新；守卫应挂在页面级的容器上，块不存在时由刷新负责把它建出来。带时间片的版本号用来做「有没有写入」的判断前要先去掉时间部分。

**参考**：沿用上一轮 open-webui/open-webui `src/lib/components/layout/Sidebar.svelte` 的思路（侧栏按 `chat:list` 事件更新，与侧栏当前是否有内容无关）；只借思路，不抄代码。

**后续想法**：
- 列表在别处被清空时历史列仍保留旧行（避免正在用的页面突然变形），可考虑把行标灰或显示「已在别处删除」。
- 删除会话、绑定修改等也会动写入数，若只想对会话表变化提醒，可在变更流里加一个会话表指纹（本轮数字显示空闲已为 0 次，暂不需要）。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30（续）：打开的会话在别处被删除时就地说明，不再悄悄发不出去；列表在别处清空时历史列不再留着旧行（BUG / 状态不一致）

这是 2026-11-30 07:50 Asia/Shanghai 的优化，接上一轮的后续想法「列表在别处被清空时历史列仍保留旧行」。推送前 CI 最近一次（d290c01）四格全绿。

- **问题**（`tb-measure/cs_gone.py`：页面停在会话 B、输入框写了半句，另一个客户端删掉 B，之后再删掉 A，HEAD 构建实测）：
  - B 那一行在约 1 s 内从历史列消失，但右侧仍是 B 的对话和可用的输入框、按钮，页面没有任何说明；点「发送」只得到一行「会话不存在或已删除」。
  - 输入框里的半句话存在 `cs_<B>` 草稿里，去「新会话」后是空的：等于丢了。
  - 列表在别处被清空（A 也删掉）时历史列整份不动，A 这一行一直留着，点进去是错误页。
- **改法**：
  - `chat-page.js` `csListPatch`：别处删掉的行照旧移除，唯独打开的会话那一行留在原位，并用它自己的读取（`bindChat` 的 `load`，带 `since`，一般只回 `{unchanged}`）确认一次——它可能只是掉出了最近 200 个，不能只凭列表判定已删。列表为空时不再整列不动：只留打开的那一行；没有打开的会话时显示「还没有会话」（列宽不变，不跳）。
  - `run-chat.js` `bindChat`：传了 `onGone` 的页面在读取或发送返回 404 时进入「已删除」状态：只调用一次 `onGone`，停止轮询和直播流，之后不再读取、不再发送；发送按钮、权限和推理强度下拉禁用；不显示报错行，输入框文字不动。发送时才发现 404（列表还没来得及提醒）也走同一条路。运行详情页的继续对话（没有 `onGone`）行为不变。
  - 会话页 `onGone` 不再直接跳到 `#/chat`，改为 `csGone`：行标灰加删除线（`aria-disabled`，悬停「已在别处删除」），头部和草稿栏按钮禁用，输入框上方一条说明（悬停看详细原因：记录只留在本页、每一轮的运行仍在「运行」里）和「在新会话中继续」：把输入框文字接在新会话已有草稿后面带过去，并清掉已删会话的草稿。
  - 不加任何限制，没有新接口；中英文案、石墨 / 潮汐 / 午夜都用现有 token（`--warn-50` / `--warn-line`）。
- **前后对比**（同一脚本，HEAD 构建 vs 本次，1024×655）：

| | 改前 | 改后 |
|---|---|---|
| 打开的会话在别处删除后页面 | 约 0.97 s 后那一行消失，右侧无说明 | 约 1.02 s 后行标灰 + 说明条 |
| 点发送 | 可点，报「会话不存在或已删除」 | 已禁用（删除按钮也禁用） |
| 去新会话后输入框 | 空（半句话丢了） | 带上半句话 |
| 列表在别处清空 | 留着已删的 A | 只留标灰的 B（无打开会话时显示「还没有会话」） |

  无脚本错误。
- **测试**：新增 `TestChatGoneStopsSending`（node 下跑真实 `bindChat`：读取 404 只调一次 `onGone`、停轮询和流、发送禁用、文字保留、之后读取 / 发送都不再请求；发送 404 同样进入已删除且没有报错行；没有 `onGone` 时照旧显示错误；并检查会话页接上 `csGone` 和 `csListWatch.check`）。`TestChatListLive` 加上：打开的行掉出列表时留在原位并只确认一次、`csRowGone` 幂等、标灰后清空列表只剩它且不再确认、无打开会话时清空显示一次「还没有会话」且有新会话时去掉、`csGoneCarry` 的拼接 / 空白 / 重复。`TestChatEffortUI` 跟着新的禁用条件更新。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`node --check static/app.js`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-0800-chat-gone-zh-CN.png`、`-en.png`、`-zh-CN-midnight.png`、`-zh-CN-tide.png`（1024×655；悬停说明条看详细原因）。

**心得**：「列表里没有了」不等于「已删除」——列表有 200 行上限，判定要交给那个对象自己的读取；而读取已有 `since` 指纹，确认一次几乎不花钱。页面跳走看似干脆，却把用户正在读的内容和正在写的字一起带走了，就地标记 + 一个明确的下一步更稳。

**参考**：open-webui/open-webui `src/lib/components/chat/Chat.svelte`（`refreshChat` 读取失败时清空对话并 `goto('/')`）作为反例：本轮保留可读的记录、带走输入框文字，只借「读取失败即判定对话不可用」的思路，不抄代码。

**后续想法**：
- 会话里有未保存的技能草稿时被别处删除，草稿也就没了；可确认删除接口如何处理草稿文件夹，再考虑删除确认框里提示「有 N 份未保存的草稿」。
- 运行详情页的继续对话被删后仍是旧的「清空重来」行为，可评估是否也给出说明。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30（续）：删除会话时点名还没保存的技能草稿（数据丢失提示）

这是 2026-11-30 11:50 Asia/Shanghai 的优化，接上一轮后续想法「会话里有未保存的技能草稿时被删除，草稿也就没了」。推送前 CI 最近一次（3f65de7 / fe439f0）全绿。

- **问题**：技能草稿只放在会话文件夹（`<data>/chat-sessions/<id>/`）里，`DeleteChatSession` 删行后连文件夹一起删。确认框只说「对话记录会删除；运行记录保留」，草稿栏里标着「有改动」的草稿（模型改过、还没「保存为版本」）会被静默一起删掉。已保存为版本的草稿在技能里，不受影响。
- **改法**（只动 WebUI，不加任何限制，没有新接口）：
  - 草稿栏 `csDraftBar` 多一个 `unsaved()`：点删除时重新读一次草稿（页面上的状态可能是上一轮的），读失败用最后已知状态；返回 `unsaved` 为真的草稿的技能名。
  - 删除确认框正文由 `csDelBody` 组成：有未保存的草稿时加一行「有 N 份技能草稿的改动还没保存为版本（A、B），会随会话一起删除；要留下请先点草稿栏的「保存为版本」。已保存的版本不受影响。」最多列 5 个，中文用「、」、英文用「, 」。没有草稿时文案不变。读取期间删除按钮禁用，避免连点出两个框。
- **前后**：演示数据里一个改过草稿的会话点删除——改前确认框不提草稿；改后点名 `repo-summary`，多 1 次草稿读取（本机 < 10 ms）。
- **测试**：新增 `TestChatDeleteNamesUnsavedDrafts`（node 下跑真实 `csDraftBar` / `csDraftUnsaved` / `csDelBody`：会话带来的旧状态不额外请求、`unsaved()` 重新读一次并只点名未保存的、读失败退回最后状态、无草稿时正文不变、超过 5 个省略、中英分隔符；检查删除按钮接线和中英文案）。`go test ./...`、`go vet`（含 GOOS=windows）、`gofmt -l`、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-1200-del-unsaved-drafts-zh-CN.png`、`-en.png`（1024×655，石墨）。

**心得**：确认框要说的是「这一步会额外带走什么」，而那份信息往往在别的组件里（这里是草稿栏的闭包）；让组件暴露一个只读查询比在点击处重新拼状态更不容易漂移。确认前现读一次，比相信页面缓存更稳。

**参考**：无外部借鉴。

**后续想法**：
- 会话在别处被删除时（`csGone`）若当时有未保存草稿，可在说明条里一并提示草稿已随会话删除。
- 运行详情页的继续对话被删后仍是旧的「清空重来」行为。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30（续）：运行详情页的继续对话在别处被删除后不再每次发送都报错（BUG / 卡死）

这是 2026-11-30 16:00 Asia/Shanghai 的优化，接上一轮后续想法「运行详情页的继续对话被删后仍是旧的『清空重来』行为」。推送前 CI 最近一次（c31bb91）全绿。

- **问题**（`tb-measure/rc_reset.py`：运行详情页的继续对话已有一轮，另一个客户端删掉这段对话，页面空闲（不轮询）时输入并连点两次发送，HEAD 构建实测）：
  - 两次发送都只得到「会话不存在或已删除」，旧的一轮还显示着，「在会话中打开」仍指向已删的会话（点进去是错误页）；新会话数 0 → 0。不刷新页面就再也发不出去。
  - 原因：`bindChat` 只有读取 404 才会清空重来；发送 404 在没有 `onGone` 时只显示错误，`st.id` 仍是已删的会话。读取 404 的清空也是静默的，且不停正在跑的轮询和直播流。
- **改法**（只动 WebUI，不加任何限制，没有新接口）：
  - `run-chat.js` `bindChat` 抽出 `reset()`：读取或发送返回 404 且页面没有 `onGone` 时都走它——清掉会话 id、指纹和线程，停轮询和直播流，清错误行，输入框文字不动，再调用页面的 `o.onReset()`。下一次发送照旧经 `o.create` 从这次运行开一段新对话。
  - `bindRunChat` 的 `onReset` → `rcResetNote`：隐藏「在会话中打开」，输入框上方一条说明「这次运行的对话已在别处删除，再发送会从这次运行开始新的对话。」（悬停看原因：另一个标签页 / 设备 / 命令行删除；输入框文字还在；运行本身和日志不受影响）。复用会话页 `.cs-gone` 样式（`--warn-50` / `--warn-line`），新对话第一次 `onPaint` 时移除。
  - 会话页（有 `onGone`）行为不变。
- **前后对比**（同一脚本，1024×655）：

| | 改前 | 改后 |
|---|---|---|
| 删除后第 1 次发送 | 报「会话不存在或已删除」，旧轮次留着，打开链接可见 | 无错误行，线程清空 + 说明条，打开链接隐藏，文字保留 |
| 第 2 次发送 | 同样报错，新会话 0 → 0 | 开出新对话并发出，新会话 0 → 1，说明条消失 |

  无脚本错误。
- **测试**：`TestChatGoneStopsSending` 里「运行的继续对话」一段改为断言新行为：发送 404 只调一次 `onReset`、无错误行、文字保留、发送可用、线程清空；再发送先 `create` 再 POST 新会话的 turns；读取 404 同样重置并停轮询，之后不再请求；并检查 `bindRunChat` 接上 `rcResetNote`。`go test ./...`、`go vet`（含 GOOS=windows）、`gofmt -l`、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-1600-run-chat-reset-zh-CN.png`、`-en.png`、`-zh-CN-midnight.png`（1024×655，悬停说明条）。

**心得**：同一个 404 在「读」和「写」两条路径上的处理不一致，是这类卡死的常见来源；把「对象没了」的收尾抽成一个函数，两条路径都调它，页面只负责解释。

**参考**：无外部借鉴。

**后续想法**：
- 会话在别处被删除时（`csGone`）若当时有未保存草稿，可在说明条里一并提示草稿已随会话删除。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30（续）：会话在别处被删除时说明条点名一起删掉的未保存草稿；草稿栏不再被迟到的应答重新点亮（数据丢失提示 / BUG）

这是 2026-11-30 04:00 America/Los_Angeles 的优化，接上一轮后续想法「会话在别处被删除时（`csGone`）若当时有未保存草稿，可在说明条里一并提示」。推送前 CI 最近一次（d0b6386）全绿。

- **问题**（`tb-measure/cs_gone_drafts.py`：会话里有一份改过、没保存为版本的草稿；点「保存为版本」并把应答扣住，另一个客户端删掉会话，说明条出现后放行应答，HEAD 构建实测）：
  - 说明条只说「这个会话已在别处删除」，草稿栏仍显示「有改动」，看不出这些改动已经随会话文件夹一起没了。
  - `csGone` 只把当时的按钮禁用一次；草稿操作的应答（404）回来后 `act()` 收尾 `busyOp = false; paint()` 重画草稿栏，「用草稿试跑 / 保存为版本 / ✕」又变成可点，并弹出「会话不存在或已删除」。
- **改法**（只动 WebUI，不加任何限制，没有新接口）：
  - `csDraftBar` 多一个 `gone()`：进入冻结状态——`paint()` 一律禁用按钮、「改技能」禁用；之后的读取、操作应答和会话重画都不再改草稿状态，也不弹错误；返回最后已知状态里未保存草稿的技能名（服务端已无可问）。
  - 会话页 `onGone` 把 `drafts.gone()` 交给 `csGone`；有未保存草稿时说明条第二行「其中 N 份草稿的改动没保存为版本（A、B），已一并删除。」，悬停给出完整一句加原因（草稿只在会话文件夹里；之前保存的版本仍在技能里）。没有就不加这一行。名字列表与删除确认框共用新的 `csNameList`（最多 5 个，中文「、」、英文「, 」）。
- **前后对比**（同一脚本，1024×655）：

| | 改前 | 改后 |
|---|---|---|
| 说明条 | 只说会话已删除 | 第二行点名 repo-summary 的改动已一并删除 |
| 迟到的「保存为版本」应答之后可点的草稿按钮 | 试跑、保存为版本、✕ | 无 |
| 错误提示 | 「会话不存在或已删除」 | 无 |

  说明条出现时间不变（约 0.79 s），无脚本错误。
- **测试**：新增 `TestChatGoneNamesDrafts`（node 下跑真实 `csDraftBar` / `csGone`：`gone()` 不再请求并返回未保存的名字、迟到的 404 不点亮按钮也不弹提示、之后的会话重画和「改技能」不动、说明条第二行与 tooltip 转义并点名、无草稿时没有第二行、长列表省略）。`TestChatGoneStopsSending`、`TestChatDeleteNamesUnsavedDrafts` 跟着接线更新。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-0400-chat-gone-drafts-zh-CN.png`、`-en.png`（1024×655，石墨，悬停第二行）。

**心得**：「对象没了」时只把按钮禁用一次不够，组件自己的异步收尾会按旧状态重画回来；冻结要做成组件内部的状态（`paint()` 认它），而不是外部对 DOM 的一次性修改。

**参考**：无外部借鉴。

**后续想法**：
- 冻结后的草稿行状态仍写「有改动」，可改成「已随会话删除」并淡化整行。
- 扩展提议区（`#cs-caps`）在会话被删后是否也有类似的迟到应答重画，值得同样检查。
- 技能很多时草稿栏超过 3 行折叠、扩展提议区多行按钮是否需要 subgrid、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30（续）：会话在别处被删除时，头部按钮和权限 / 推理强度的应答不再报「会话不存在」、不再把按钮重新点亮（BUG / 状态不一致）

这是 2026-11-30 07:55 America/Los_Angeles 的优化，接上一轮后续想法「扩展提议区 / 其他按钮在会话被删后是否也有迟到应答重画」。

- **问题**（`tb-measure/cs_gone_head.py`：会话页打开着，一个操作正在进行或它的对话框开着时，另一个客户端删掉这个会话，之后应答（404）回来；HEAD 构建实测）：
  - 删除确认框开着时会话在别处被删，点「删除」：弹红色「会话不存在或已删除」，删除按钮重新可点，页面停在已删的会话上。
  - 「存为任务」进行中被删：弹英文原文「session not found」（`fail` 直接显示服务器消息），按钮重新可点。
  - 「能力」对话框开着时被删，点保存：对话框不关，里面一行「会话不存在或已删除」，再点还是一样。
  - 权限下拉改动进行中被删：输入框下方出现「会话不存在或已删除」；推理强度同理。
- **改法**：
  - `run-chat.js` 新增 `rcGone404(e)`：只有 404 且 `code === "not_found"`（`chatErr` 给的）才算会话没了；路由不可用的 404 没有 code，仍按普通错误处理。
  - `bindChat` 的权限 / 推理强度 PUT 遇到会话没了走和读取 404 同一条路（新的 `lost()`：会话页调 `onGone` 一次、不显示报错行；运行详情页的继续对话照旧从头开始）。返回值新增 `lost` / `isGone`，给页面自己的按钮用。
  - `chat-page.js`：删除时会话已不存在算「已经删了」（提示「会话已删除」、回到会话列表）；读未保存草稿期间被删就不再弹确认框；存为任务、外部工具授权遇到会话没了交给 `chat.lost()`，不弹错；能力对话框保存遇到会话没了关闭对话框并交给页面说明条；所有这些按钮在应答回来后按 `chat.isGone()` 决定是否可点，不再无条件恢复。
  - 没有新接口、新文案，不加任何限制。
- **前后对比**（同一脚本，1024×655，zh-CN）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 删除确认框开着时被删，点删除 | 红色「会话不存在或已删除」，按钮重新可点 | 「会话已删除」，回到 `#/chat` |
| 存为任务进行中被删 | 红色「session not found」，按钮重新可点 | 无提示，按钮保持禁用，说明条在 |
| 能力对话框保存 | 对话框不关，报「会话不存在或已删除」 | 对话框关闭，按钮禁用，说明条在 |
| 权限改动进行中被删 | 输入框下方报错 | 无报错，下拉禁用、回到原值 |

  四个场景都无脚本错误。
- **测试**：新增 `TestChatActionsFindGone`（node 下跑真实 `bindChat` / `csCapsDialog` / `rcGone404`：推理强度、权限 404 not_found 调 `onGone` 一次、无报错行、控件禁用、输入框文字保留、之后不再读取；不带 code 的 404 仍是普通错误；运行详情页的继续对话从头开始；能力对话框 404 关闭并交给页面、409 仍显示错误；会话页各按钮接线）。`TestChatEffortUI` 跟着更新。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-0755-chat-gone-head-zh-CN.png`、`-en.png`（1024×655，石墨；能力对话框保存后：对话框已关，头部按钮禁用，只有说明条）。

**心得**：「对象没了」的判断不能只放在轮询里；每个以会话为目标的按钮的应答都可能是第一个发现的，也可能是最后一个回来的。把「发现」（`lost()`）和「是否已没了」（`isGone()`）作为组件接口暴露出来，比各处各自写 `b.disabled = false` 可靠。另外 404 要看 code：同一状态码也用于「路由不可用」，不能一律当成已删。

**参考**：无外部借鉴。

**后续想法**：
- 外部工具授权对话框里的保存 / 撤销遇到会话没了仍在对话框内报错，可同样关闭并交给页面。
- 回答中的「停止」、轮次的「撤销改动」在会话被删后的应答尚未逐一检查。
- 冻结后的草稿行状态仍写「有改动」，可改成「已随会话删除」；技能很多时草稿栏折叠、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30（续）：外部工具授权的保存 / 撤销不再一律报 500；会话在别处被删除时关闭对话框交给页面说明，扩展已变时自动重新载入并点明原因（BUG / 状态不一致）

这是 2026-11-30 11:47 America/Los_Angeles 的优化，接上一轮后续想法「外部工具授权对话框里的保存 / 撤销遇到会话没了仍在对话框内报错」。

- **问题**（`tb-measure/cap_grants_err.py`：会话页打开「外部工具授权」，列表用一个 MCP 扩展填上，保存走真实服务器；HEAD 构建实测）：
  - `handleCapabilityGrants` 把所有错误交给 `chatErr`，它不认识 `CapabilityError`：会话正在回答（`session_busy`）、扩展已更新（`version_changed`）、工具变了（`discovery_changed`）、扩展已不在会话里（`not_bound`）、未知工具（`unknown_tool`）全部变成 **HTTP 500**，对话框里显示英文原文（如「capability must be bound to this session」）。
  - 会话在别处被删除后点保存：服务端 `Scan` 得到 `sql.ErrNoRows` 原样返回，500 加「找不到对应的记录，可能已被删除。」，对话框不关，说明条已经出现在后面；扩展被卸载时同理。
  - 「扩展已变」这类错误只能自己关掉对话框再打开才能看到新的列表。
- **改法**（不加任何限制，没有新接口）：
  - 服务端：`webui.capErr` 统一写 `CapabilityError` 的状态码和 code（`handleCapabilities` 原有逻辑抽出来共用），其余错误照旧走 `chatErr`；授权写入时会话不存在返回 `ErrChatSessionNotFound`（404 `not_found`），扩展已不是已安装状态返回 409 `not_installed`。
  - WebUI：`capGrantsDialog(sid, onGone)`：404 `not_found` 关闭对话框、调页面的 `chat.lost()`（与能力对话框同一条路，只由说明条解释）；`not_bound` / `version_changed` / `discovery_required` / `discovery_changed` / `not_installed` 关闭后用最新列表重新打开，原因写在那一行下面并滚到可见处（1024×655 下原本被吸底的「关闭」栏挡住）；那一行已不在（卸载 / 解绑）就用一条提示说。其余 code 用新的中英文案 `cap.grant_err_*`，没有对应文案的退回 `rcErrText`。登录失效交给 API 层，不写错误行。
- **前后对比**（同一脚本，1024×655，zh-CN / en）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 扩展不在会话里时保存 | 500，「capability must be bound to this session」 | 409 `not_bound`，重新载入列表，该行写「这个扩展已不在本会话的能力里，列表已重新载入。」 |
| 会话在别处被删除后保存 | 500，对话框内「找不到对应的记录，可能已被删除。」，对话框不关 | 404 `not_found`，对话框关闭，只剩页面说明条 |

  四个场景都无脚本错误。
- **测试**：新增 `TestCapabilityGrantGoneAnswers`（卸载后 409 `not_installed`；会话删除后 PUT / DELETE 都是 `ErrChatSessionNotFound`）、`TestCapabilityGrantErrorCodes`（`CapabilityError` 含包装后的保留状态码和 code，会话不存在 404 `not_found`；改前全部 500）；`testdata/capability-grants.cjs` 新增：删除后关闭并通知页面一次、不带 code 的 404 仍是普通错误、忙时翻译文案并恢复控件、工具变了时重新打开且原因在该行并滚到中间、行已不在时用提示、登录失效不写错误行。`TestChatActionsFindGone` 跟着接线更新。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-1147-cap-grants-stale-zh-CN.png`、`-en.png`（1024×655，石墨；重新载入后原因显示在该扩展行下方）。

**心得**：同一个 handler 文件里两个入口各用一套错误写法（`handleCapabilities` 认 `CapabilityError`，`handleCapabilityGrants` 只用 `chatErr`），结果服务端精心设计的 409 code 从来没到过页面。错误映射要做成一个函数让所有入口共用；另外 `Scan` 的 `sql.ErrNoRows` 不能原样往上抛，要在知道「是什么没了」的地方翻译成领域错误。

**参考**：无外部借鉴。

**后续想法**：
- 回答中的「停止」、轮次的「撤销改动」在会话被删后的应答仍未逐一检查（它们以运行为目标，运行行不随会话删除，预计无害）。
- 冻结后的草稿行状态仍写「有改动」，可改成「已随会话删除」；技能很多时草稿栏折叠、`allowAllUnixSockets` 显式开关仍待做。
- 其他直接调用 `chatErr` 的非会话 handler 是否也吞掉了自己的错误类型，值得统一排查一次。

### 2026-11-30（续）：扩展绑定和依赖偏好设置的错误不再一律报 500 英文原文（BUG / 错误映射）

这是 2026-11-30 15:46 America/Los_Angeles 的优化，接上一轮后续想法「其他直接调用 `chatErr` 的非会话 handler 是否也吞掉了自己的错误类型」。

- **问题**（`tb-measure/cap_pref_err.py`：「扩展 → 工具与运行时 → 依赖偏好设置」里填 `dws` / 相对路径 `bin/dws` 保存；HEAD 构建实测）：
  - `handleCapabilityDependencyPreferences`、`handleCapabilityBindings`（含 `/targets`）把错误交给 `chatErr`，它不认识 `CapabilityError`：相对路径（`invalid_path`）、命令名不合法（`invalid_tool`）、超过 128 条偏好（`preference_limit`）、每个任务 / 节点超过 16 个扩展（`binding_limit`）、绑定对象已删除（`invalid_owner`）全部变成 **HTTP 500**，对话框显示英文原文（如「configured executable path must be absolute」，中文界面也是）。
  - 绑定对话框开着时扩展被卸载再点绑定：`Store.Get` 的 `sql.ErrNoRows` 原样上抛，500 加「找不到对应的记录」。
- **改法**（不加任何限制，没有新接口）：
  - 两个 handler 改用上一轮抽出的 `capErr`（保留 `CapabilityError` 的状态码和 code，其余照旧走 `chatErr`）。
  - `CapabilityBindingRequest`：扩展已不是已安装状态返回 409 `not_installed`。
  - WebUI 新增 `capErrText(e)`：有 `cap.err_<code>` 文案就用（6 条，中英），否则退回 `rcErrText`；登录失效交给登录框，不写错误行。绑定对话框的绑定 / 解绑、依赖偏好的保存 / 重置都用它。
- **前后对比**（同一脚本，1024×655）：

| | 改前 | 改后 |
|---|---|---|
| 依赖偏好填相对路径保存 | HTTP 500，「configured executable path must be absolute」 | HTTP 400 `invalid_path`，「可执行文件路径要写完整的绝对路径，或留空。」/ en 同义 |
| 绑定时扩展已卸载 | 500，「找不到对应的记录…」 | 409 `not_installed`，「这个扩展已卸载，不能再绑定。」 |

  无脚本错误。
- **测试**：新增 `TestCapabilityBindingPreferenceErrorCodes`（绑定 PUT、`/targets`、偏好 PUT 三个入口：`CapabilityError` 含包装后保留状态码和 code，其余 500；改前全部 500）、`TestCapabilityBindingPreferenceErrorTexts`（两个对话框都用 `capErrText`，6 个 code 中英文案齐全，并在 node 下跑 `testdata/capability-errors.cjs`：翻译、退回、登录失效、绑定 / 解绑 / 保存偏好失败后错误行和按钮恢复）、`TestCapabilityBindingGoneAnswers`（绑定对象不存在 400 `invalid_owner`，扩展卸载后 409 `not_installed`）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-1600-cap-pref-err-zh-CN.png`、`-en.png`（1024×655，石墨）。

**心得**：上一轮把 `capErr` 抽出来后，`rg chatErr\(` 一遍就能找到同类遗漏；错误映射函数存在不等于每个入口都用上了，抽函数的那一轮就该顺手把调用点扫完。

**参考**：无外部借鉴。

**后续想法**：
- `invalid_owner` 时可以像授权对话框一样用最新的目标列表重新打开绑定对话框，而不是只提示。
- 依赖偏好对话框保存成功后整个关掉再打开（会闪一下），可改为原地重画列表。
- 冻结后的草稿行状态仍写「有改动」；技能很多时草稿栏折叠、`allowAllUnixSockets` 显式开关仍待做。

### 2026-11-30（续）：会话在别处被删除后，草稿行不再写「有改动」，改为「改动已随会话删除」并标灰（状态不一致 / 数据丢失提示）

这是 2026-11-30 19:52 America/Los_Angeles 的优化，接连续几轮后续想法里的「冻结后的草稿行状态仍写『有改动』，可改成『已随会话删除』」。

- **问题**（`tb-measure/cs_gone_draft_row.py`：会话里有一份改过、没保存为版本的草稿，另一个客户端删掉会话；HEAD 构建实测）：说明条已经说草稿一并删除，但草稿行本身仍以警示色写「有改动」（或「已存为 vN，待采用」），过期标记、只读眼睛图标照旧，悬停仍说「之后每轮都用草稿代替原版本」——同一屏两处说法矛盾。
- **改法**（只动 WebUI，不加任何限制，没有新接口）：`csDraftRowHtml` 多一个 `lost` 参数，`csDraftBar` 冻结（`gone`）后传入。未保存的行写「改动已随会话删除」/ “Changes deleted”，其余写「已随会话删除」/ “Deleted”（没有丢未保存的改动），红色；整行虚线边框、`--surface-2` 底、名称灰化；不再显示过期标记和只读图标；悬停说明草稿只在会话文件夹里、之前保存的版本仍在技能里。按钮照旧全部禁用。三套主题都有 `--surface-2` / `--danger`。
- **前后对比**（同一场景，1024×655）：

| | 改前 | 改后 |
|---|---|---|
| 草稿行状态 | 「有改动」（警示色） | 「改动已随会话删除」（红色，整行灰化） |
| 悬停 | 「从 v1 开始…之后每轮都用草稿代替原版本」 | 「这份草稿的改动没保存为版本，已随会话文件夹一起删除；之前保存的版本仍在技能里」 |

  英文状态最初写成 “Changes deleted with the session”，在 1024×655 下把技能名挤成「rep…」，改短为 “Changes deleted”，完整说法放 tooltip。无脚本错误、无提示弹出。
- **测试**：新增 `TestChatGoneDraftRowSaysDeleted`（node 下跑真实 `csDraftRowHtml`：正常行不变；冻结行 `gone` 类、两种状态文案、tooltip 转义、无过期标记和只读图标、四个按钮禁用；草稿栏把 `gone` 传给行；中英 4 条文案、两条样式存在）。`TestChatGoneNamesDrafts` 断言冻结前不带、冻结后每次重画都带 `lost`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-1952-chat-gone-draft-row-zh-CN.png`、`-en.png`（1024×655，石墨，悬停草稿行）。

**心得**：冻结（禁用按钮）只解决了「不能再点」，没解决「还在说旧话」；组件进入终态时，状态文字和 tooltip 也要一起换成终态的说法。英文文案要在 1024 宽下实拍，长句会挤掉更重要的名字。

**参考**：无外部借鉴。

**后续想法**：
- 扩展提议区（`#cs-caps`）在会话被删后的迟到应答重画仍待检查。
- 技能很多时草稿栏折叠、`allowAllUnixSockets` 显式开关仍待做；`invalid_owner` 时重新打开绑定对话框。

### 2026-11-30（续）：依赖偏好设置保存 / 重置后原地重画列表，不再关掉再打开（闪烁 / 多余请求）

这是 2026-11-30 23:50 America/Los_Angeles 的优化，接上上轮后续想法「依赖偏好对话框保存成功后整个关掉再打开（会闪一下），可改为原地重画列表」。

- **问题**（`tb-measure/cap_pref_inplace.py`：打开「扩展 → 工具与运行时 → 依赖偏好设置」，保存 `dws`、`rg` 两条再重置 `dws`；HEAD 构建实测）：
  - 每次保存 / 重置成功都 `close()` 再调用 `capDependencyPreferences()`：对话框整个拆掉，等一次 GET 回来后重建，3 次改动拆了 3 次（`#modal-root` 里 `.modal-bg` 被移除 3 次，中间有空窗），请求 `PUT GET PUT GET DELETE GET` 共 6 次。而 PUT / DELETE 的应答本身就带完整列表，那次 GET 纯属多余；如果这次 GET 失败，对话框就直接没了。
  - 列表每条是一个 `<p>` 加一个独占一行的按钮，没有路径时写成「rg ·  · 优先使用托管版本」（两个点中间空着）。
- **改法**（只动 WebUI，不加任何限制，没有新接口）：
  - 新增 `capPreferenceRows(list)`：一行一条，名称加粗、`路径 · 方式` 灰色单行省略（完整内容放 `data-tip`）、右侧「重置偏好」；没有路径就不写；空列表写「还没有偏好：每个工具都先找兼容的系统版本。」（中英）。
  - 保存 / 重置用 PUT / DELETE 的应答原地重画 `[data-preferences]`，不再关再开、不再 GET。保存成功清空表单并清掉未保存标记（关闭时不会误问「放弃修改？」），焦点回到工具名称；重置按钮禁用后焦点会掉到 `<body>`，重画后放回工具名称。
  - 每次请求带序号，比已画的旧的应答跳过；对话框关掉后迟到的应答不画；失败时照旧用 `capErrText` 写错误行、按钮恢复、列表不动。
  - 样式 `.cap-pref-row`：32px 行高、8px 间距、上下分隔线，只用 `--border` 等变量，石墨 / 潮汐 / 午夜都正常。
- **前后对比**（同一脚本，1024×655，石墨，zh-CN / en 相同）：

| | 改前 | 改后 |
|---|---|---|
| 3 次改动的请求 | 6 次（`PUT GET PUT GET DELETE GET`） | 3 次（`PUT PUT DELETE`） |
| 对话框被拆掉重建 | 3 次 | 0 次 |
| 重置后焦点 | 重开的对话框第一个输入框 | 工具名称（同一个对话框） |
| 无路径的行 | 「rg ·  · 优先使用托管版本」 | 「**rg** 优先使用托管版本」 |

  无脚本错误。另在潮汐（浅色）、午夜（深色）和空列表下各看了一次，分隔线和文字都正常。
- **测试**：新增 `TestCapabilityPreferencesRedrawInPlace`（源码里不再有关再开；中英空列表文案、两条样式存在；在 node 下跑 `testdata/capability-preferences.cjs`：行的格式与转义、空路径不写、保存只有一次 PUT 且对话框不重开、表单清空并清掉未保存标记、重置后焦点留在对话框、旧应答后到不覆盖、失败时错误行翻译且列表不动、关掉后迟到应答不画）。`capability-errors.cjs` 照旧通过。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`node --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-11-30-2356-cap-pref-inplace-zh-CN.png`、`-en.png`（1024×655，石墨，保存三条、重置一条之后）。

**心得**：「改完关掉再打开」是最省事的刷新写法，但写接口时已经让 PUT / DELETE 返回完整列表，前端没用上，白白多一次往返还换来一次闪烁。原地重画时要顺手处理三件事：表单的未保存标记、被禁用按钮丢掉的焦点、多个请求乱序回来。

**参考**：无外部借鉴。

**后续想法**：
- 绑定对话框绑定成功后直接关掉加提示，留在对话框里把新绑定加进列表可能更顺手；`invalid_owner` 时用最新目标列表重画仍待做。
- 扩展来源对话框已是原地 `refresh()`，但每次改动后仍再 GET 一次列表，可看应答能否直接带上列表。
- 扩展提议区（`#cs-caps`）在会话被删后的迟到应答重画、技能很多时草稿栏折叠、`allowAllUnixSockets` 显式开关仍待做。

### 2026-12-01：导入的扩展包在决定后清掉审阅副本，「清理」也能回收（缺少清理 / 资源浪费）

这是 2026-12-01 03:50 America/Los_Angeles 的优化。没有接上轮的想法，换到一个还没人看过的地方：扩展的缓存目录。

- **问题**：会话里「导入扩展包」时，`cacheImportedSnapshot` 把包里的全部文件（JSON，内容按 base64 存，约 1.4 倍）写到 `data/cache/capability-imports/<sha256>.json`，供审阅和确认时读取。之后不管是安装、忽略、失败还是 24 小时后过期，这份副本都**永远不删**：安装后版本已有自己的快照（`capabilities/<id>/<version>/src`），副本纯属多余。它算在扩展「缓存」的 1 GiB 配额里（`CheckQuota` 量整个 `cache/`），但「扩展 → 存储 → 清理」只回收 npm / uv / oci 三类缓存，用户没有任何办法把它降下来；超了以后托管工具安装一律报配额已满。崩溃留下的 `.stage-*` 也没人管。
- **改法**（不加任何限制，没有新接口、没有迁移）：
  - 新增 `internal/app/capability_import_cache.go`。`pruneImportedSnapshots` 按「还有用的才留」做标记—清除：只用 `json_extract` 读出仍未决定的导入提议（`applying`，或 `pending` 且未过期，来源为 `bundle`）的 `files_sha256`，目录里不在其中的 `<sha256>.json` 和所有 `.stage-*` 删掉；名字不像副本的文件不碰。
  - 何时清：导入的提议被确认 / 忽略之后（不论成败）、每次新导入之后（顺带清掉过期的）、启动时（在把中断的 `applying` 记为失败之后）、以及用户点「清理」时（结果并进 `cache_files` / `freed_bytes`，「清理」本来就会显示）。
  - 写副本和插入提议行放在同一把 `importMu` 里，与清理互斥，清理不会在两步之间把刚写的副本当成没人用。插入失败时副本不当场删（另一个会话可能正在审同一个哈希），留给下一次清理。依赖解析挪到写副本之前，锁里不做网络请求。
  - `proposalFiles`：来源是 `bundle` 而副本已不在时，从已安装版本的快照读（`ExportBundle` 带完整性校验，哈希照旧比对）。这样「重新扫描」一个导入安装的扩展（它的提议来源也是 `bundle`）在副本清掉后仍能预览文件和确认。
- **前后对比**（`internal/app` 里的临时测试：10 个各带 2 MB 文件的不同扩展包，9 个忽略、1 个安装，然后点「清理」）：

| | 改前 | 改后 |
|---|---|---|
| 留在 `cache/capability-imports` 的副本 | 10 个，27.96 MB | 0 |
| 点「清理」后 | 仍 10 个（清理不认识这个目录） | 0（旧版本留下的也一并回收并计入释放字节） |
| 占满 1 GiB 缓存配额所需的导入量 | 约 730 MB 原始文件，之后托管安装失败 | 不会因导入累积 |

- **测试**：新增 `capability_import_cache_test.go`：待决定时副本保留；忽略后、安装后都清掉；安装后「重新扫描」在没有副本时仍能看文件并确认；过期提议的副本和 `.stage-*` 被清、无关文件保留；「清理」回收旧版本留下的副本并报告字节；启动时清掉已决定的。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。

**心得**：「审阅用的临时副本」最容易被当成缓存扔进 `cache/` 就不管了，可它既计入配额，又不归任何已有的回收逻辑管。按引用做标记—清除（谁还要它就留、其余都删）比按时间过期更稳：待审的永远不会被误删，已决定的立刻释放。

**参考**：npm/cacache `lib/verify.js` 的 `garbageCollect`（读出所有索引项把内容哈希标为存活，再遍历内容目录删掉未被引用的）和 `cleanTmp`（整体删掉 tmp）。tidebot 用提议表当索引、副本文件名就是哈希，同样的思路；没有照搬代码。

**后续想法**：
- `cache/capability-git`（Git 来源的检查副本）同样计入缓存配额、不在「清理」范围里，值得看一下它是否也会无限增长。
- 备份不含 `capabilities/` 快照目录，换机恢复后已安装扩展的「重新扫描」/ 导出会失败，可评估备份时是否带上。
- 扩展存储页可以单独列出「待审导入」占用，让用户看到缓存里有什么。

### 2026-12-01（续）：扩展的 Git 来源缓存按引用清理，超过 256 MiB 后自动清空重扫（资源浪费 / 不可用）

这是 2026-12-01 08:20 America/Los_Angeles 的优化，接上轮后续想法「`cache/capability-git` 是否也会无限增长」。

- **问题**：扩展的 Git 来源（目录里的 pdf / docx 等、市场、来源搜索、检查更新）都在 `data/cache/capability-git/<cap_…>` 里用裸仓库扫描。每次 `Scan` 都把这次的提交钉在 `refs/tidebot/snapshots/<commit>` 下，**从不删除**：同一个来源每检查一次更新就多留一棵树。安装后版本已有自己的快照（`capabilities/<id>/<version>/src`），这些仓库纯属多余，却算在 1 GiB 缓存配额里，「扩展 → 存储 → 清理」也不认识这个目录。更糟的是 `skillrepo` 给每个仓库设了 256 MiB 上限：一旦超过，之后对这个来源的每次扫描（检查更新、重新安装）都报 `cache_limit`，用户界面里没有任何办法恢复。
- **改法**（不加任何限制，没有新接口、没有迁移；新增 `internal/app/capability_git_cache.go`）：
  - `pruneCapabilityGitCache` 按引用做标记—清除：只用 `json_extract` 读出仍未决定的 Git 提议（`applying`，或 `pending` 且未过期）的 `source.url`，换成缓存键；目录里不在其中、且 15 分钟内没被扫描过（看目录和 `FETCH_HEAD` 的修改时间，覆盖「刚检查完、还没建提议」的空档）的 `cap_<24 位十六进制>` 仓库删掉。`.locks` 和名字不像缓存键的东西不碰。删除走 `skillrepo.RemoveCache`，与 `Scan` / `ReadSnapshot` 用同一把仓库锁，不会删到正在跑的 Git 命令底下。
  - 何时清：Git 来源的提议被确认 / 忽略之后（这个仓库不等 15 分钟）、启动时、点「清理」时（结果并进 `cache_files` / `freed_bytes`）。
  - 所有扩展的 Git 扫描改走 `scanCapabilityGit`：遇到 `cache_limit` 就清空这个仓库再扫一次（仍超就照常报错，不循环）。
  - `readCapabilitySnapshot`：Git 来源读到 `snapshot_missing`（仓库已被清掉）时按钉住的提交重新拉取再读；远端解析到别的提交时报 `source_changed`，调用方照旧比对文件哈希，审阅过的内容不会被悄悄换掉。
- **前后对比**：
  - 改前（`skillrepo` 临时测试，真实 Git，本地仓库连续 10 次提交、每次改一个 2 MB 文件，每次提交后扫描一次）：缓存 1.23 → 2.45 → … → 12.26 MB，线性增长、永不回收；按这个速度约 210 次检查更新后到 256 MiB，此后这个来源每次扫描都失败。
  - 改后：

| | 改前 | 改后 |
|---|---|---|
| 安装 / 忽略后 | 仓库留着，越扫越大 | 立即删除（0 B） |
| 点「清理」 | 不回收 `capability-git` | 回收所有未被引用、15 分钟内没用过的仓库，计入释放字节 |
| 仓库超过 256 MiB | 之后每次扫描都 `cache_limit`，无法恢复 | 自动清空重扫一次 |
| 待确认提议的仓库被清掉后确认 | —— | 按提交重新拉取，哈希照旧校验 |

- **测试**：新增 `capability_git_cache_test.go`：待决定 / 正在安装的仓库保留，已决定、已过期、无人引用的删除，15 分钟内用过的保留但「刚决定」的不等；锁文件和无关目录保留；真实的 pdf 提议在待确认时保留、确认后立即删除；「清理」报告释放字节、启动时清掉；`cache_limit` 清空后重扫成功、仍超只重试一次；`snapshot_missing` 按提交重拉，远端换了提交报 `source_changed`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。

**心得**：「为了预览不失效而钉住提交」本身没错，但钉住的东西要有人负责放开；按「谁还要它」清，比给每个仓库设一个硬上限更可靠——硬上限一碰到就把功能卡死。清理与读取之间难免有竞争时，读取端「缺了就按内容地址重新拿、再比哈希」是最省心的兜底。

**参考**：沿用上轮 npm/cacache `lib/verify.js` 的标记—清除思路（提议表当索引），无新的外部借鉴。

**后续想法**：
- 技能仓库（`data/skill-repositories`）用同一个 `skillrepo`，每次「刷新」也钉一个提交，同样会涨到 256 MiB 后卡死；它有「清除缓存」按钮，但可以像这里一样遇到 `cache_limit` 自动清空重扫，或只保留最近一次扫描和暂存预览引用的提交。
- 备份不含 `capabilities/` 快照目录、扩展存储页单独列出各类缓存占用，仍待做。

### 2026-12-01（续）：技能仓库刷新后只留新提交和打开中的预览，旧快照回收；超过 256 MiB 自动恢复（资源浪费 / 不可用）

这是 2026-12-01 11:50 America/Los_Angeles 的优化，接上轮后续想法「技能仓库同样会涨到 256 MiB 后卡死」。

- **问题**：「技能 → 仓库」每次「刷新」都由 `skillrepo.Scan` 把这次的提交钉在 `refs/tidebot/snapshots/<commit>` 下，从不放开。仓库内容一变，`data/skill-repositories/<id>` 就多留一棵树；但预览只接受最新提交（`in.Commit == repo.Commit`），安装只读打开中的预览钉住的提交，更早的快照没有任何读者。涨到 256 MiB 后之后每次刷新都报 `cache_limit`，只能自己去点「清除缓存」，界面上看不出原因。
- **改法**（不加任何限制，没有新接口、没有迁移）：
  - `skillrepo` 新增 `PruneSnapshots(ctx, id, keep)`（`internal/skillrepo/prune.go`）：在同一把仓库锁里列出快照引用，不在 `keep` 里的用一次 `update-ref --stdin` 删掉，再 `gc --prune=now` 回收只被它们引用的对象（顺带修剪 `shallow`）；没有要删的引用时不跑任何 Git 进程。返回释放的字节。
  - 刷新成功后，`keep` = 新提交 + 这个仓库未过期预览的提交（顺手清掉过期预览）。刷新和预览共用 `lockRepository`，修剪时不会冒出新预览。修剪失败只记日志，刷新照常成功。
  - 刷新遇到 `cache_limit`（旧版本留下的大缓存）：先修剪到打开中预览的提交再扫一次；仍超就清空缓存、丢掉这个仓库的预览（之后安装返回 409，提示重新预览，而不是读到半个快照）、再扫一次；还超就照常报错，不循环。
- **前后对比**（`skillrepo` 临时测试，真实 Git，本地仓库连续 10 次提交、每次换一个 2 MB 文件，每次提交后刷新一次）：

| | 改前 | 改后 |
|---|---|---|
| 10 次刷新后缓存 | 1.23 → 2.45 → … → 12.26 MB，线性增长 | 1.23 → 1.20 MB，稳定在一个快照 |
| 约多少次刷新后卡在 `cache_limit` | ≈ 210 次 | 不会因刷新累积 |
| 每次刷新额外耗时 | —— | 修剪 + gc 平均 88 ms |
| 已超 256 MiB 的旧缓存 | 每次刷新失败，需手动清除 | 下一次刷新自动恢复 |

- **测试**：`internal/skillrepo/prune_test.go`：9 次刷新期间缓存不超过一个快照的 3 倍、只剩 2 个引用；被保留的（模拟打开中的预览）和最新的都能读，丢掉的报 `snapshot_missing`；gc 后保留提交的 2 MB 文件完整、之后还能再扫；无事可做时释放 0；没扫过的仓库不建目录、非法 ID 拒绝。`internal/webui/skill_repository_prune_test.go`：刷新时保留新提交和打开中预览的提交、安装后的预览不再保留；`cache_limit` 先修剪重扫、再清空重扫、清空后旧预览 409、三次都超照常报 `repo_cache_limit`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。

**心得**：「钉住」的正确粒度是「还有谁会读它」：这里读者只有最新提交和打开中的预览，两者都在内存里随手可得，所以修剪不需要任何持久化的引用表。删引用不等于省空间，必须跟一次 `gc --prune=now`，而且要在扫描锁里做，避免和 fetch 抢对象。

**参考**：沿用前两轮的标记—清除思路（npm/cacache `lib/verify.js`），无新的外部借鉴。

**后续想法**：
- 扩展的 Git 来源缓存（`cache/capability-git`）目前在决定后整仓删除，「检查更新」期间同一来源多次扫描仍会在 15 分钟窗口里累积；可以同样在扫描后用 `PruneSnapshots` 只保留待决定提议的提交。
- 备份不含 `capabilities/` 快照目录、扩展存储页单独列出各类缓存占用，仍待做。

### 2026-12-01（续）：备份带上已安装扩展的版本文件，换机恢复后扩展不再全部不可用（BUG，数据丢失 / 不可用）

这是 2026-12-01 15:45 America/Los_Angeles 的优化，接连续几轮后续想法里的「备份不含 `capabilities/` 快照目录」。

- **问题**：扩展每个版本的文件只存在 `data/capabilities/<扩展>/<版本>/`（`capability.lock.json` + `src/`），数据库里只有哈希。每次使用（会话绑定、运行装配、MCP、OAuth、依赖检查、导出）前都会 `Verify` 逐个比对这些文件。但 `CreateBackup` 只打包数据库、配置和（可选）运行产物，恢复后扩展行都在、文件全没了：列表里看得到，用起来每个都报 `lstat …/capabilities/…: no such file or directory`，导出也失败，只能逐个重装。这与 `docs/final-plan.md` §15「备份含全部版本内容」矛盾。
- **改法**（`internal/app/backup_capabilities.go`）：
  - 备份时从 `VACUUM INTO` 出来的数据库快照里读 `capability_versions`，按快照里的版本收文件，写成 `data/capabilities/<扩展>/<版本>/…`。用快照而不是在线库，保证文件和库里的行是同一时刻的；`.stage-*`、`.gc-*`、库里没有的目录、符号链接都不带；快照之后被 GC 删掉的版本跳过，不让整次备份失败。
  - 恢复沿用原有事务式日志（先全部解到日志目录、再逐个替换、失败整体回滚），不加新路径；扩展文件解出时就是只读（0444，与安装时一致），Windows 上只读属性的改名、回滚删除、日志清理都走 Go 自带处理。
  - 总是带上、不新增选项：这些文件是扩展能用的前提，不像运行产物可选。README 中英文同步一句。
- **前后对比**（临时测试：装 5 个扩展、每个约 20 KB，备份→恢复到新目录→逐个 `Verify`）：

| | 改前 | 改后 |
|---|---|---|
| 恢复后能用的扩展 | 0 / 5 | 5 / 5 |
| 备份大小 | 23 138 B | 29 006 B（+5.9 KB，压缩后的扩展文件） |
| 恢复后导出扩展 | 失败 | 成功 |

- **测试**：`internal/app/backup_capabilities_test.go`：两个版本（含 CRLF 文件）都进包且只有这 6 个条目，暂存残留、孤儿目录、符号链接不进包；恢复后两个版本都通过 `Verify`、可导出、文件只读、内容逐字节一致；快照后版本目录被删时备份照常完成；不依赖 mock claude 的一条（三平台都跑）：已有只读快照文件时，坏库触发回滚原文件还原、新文件删掉、日志目录不留；好库恢复后文件只读、内容一致。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。

**心得**：「库里只存哈希、文件放磁盘」的设计，备份必须两边一起带，且要从同一个时刻取：用 `VACUUM INTO` 的快照决定带哪些文件，比再查一次在线库少一个竞态。另外恢复写只读文件不用另开路径，事务日志的改名 / 回滚在三个平台上对只读文件都成立，测试里专门覆盖了 Windows。

**参考**：仓库内 `docs/final-plan.md` §15；无外部借鉴。

**后续想法**：
- 旧备份（不含扩展文件）恢复后扩展仍不可用：可在恢复时检查哪些已安装扩展缺文件，和工作目录提示一样列出来提醒一次，并给「重新安装」入口。
- 恢复到已有安装时，本机有、备份里没有的扩展目录会留成孤儿，可由启动时的 `RecoverStorage` 顺手清掉。
- 扩展存储页单独列出各类缓存占用，仍待做。
- 本轮推送后 CI 的 race 一格偶发失败在 `TestRunUsageSavedMidRun`（与本改动无关）：运行器先写数据库再调 `OnUsage`，测试看到行里 `requests=2` 就立刻读回调记录，`-race` 下回调还没执行完。已改为等回调追上（最多 5 s），`-race -count=5` 本地通过。另：上一轮（5da25b6）两格 macOS 被取消是 15 分钟内没分到 runner（0 个步骤），不是代码问题。

### 2026-12-01（续）：恢复不含扩展文件的旧备份后，点名哪些扩展缺文件，并给「重新安装」入口（BUG，不可用 / 无提示）

这是 2026-12-01 20:05 America/Los_Angeles 的优化，接上一轮后续想法的第一条。

- **问题**：上一轮（69e7d0a）起备份才带扩展的版本文件。之前做的备份（包括每天的自动备份）恢复后，扩展行都在、`data/capabilities/<扩展>/<版本>/` 全没有，每次使用前的 `Verify` 都失败。界面上一切正常：「已安装」卡片看不出区别，换机恢复后的一次性提示只看工作目录（目录都在时直接自动取消）。用户只能在用的时候碰到 `lstat … no such file or directory`，而且不知道「版本与管理 → 检查更新」其实就能从来源重新装回来。
- **改法**（不加任何限制，没有新接口、没有迁移）：
  - `capability.Store.List` 给每行加 `files_missing`：只 `Lstat` 当前版本的 `capability.lock.json`，不做哈希（用前的 `Verify` 照旧逐个比对）。
  - 恢复后的一次性提示（`GET /api/tasks/missing-workspaces`，`restore.missing_workspaces=pending` 时才查）多返回 `capabilities`：缺文件的已安装扩展，带 `refetchable`（来源是 git / registry / curated-remote / curated-binary，与「检查更新」的判断共用 `capabilitySourceRefetchable`）。只有扩展缺文件、目录都在时也会提示；全部装回后自动取消。走应用内对话框：只有扩展时标题改为「有些扩展的文件不在这台电脑上」，两类都有时为「恢复后有几处需要处理」，工作目录部分在前。
  - 「重新安装」= 已有的更新流程（新会话里出审阅卡片，用户确认后才装，旧版本行不动）；对话框行内和「已安装」卡片上各一个按钮，点了不会把提示记为「知道了」。扩展包 / 本地文件夹来源不给按钮，说明「请卸载后重新导入」。卡片上的「文件缺失」标签，说明放 tooltip。
- **前后对比**（`capability_missing_files_test.go`：装 1 个 git 来源、1 个本地扩展，做备份后去掉 `data/capabilities/` 模拟旧备份，恢复到新目录）：

| | 改前 | 改后 |
|---|---|---|
| 「已安装」里标出缺文件的扩展 | 0 / 2 | 2 / 2（`files_missing`） |
| 目录都在时恢复后的提示 | 不出现（自动取消） | 出现，列出 2 个扩展 |
| 装回 git 来源扩展 | 打开「版本与管理」→「检查更新」，无任何指引 | 卡片 / 提示里点一次「重新安装」，确认后 `Verify` 通过、技能可用 |
| `List`（50 个扩展，200 次平均） | 0.26 ms | 0.38 ms（每个扩展多一次 `Lstat`） |

- **测试**：`internal/app/capability_missing_files_test.go`（真实备份→去掉扩展文件→恢复→列表标记、`missing_files` 区分可重新获取、确认前不装、确认后新版本通过校验且技能可用、本地来源仍拒绝 update）；`internal/webui/missing_workspaces_caps_test.go`（未待提示时不查扩展、有缺文件扩展时 pending、装回后自动取消）；`missing_workspaces_ui_test.go` 在 node 里跑对话框：只有扩展 / 混合两种标题、名称转义、只给可重新获取的一行按钮、点「重新安装」关闭对话框但不发「知道了」，中英文案齐全。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。截图：`/workspace/tidebot-shots/restore-missing-extensions-dialog-{zh-CN,en}-1024x655.png`、`extensions-files-missing-zh-CN-1024x655.png`（不入库）。

**心得**：修了「新备份带文件」之后，旧备份这条路仍然是坏的，而且用户手里的大多是旧备份。修数据格式时要顺带想「已经存在的旧数据怎么办」：这里不需要新能力，已有的更新流程就能装回，缺的只是在对的地方告诉用户、把入口放到眼前。存在性检查只用一次 `Lstat`，足够区分「整个没了」，不必在列表里逐个哈希。

**参考**：仓库内 2026-11-22「换机恢复后的工作目录提示」的做法；无外部借鉴。

**后续想法**：
- 恢复到已有安装时，本机有、备份里没有的扩展目录会留成孤儿：`RecoverStorage` 已删掉库里没有的 `capver_*`，但空的 `<扩展>/` 目录仍留着，可顺手清掉。
- 扩展包来源的扩展缺文件时，目前只能卸载再导入；可让「导入扩展包」在同 ID、当前版本缺文件时直接走更新审阅。
- 扩展存储页单独列出各类缓存占用，仍待做。

### 2026-12-01（续）：启动恢复顺手删掉空的孤儿扩展目录（缺少清理）

这是 2026-12-01 23:48 America/Los_Angeles 的优化，接上一轮后续想法的第一条。

- **问题**：`RecoverStorage` 启动时会删掉库里没有的 `capver_*`、`.stage-*` 和已提交的 `.gc-*`，但删完之后 `data/capabilities/<扩展>/` 本身留着。两种情况会持续留下空目录：恢复到已有安装时，本机有、备份里没有的扩展（版本目录被删后只剩空壳）；新扩展第一次安装在发布前失败（例如超出存储配额，`.stage-` 已删，`<扩展>/` 是先建好的）。目录不占空间，但存储占用统计每次都要多走一层，用户打开数据目录也会看到一堆不认识的空文件夹，且永远不会消失。
- **改法**（只在启动恢复里做，不加任何限制）：
  - 处理完一个 `<扩展>/` 里的条目后，只有本轮把里面所有条目都清掉（或本来就是空的）才再读一次目录确认为空，并查 `capability_versions` 里该 ID 没有任何版本，才用 `os.Remove` 删目录。`os.Remove` 不会删非空目录，目录里有任何不认识的东西都保留。
  - 库里还有版本行的空目录（旧备份恢复后文件缺失的扩展）保留，不影响上一轮的「重新安装」。不符合扩展 ID 的目录（如 `.hidden`）不碰。
  - 只在启动时做、不放进运行中的 GC：运行中安装会先建 `<扩展>/` 再建 `.stage-`，此时删目录会让安装失败。删除失败（Windows 上被占用）不算错误，下次启动再试。
- **前后对比**（`recover_empty_dir_test.go` 场景：恢复留下的孤儿扩展、首次安装失败留下的空目录、缺文件但有版本行的扩展、含未知文件的目录、点开头目录；性能为 50 个已安装扩展、200 次平均）：

| | 改前 | 改后 |
|---|---|---|
| 启动后留下的空孤儿 `<扩展>/` | 2 个，永不删除 | 0 |
| 恢复计数 | 1（只有 `capver_orphan`） | 3 |
| 误删（有版本行的空目录 / 含未知文件 / 非 ID 目录） | 0 | 0 |
| `RecoverStorage`（50 个扩展） | 0.82 ms | 0.86 ms（目录非空时不多读一次） |

- **测试**：`internal/capability/recover_empty_dir_test.go`：上述 5 类目录各自删 / 留正确，已安装扩展仍通过 `Verify`，第二次启动恢复计数为 0，被删的 ID 可再次安装并通过校验。`go test ./...`、`go test -race`（恢复相关）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。无界面改动。

**心得**：清理「里面的东西」时容易忘了「装它的容器」。删目录用 `os.Remove` 而不是 `RemoveAll`，再加一次库里没有版本的确认，即使判断有误也只会删一个空目录。另外先用本轮已读到的条目数判断「可能为空」，避免给每个正常扩展多一次读目录。

**参考**：仓库内 `RecoverStorage` / `gcSweepTrash` 已有做法；无外部借鉴。

**后续想法**：
- 扩展包来源的扩展缺文件时，目前只能卸载再导入；可让「导入扩展包」在同 ID、当前版本缺文件时直接走更新审阅。
- 扩展存储页单独列出各类缓存占用，仍待做。
- 卸载后的扩展仍保留当前版本快照（GC 规则保留 current）；可考虑卸载满一定条件后让「清理」能回收，需先确认审计 / 回滚的需求。

### 2026-12-02：已安装扩展的扩展包可重新导入，走更新审阅（BUG / 自相矛盾）；「已安装」页没有旧插件时不再报 TypeError

这是 2026-12-02 03:54 America/Los_Angeles 的优化，接上一轮后续想法的第一条。

- **问题**：
  - 来自扩展包的扩展没有任何更新途径：「更新」回 `manual_update`（代码注释写「需要由用户重新导入」），而重新导入同一 ID 的扩展包回 `409 already_installed`。唯一办法是先解除所有绑定、卸载、再导入，绑定和旧版本都丢了。旧备份恢复后缺文件的扩展包扩展同样只能「卸载后重新导入」。
  - 顺手发现：没有安装旧版 tidebot 插件时 `plugins.list` 返回 `null`，「扩展 → 已安装」底部每次都显示红字 `Cannot read properties of null (reading 'length')`（之前几轮截图里也有，没人注意）。
- **改法**（不加任何限制）：
  - `import`：ID 已安装时，若当前来源是扩展包、或当前版本文件缺失（任何来源），生成**更新提议**（`CreateUpdateProposal`，冻结当前版本为基线，带文件差异），审阅副本照旧放在 `cache/capability-imports/` 并按已有规则回收；确认后新版本生效、绑定不变、旧版本可回滚。仍然拒绝的两种：从 git / 注册表等来源安装且文件都在（`409 already_installed`，请用「检查更新」，不让扩展包悄悄换掉来源）；文件、权限、依赖都与已安装版本相同（`409 same_version`）。
  - 界面：「已安装」卡片上缺文件的扩展包扩展给「重新导入」按钮（打开同一个文件选择框，tooltip 说明在新会话中审阅后生效），文件选择后清空，同一个文件可以再选；上述两种拒绝显示中英文案而不是英文原文。恢复提示和「文件缺失」tooltip 的文案从「卸载后重新导入」改为「重新导入同一个扩展包，绑定不变」。
  - `plugin.Store.List` 空时返回 `[]`；前端 `capLoadLegacyInventory` 也把 `null` 当空列表。
- **前后对比**（`capability_import_update_test.go`）：

| | 改前 | 改后 |
|---|---|---|
| 导入已安装扩展包扩展的新版本 | 409，只能解绑 + 卸载 + 导入 | 更新提议（diff：`SKILL.md` 改动），确认后生效，绑定 1 → 1，旧版本可回滚 |
| 旧备份恢复后缺文件的扩展包扩展 | 卸载后重新导入 | 点「重新导入」选同一个包，确认后 `Verify` 通过、不再列为缺文件 |
| 导入完全相同的扩展包 | 409（英文） | 409 `same_version`（中英文案） |
| git 来源且文件都在 | 409 | 409（不变），文案指向「检查更新」 |
| 无旧插件时「已安装」页红字报错 | 每次都有 | 无 |

- **测试**：`internal/app/capability_import_update_test.go`（扩展包更新：相同包拒绝、改动包生成更新提议、确认前不变、审阅文件为新内容、确认后新版本通过校验、审阅副本回收、绑定保留、可回滚；缺文件修复；git 来源拒绝且不留审阅副本、缺文件时接受）；`internal/plugin/list_empty_test.go`；`internal/webui/capability_reimport_ui_test.go`（按钮与文件框、错误码文案在 node 里跑、`null` 列表不报错、中英文案、tooltip 不再写「卸载」）。改前三个 app 测试都失败于 `capability already installed`，`null` 测试失败于该 TypeError。`go test ./...`、`go test -race`（相关包）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。截图：`/workspace/tidebot-shots/extension-reimport-{zh-CN,en}-1024x655.png`、`extension-reimport-review-{zh-CN,en}-1024x655.png`（不入库）。

**心得**：「请重新导入」这类提示要回头确认那条路真的通；这里注释和提示都指向一个被 409 堵死的入口。更新已有的「冻结基线 + diff 审阅」流程就能覆盖，不必新增接口。截图时也要看完整页面，页面底部的小红字就是一个一直存在的 bug。

**参考**：仓库内 `proposeCapabilityRescan` / `proposeMarketplaceUpdate` 的更新提议做法；无外部借鉴。

**后续想法**：
- 扩展包更新的审阅卡片目前和安装卡片外观相近，可在卡片头部标出「更新：基于当前版本」并默认展开改动文件列表。
- 扩展存储页单独列出各类缓存占用，仍待做。
- 卸载后的扩展仍保留当前版本快照（GC 规则保留 current）；可考虑卸载满一定条件后让「清理」能回收，需先确认审计 / 回滚的需求。
- 其他 RPC 列表（`triggers.list`、`backup.list` 等）也可能在空时返回 `null`，可统一检查一遍。

### 2026-12-02（续）：RPC 列表方法在空时回 `[]`，不再回 `null`（BUG / 接口一致性）

这是 2026-12-02 07:59 America/Los_Angeles 的优化，接上一轮后续想法的最后一条「其他 RPC 列表也可能在空时返回 `null`，统一检查一遍」。

- **问题**：上一轮只修了 `plugins.list`。这轮在空库上把所有已注册的 RPC 读方法用 `{}` 调一遍（先空库、再建一个任务和技能），顶层回 `null` 的还有 5 个：`tasks.list`、`skills.list`、`runs.list`、`skills.proposals`、`amendments.list`（任务没有补充时）。Go 的 nil 切片编码成 `null`，各处 `var out []T` 没有 `append` 就直接返回。WebUI 都写了 `|| []` 所以没出错，但命令行 `agentctl tasks ls` / `skills ls` / `amend list` 在新装机上打印 `null`，脚本里 `jq '.[]'`、`map(.ID)` 直接报 `Cannot iterate over null`，第一个任务建好后才变成数组。
- **改法**：不逐个改返回值（以后新加的方法还会再犯），而是在出口统一处理：新增 `ipc.EmptyList`，nil 切片换成同类型的空切片，IPC `dispatch` 和 WebUI 的 `/api/rpc/<method>`（`App.CallExt`）在编码前都过一遍。只管顶层；`[]byte` / `json.RawMessage`（nil 会从 `null` 变成 `""`）、nil map、无类型 `nil`（`skills.rollback` 等写操作）保持原样。另给 `ipc.Server` 加 `Methods()`，让测试能列出所有已注册方法。
- **前后对比**：

| | 改前 | 改后 |
|---|---|---|
| 空库上顶层回 `null` 的 RPC 列表方法 | 5 个 | 0 个 |
| 新装机 `agentctl tasks ls` | `null`，`jq 'map(.ID)'` 报错 | `[]`，`jq` 得 `[]` |
| 新装机 `agentctl skills ls` | `null`，同上报错 | `[]` |
| WebUI | 无变化（前端都有 `\|\| []`） | 无变化 |

- **测试**：`internal/ipc/emptylist_test.go`（nil 切片 / 结构体切片 → `[]`；无类型 nil、nil `[]byte`、nil `RawMessage`、nil map 不变；只管顶层；`dispatch` 端到端；`Methods()` 排序）；`internal/app/rpc_empty_lists_test.go`（真 unix socket：空库上 `tasks.list`、`skills.list`、`runs.list`、`skills.proposals`，建任务后 `amendments.list`、`runs.list(task_id)` 都是 `[]`；再扫一遍所有已注册的 `*.list` / `*.proposals` 方法和 `extRPC` 里的同类方法都不回 `null`，以后新加的也覆盖）。去掉两处 `EmptyList` 调用后两个测试都失败。另用临时 agentd + agentctl 实跑新旧两版对照（结果见上表）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。

**心得**：「空列表」这种问题逐个修只会一直漏，在序列化出口统一处理加一个扫描所有已注册方法的测试，比逐个补 `make([]T, 0)` 可靠。用户界面防御得好（`|| []`）反而把接口问题藏起来了，只有命令行和脚本用户会碰到。

**后续想法**：
- 嵌套字段仍可能是 `null`（如 `plugins.catalog[].triggers`、`/api/providers` 预设的 `extra_env`、`update.status.attempts`），前端都有防御；若以后对外承诺 JSON 形状，可考虑 `encoding/json/v2`（nil 切片默认编码为 `[]`）整体切换。
- `optimize.Proposals` 扫描时忽略了 `rows.Scan` 错误也没查 `rows.Err()`，可顺手补上。
- WebUI 的 REST `writeJSON` 目前没有顶层 `null` 列表（本轮扫描了 38 个 GET 路由），暂不加同样处理。

### 2026-12-02（续二）：技能金丝雀对比只算本次金丝雀自己的运行（BUG：误撤回好提议）

这是 2026-12-02 11:55 America/Los_Angeles 的优化。CI（main）为绿；沿上一轮后续想法查 `optimize` 里忽略 `rows.Scan` 错误的地方时发现更严重的问题。

- **问题**：`optimize.Compare` 两边都按「提议创建以来」`created_at >= proposal.created_at` 统计，候选一侧也不按版本过滤。于是：
  - 两个提议 A、B 同时待采用，先灰度 B、B 连败两次被自动撤回，再灰度 A：A 一次都没跑，对比面板已经是候选 2 次、成功率 0%（全是 B 的失败）；A 第一次**成功**运行后，`shouldWithdraw` 看到「失败率比当前高 20 个点以上」，把 A 自动撤回。撤回的内容之后再被提出会因 `not_previously_rejected` 直接拒绝——好提议被永久误杀。
  - 提议等了一段时间才开始灰度时，灰度开始之前的生产运行也算进「当前版本」一侧；「金丝雀完成」事件也可能在候选只跑了 1 次时就发出（把别的版本的次数算进 `Runs`）。
- **改法**：
  - 迁移 `053`：`skill_proposals.canary_started_at`。`StartCanary` 在同一事务里写入（已在灰度中再次开始保留原值）；迁移时正在灰度的提议取 `canary` 指针的时间（整秒补成 9 位定宽，和 `canary_runs` 可按文本比较），指针缺失或早于提议则取 `created_at`。
  - `Compare` 从 `canary_started_at` 起算（空则退回 `created_at`），候选一侧只算候选版本、当前一侧只算现在的当前版本。`Proposal` JSON 多一个 `canary_started_at`（omitempty）。
  - 顺手：`Proposals` 不再吞 `rows.Scan` 错误并检查 `rows.Err()`；`shouldWithdraw` / `Compare` 扫描失败的行跳过而不是当成一次失败（之前 `ok` 留 0 会被算作失败，可能凑成「连续两次失败」）。
- **前后对比**（`canary_window_test.go`，上述 A/B 场景）：

| | 改前 | 改后 |
|---|---|---|
| A 刚开始灰度时对比面板 | 候选 2 次（B 的）、当前 2 次（灰度前的） | 0 / 0 |
| A 第一次成功运行后 | 被自动撤回（`canary_withdrawn`），内容以后被拒 | 继续灰度，候选 1 次 100% |
| 「金丝雀完成」 | 可能在 A 跑 1 次时发出 | A 自己跑满设定的 3 次才发出 |

- **测试**：`internal/optimize/canary_window_test.go`（A/B 场景；再次 `StartCanary` 不改起点）；`internal/db/skill_proposal_canary_start_test.go`（迁移回填：指针时间补位、无指针 / 指针早于提议取 `created_at`、待定提议留空）。改前 A/B 测试失败于「候选 2、当前 2」，放过该断言后失败于 A 被撤回。`go test ./...`、`go test -race -count=3 ./internal/optimize/`、`go vet ./...`（含 GOOS=windows/darwin 对改动包）、`gofmt -l` 通过。无界面改动。

**心得**：按时间窗口统计的指标，窗口起点要用「这件事真正开始的时间」并按主体过滤；用一个相邻但不同的时间（提议创建）当起点，在单一提议的测试里永远是对的，多个提议交替时才出错。指标还驱动自动动作（撤回 + 以后拒绝同内容）时，这种偏差就成了不可逆的误判。

**参考**：仓库内 `shouldWithdraw` 的「连续两次失败」查询本来就按 `version_id` 过滤，`Compare` 照着补齐；无外部借鉴。

**后续想法**：
- 金丝雀对比面板可在 tooltip 里显示「自 <开始时间> 起」，让用户知道统计窗口。
- `version` 包的时间仍是整秒 RFC3339，和 optimize 的 9 位定宽混用；以后若要按指针时间比较，最好统一成定宽。
- 自动撤回目前只看最近两次 / 失败率差，样本很少（3 次）时波动大，可考虑在 tooltip 中提示「样本少」或让撤回门槛随样本量变化（opt-in）。

### 2026-12-02（续三）：备份列表跟着备份文件夹走：恢复后新备份不再成为「看不见、删不掉」的孤儿，已删的备份不再列着（BUG，资源浪费 / 状态不一致）

这是 2026-12-02 15:48 America/Los_Angeles 的优化。上一轮（39180f3）后续想法都是小的界面提示；本轮查备份相关代码里忽略 `rows.Scan` 错误的地方时，发现备份记录和备份文件夹会在恢复后分家。

- **问题**：`backups` 表随数据库一起进备份、一起被恢复。恢复时数据库回到备份那一刻，`<home>/backups/` 不动，于是：
  - 备份之后做的备份（每天的自动备份、手动备份）文件都在、记录没了：「数据与备份」列表看不到，`pruneAutoBackups` 也只按记录删，这些文件永远不会被清理，存储条却一直把它们算进「备份」。
  - 备份之后被修剪 / 手动删掉的备份，记录又回来了：列表照常显示、看不出文件已不在；自动备份的这类「幽灵」记录还占着 7 个名额，真正的文件反而被少留。换机恢复时，所有恢复回来的记录都指向旧电脑上的文件。
  - 另外：`pruneAutoBackups` 删文件失败（Windows 上被占用）也照删记录，文件从此没人管；同一秒内的多个自动备份按 `created_at` 排序时先后不定，可能留旧删新；中断的备份留下的 `.agentbak.part` 永不删除。
- **改法**（不加任何限制，无迁移、无新接口）：
  - 新增 `reconcileBackups`，启动时（守护进程独占实例、不会有备份在写）跑一次，以备份文件夹为准：
    - 文件夹里符合 `tidebot-(auto|manual)-日期-时间-bak_….agentbak` 命名、能读出 `manifest.json` 且格式正确、却没有记录的文件补回记录（类型取自文件名，时间取自清单，大小取自文件）；补回了自动备份就按原规则修剪一次。
    - 自动备份、或放在备份文件夹里的手动备份，文件确实不存在（`ErrNotExist`）就删记录；用 `--out` 存到别处的手动备份（如移动硬盘）不删记录。
    - 删掉符合命名的 `.agentbak.part`。不符合命名的文件、坏 zip 一律不碰。
  - `pruneAutoBackups`：按 `created_at DESC, id DESC` 排序（id 以毫秒时间开头）；文件删不掉（非 `ErrNotExist`）时保留记录，下次再试；跳过扫描出错的行并检查 `rows.Err()`。
  - `ListBackups`：扫描出错直接返回错误；文件不在时加 `missing: true`。WebUI 列表在类型后显示「文件不在 / File missing」标签，说明放 tooltip。
- **前后对比**（`TestReconcileBackupsAfterRestore` 的场景：自动备份 a0 → 存到移动硬盘的手动备份 → 手动备份 b0 → 删 a0、拔硬盘 → 再 3 个自动备份 → 留一个 `.part` → 用 b0 恢复到同一个 home）：

| | 改前 | 改后 |
|---|---|---|
| 列表条目 | 2（a0、移动硬盘，都已不在、看不出来） | 5（3 个新自动备份、b0、移动硬盘标「文件不在」） |
| 磁盘上没有记录、永不修剪的备份 | 4 | 0 |
| 占着自动备份名额的幽灵记录 | 1 | 0 |
| 残留 `.part` | 1（4 KB，永久） | 0 |

  演示实例里删掉一个备份文件后重启，3 条记录 → 2 条。

- **测试**：`internal/app/backup_reconcile_test.go`：上面的恢复场景（先断言恢复后、未对账时的旧行为，再对账：补回 4、忘掉 1、删 `.part` 1、无关文件和坏 zip 不动、b0 类型为手动；第二次对账无改动）；补回的自动备份重新计入 7 个名额、删最旧的 2 个、最新的排第一；`inDir` 不把 `backups-old/` 当成里面。`internal/webui/backup_missing_ui_test.go`：标签转义、tooltip、中英文案。`go test ./...`（47 个包）、`go test -race -count=2`（相关测试）、`go vet ./...`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/backup-missing-zh.png`（1024×655，石墨主题，悬停「文件不在」）。

**心得**：会被「整库恢复」覆盖的表，如果描述的是库外的文件，就不能把表当真相：恢复把表倒回过去，文件却活在现在。启动时以文件为准对一次账，比在每个写入点打补丁可靠。对账时要分清「我们自己的文件夹」和「用户指定的位置」，后者文件不在不代表没了，只能标出来。

**参考**：restic `internal/repository/repair_index.go`（磁盘上有、索引里没有的 pack 读头部补进索引；索引里有、磁盘上没有的忘掉）。只借鉴「以存储为准重建索引」的思路，未用其代码。

**后续想法**：
- 备份列表可以给备份文件夹里的备份加「删除」（应用内确认框），目前只能自动修剪或手动去文件夹删。
- 存储条的「备份」目前把文件夹里所有普通文件都算上（包括 `.part` 和不认识的文件），可只算被列出的备份，其余归到「其他」。
- 恢复时可在提示里说明「已找回 N 个恢复后才做的备份」。

### 2026-12-02（续四）：「数据与备份」里可以删除备份（应用内确认框）；RPC 的带码错误保留状态码

这是 2026-12-02 19:48 America/Los_Angeles 的优化，接上一轮后续想法「备份列表给备份文件夹里的备份加删除」。CI（main）为绿，备份相关近几轮都是对账 / 修剪，没有删除入口。

- **问题**：WebUI 只能「立即备份」，删不掉任何一个备份：手动备份只增不减（自动备份才按 7 个修剪），想腾空间只能自己去 `<home>/backups/` 删文件（服务端 / 浏览器 WebUI 用户往往碰不到那台机器的文件夹）；「文件不在」的记录（存到移动硬盘上的手动备份）也没法从列表里拿掉。另外 `/api/rpc/` 把所有错误都回成 400 加英文原文，页面分不清「已在别处删了」和「文件被占用」。
- **改法**（不加任何限制，无迁移）：
  - 新增 `App.DeleteBackup` 和 RPC `backups.delete {id}`：只有**直接放在备份文件夹里、文件名符合 tidebot 命名、是普通文件**的归档才删文件（先删文件、成功后才删记录；删不掉时保留记录，回 409 `remove_failed`；没删记录前文件不会被下次启动的对账补回来）。存到别处的备份（`agentctl backup create --out`）、已经不在的文件、名字对但其实是文件夹 / 在子文件夹里的，一律**只删记录、文件不动**。不存在的 id 回 404 `not_found`，空 id 400。
  - `ListBackups` 多一个 `in_folder: true`（删它会删文件），界面据此区分「删除备份」（垃圾桶、红色确认按钮）和「从列表移除」（×、普通按钮）。
  - 设置 › 数据与备份：每行右侧一个图标按钮（悬停 / 聚焦出现，触屏常显），点开应用内确认框（`confirmDialog`，不用原生对话框），正文写明时间、大小、会不会动文件；删的是列表里最后一个还在的备份时多一句提醒。成功后提示并原地刷新列表和上面的存储条；`not_found` 提示「可能在别处删除了」并清缓存重载；`remove_failed` 提示文件可能被占用、记录保留。备份表格顺手从没有样式的 `tbl` 换成 `table compact`（之前列宽挤在左边）。
  - `handleExt`：RPC 返回的 `CapabilityError` 若是 4xx（401 除外）就保留状态码和 `code`；5xx、401 和普通错误仍回 400，不会被当成服务端故障或要求重新登录。
- **前后对比**（演示实例，3 个手动 + 1 个自动备份）：

| | 改前 | 改后 |
|---|---|---|
| WebUI 删除一个备份 | 做不到 | 2 次点击（按钮 → 确认），列表 4 → 3、文件夹少一个文件、存储条同步 |
| 存到别处 / 文件不在的记录 | 永远留在列表 | 「从列表移除」，文件不动 |
| `backups.delete` 已删 id / 文件被占用 | — | 404 `not_found` / 409 `remove_failed`，中英文案 |
| 其它 RPC 的 `CapabilityError` | 一律 400 | 保留 4xx 状态码和 code |

- **测试**：`internal/app/backup_delete_test.go`（文件夹内删文件 + 记录且对账不补回；`--out` 只删记录文件还在；已不在的只删记录；文件夹形式 / 子文件夹里的同名文件不动；目录只读时 409 且保留记录，恢复权限后重试成功（Windows / root 跳过）；404 / 400 码；`in_folder` 标记）。`internal/webui/rpc_coded_error_test.go`（404 / 包装后的 409 保留，502 / 401 / 普通错误仍 400——改前 404、409 两例失败；界面接线：应用内确认框、不调 `window.confirm`、两种错误码处理、刷新存储条、12 个中英文案非空且正文带时间和大小）。`go test ./...`（47 个包）、`go test -race -count=2`（相关测试）、`go vet ./...`（含 GOOS=windows/darwin 对改动包）、`gofmt -l`、`check-i18n.py` 通过；演示实例里中英文各删一次，无页面错误。
- **截图**：`/workspace/tidebot-shots/backup-delete-confirm-zh-CN-1024x655.png`（确认框）、`backup-delete-after-zh-CN-1024x655.png`（删后列表 + 悬停提示），英文同名 `-en-`。

**心得**：删除入口要先想清楚「谁的文件」：tidebot 自己写进自己文件夹、名字能认出来的才删；用户指定位置的文件即使记录是我们写的，也只能忘掉记录。顺序上先删文件再删记录，和启动对账「文件夹为准」的规则一致，任何一步失败都不会留下孤儿。

**参考**：仓库内 `pruneAutoBackups`（删不掉文件就保留记录）和上一轮的 `reconcileBackups`；无外部借鉴。

**后续想法**：
- 备份列表只显示最近 10 个，超过时可加「显示全部」。
- 存储条的「备份」仍把文件夹里所有普通文件算上（包括不认识的文件），可只算列出的备份。
- `agentctl backup` 可加 `delete <id>`，复用 `backup.delete` 同一个实现。
- 其它走 `/api/rpc/` 的扩展方法现在能拿到 4xx 码，前端可逐步按 `code` 显示中英文案。

### 2026-12-02（续四）：`agentctl backup ls|create|delete`（命令行补上备份管理）

这是 2026-12-02 22:00 Pacific/Honolulu 的优化。CI（main）为绿；沿上一轮后续想法「`agentctl backup` 可加 `delete <id>`」核对时发现 agentctl 根本没有 `backup` 子命令——代码注释和备份说明里写的 `agentctl backup create --out` 并不存在，服务器 / Docker 用户只能 `agentctl call backup.create '{…}'` 手写 JSON。

- **问题**：
  1. 命令行没法列出、新建或删除备份；用 `call` 时口令只能写在 argv 的 JSON 里（进 shell 历史 / `ps`）。
  2. `backup.create` 的 `out` 是相对路径时按 **agentd 的工作目录**解析，并把相对路径原样记进 `backups` 表：文件写到了用户没想到的地方，之后「文件不在」判断和删除都对不上。
  3. 用法文本里 `agentctl update check|apply` 被拼在 IPC 路径 / 语言说明之后。
- **改法**：
  - 新增 `cmd/agentctl/backup.go`：`agentctl backup [ls [--json]]`（表格：ID / 类型 / 时间 / 大小 / 路径 / 位置——备份文件夹、别处、文件不在；`--json` 空时为 `[]`）、`create [--out 文件] [--include-artifacts] [--with-secrets [--passphrase-env 变量]]`（`--out` 在命令行这边转成绝对路径；只有显式 `--with-secrets` 才带密钥，口令只从环境变量读，默认 `TIDEBOT_BACKUP_PASSPHRASE`，与 `agentd restore` 一致，为空则不发请求直接报错）、`delete <id>` / `--id`（复用 `backups.delete`，按应答说明「连文件删除 / 只从列表移除、文件留在原处 / 文件本来就不在」）。全部走已有 RPC，规则与「设置 › 数据与备份」完全相同；不加任何限制。
  - `CreateBackup` 拒绝相对 `out`（400 `invalid_out`），不写文件、不记行。
  - 中英用法文本加上 `backup` 一行，`update` 挪回命令列表；README 中英命令行示例补备份三条。
  - 位置列放在最后：`tabwriter` 按 rune 计宽，中文单元格放中间会把后面各列挤歪（实跑 zh-CN 时发现）。
- **前后对比**（临时 agentd + agentctl 实跑，中英文各一遍）：

| | 改前 | 改后 |
|---|---|---|
| `agentctl backup ls` | `unknown command`（打印用法，退出 2） | 表格，标出备份文件夹 / 别处 / 文件不在 |
| 删除备份 | 只能在 WebUI | `agentctl backup delete <id>`，文件夹内连文件删，别处只删记录 |
| 带密钥备份 | `call backup.create '{"passphrase":"…"}'`（口令在 argv） | `--with-secrets`，口令只从环境变量读 |
| `out` 为相对路径 | 写到 agentd 工作目录，库里记相对路径 | CLI 转绝对路径；直接 RPC 传相对路径回 400，不写文件 |

- **测试**：`cmd/agentctl/backup_test.go`（假 IPC：裸 `backup` 即列表、大小格式、三种位置且位于最后一列、空列表提示、`--json` 遇 `null` 输出 `[]`；`create` 不带参数不传 out / 口令、`--out` 转绝对路径、`--include-artifacts`、`--with-secrets` 无口令不发请求且点名变量、`--passphrase-env`、只有环境变量不加 `--with-secrets` 不带密钥；`delete` 三种应答文案、`rm --id`、缺 id 不发请求、守护进程错误透出、未知子命令；中英用法都有 backup 且 update 在说明之前）。`internal/app/backup_cli_rpc_test.go`（真 unix socket：三个方法已注册，create（别处 / 文件夹）→ list 字段 → delete 别处保留文件、文件夹内删除文件、未知 id 报错；相对 `out` 回 400 `invalid_out` 且工作目录无文件、无行——去掉修复后失败）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过。
- **截图**：纯命令行改动，无 UI 截图。

**心得**：文档 / 注释里引用的命令要能跑；这次是在写上一轮注释时顺手编了一个不存在的 `agentctl backup create --out`。CLI 传路径给常驻进程时，一律在 CLI 这边 `filepath.Abs`，服务端再拒绝相对路径兜底，两端都不信任对方的工作目录。

**参考**：仓库内 `agentd restore` 的「口令只从环境变量读」做法；子命令形状参考 restic 的 `snapshots` / `backup` / `forget`（restic/restic `cmd/restic/cmd_snapshots.go`、`cmd_forget.go`：列表默认表格、`--json` 给脚本、口令走 `RESTIC_PASSWORD` 环境变量而非参数；只借思路，不抄代码）。

**后续想法**：
- 同一个 `--out` 路径做两次备份会覆盖文件并留下两行指向同一文件，可在 `CreateBackup` 里对已存在的 `out` 拒绝（或加 `--force`），或覆盖时删掉旧行。
- `backup ls` 的时间是 UTC（RFC3339），可加本地时间显示；中文列名仍是英文表头，与 `tasks ls` / `runs` 一致，暂不改。
- `agentctl backup restore` 可以作为 `agentd restore` 的别名提示（恢复必须在 agentd 停止时进行，不能走 IPC）。

## 2026-12-02：流程设计页按 1440×900 重排；桌面窗口有最小尺寸并记住位置

- **问题**：流程设计页在 1440×900 下画布只有 859×510，首屏只露出 440 px；默认 85% 缩放看不全 8 个节点的图，「工作目录 / 权限 / 并行 / 时长 / 预算 / 描述」全部摊在画布上方，步骤设置一直延伸到首屏以下（设计区底边 1197 px）。1024×655 下首屏画布只剩 144 px（英文 123 px）。桌面窗口没有最小尺寸，每次启动都回到默认大小、居中。
- **改法（流程设计）**：
  - 设计区高度 = 视口剩余高度（`wfFillHeight`，宽于 900 px 时生效，窗口 / 面板变化用 rAF 节流的 resize + ResizeObserver 跟随），画布 `flex: 1` 填满；900 px 以下仍是上下堆叠。
  - 首屏只留「名称」一行；目录、权限、并行、时长、预算、描述收进「工作流设置」（原生 `<details>`），摘要显示「只读 · /路径」或「无工作目录」，目录不可用时摘要旁显示提示；展开后是浮在画布上方的面板，不再把画布挤到窗口外，点页面别处收起。技能库改成单行横向滚动（最高 56 px），说明挪进标题旁的提示。
  - 「适应画布」按画布可见区域计算缩放，下限 10%（原来最小 50%）；去掉 1000×600 的最小场景，场景按节点外接框计算；首次打开时若适应比例 ≥ 45% 就直接适应，否则用 50%（字还能读），再点「适应画布」看全貌。缩放下拉第一项是「适应 N%」。自动排列 / 载入示例后重新适应。
  - 步骤设置可以收起（标题栏按钮；工具栏「步骤设置」按钮再打开；双击节点也会打开），状态存 `localStorage`（`tb_wf_inspector`），收起后画布占满整行并重新适应。
  - 节点标题超过 22 个半角宽、ID 超过 30 个时截断加「…」，完整「名称 · ID」放在节点提示里；步骤设置里前置步骤名、技能库按钮同样省略号 + 提示。
  - 8 px 栅格：设置条 8/16 内边距，栏间距 8/12。
- **前后对比**（临时 agentd + 同一个 8 节点工作流，headless Chrome，graphite，zh-CN；en、tide、midnight 数字相同）：

| 视口 | 指标 | 改前 | 改后 |
|---|---|---|---|
| 1440×900 | 画布框 | 859×510（33.8%） | 863×563（37.5%） |
| | 首屏可见画布 | 440 px | 563 px（全部） |
| | 8 节点整图 | 默认 85% 看不全 | 默认「适应 54%」整图可见，无滚动条 |
| | 设计区 / 步骤设置 | 底边 1197，超出首屏 | 底边 884，步骤设置 280 宽完整可见 |
| | 收起步骤设置 | — | 1155×563，适应 72% |
| 1280×820 | 画布框 / 首屏可见 | 727×430 / 307 px | 731×483 / 483 px |
| | 8 节点整图 | 看不全 | 默认「适应 46%」整图可见 |
| | 收起步骤设置 | — | 1023×483，适应 64% |
| 1024×655 | 画布框 / 首屏可见 | 481×300 / 144 px（en 123） | 485×294 / 294 px |
| | 8 节点整图 | 50% 仍要滚动 | 默认 50%；「适应 30%」整图可见；收起步骤设置 777×330、适应 49% |
| 20 节点大图 | 适应后 | 最小 50%，看不全 | 1440：22%、1280：18%、1024：12% 整图可见 |

  页面本身仍会纵向滚动，但只是为了看设计区下方的「运行记录」卡片；设计区自身完整落在视口内。工作流设置展开时画布尺寸不变（浮层）。切进编辑器 CLS = 0，首帧即为最终缩放，无二次跳动。
- **改法（桌面窗口，`cmd/tidebot-desktop`）**：
  - 最小尺寸 1024×655；工作区更小的屏幕上放宽到工作区大小。
  - 窗口大小、位置、是否最大化写入 `<数据目录>/desktop-window.json`（临时文件 + fsync + rename 原子写；文件损坏 / 版本不对 / 尺寸为 0 / 超大都忽略）。移动、缩放、最大化、还原后 500 ms 防抖保存；关窗（隐藏到托盘）和退出时立即保存。最小化、全屏不记录；最大化时只记标志，保留之前的普通尺寸。
  - 启动时先校验：窗口面积至少一半落在现有显示器的工作区内、且标题栏有一段可见（拔掉的副屏、负坐标的左侧屏都能正确判断），尺寸夹在最小值与工作区之间，位置平移进工作区；否则按原来的默认尺寸居中。最大化状态在第一次显示窗口时恢复（隐藏窗口上调用 Maximise 在 Windows 会直接把窗口显示出来）。
  - 坐标一律用 Wails 的逻辑像素（DIP）。
- **测试**：`window_state_test.go`（最小尺寸放宽、主屏 / 左侧负坐标屏 / 屏幕被拔掉 / 大半在屏外 / 标题栏在屏外 / 平移进屏 / 放大到最小值 / 缩到工作区 / 无屏幕 / 空尺寸；文件往返、无残留临时文件、损坏 / 版本 / 零尺寸 / 超大 / 非 JSON 忽略；防抖保存且最大化保留普通尺寸；窗口销毁后不写；`placeInitialWindow`），`-race -count=5` 通过。WebUI：`workflow_narrow_layout_test.go` 换成新布局规则，`workflow_canvas_test.go` 覆盖长名称截断 + 提示，`testdata/responsive-workspaces.cjs` 补上缺的 helper 并新增「适应后整图可见」「收起步骤设置后画布变宽、可再打开」检查（流程设计部分 6 个尺寸 × 中英全部通过；390 px 聊天页的 document overflow 是改前就有的）。`flicker-check.py` 0 闪烁、`tip-check.py` 0 截断提示。
- **截图**：`/workspace/tidebot-shots/workflow-designer-after-{1440x900,1280x820,1024x655}-{zh,en}[-large][-fit].png`，`-zh-insp-off`、`-zh-options`、`-zh-inspect`，`1440x900-zh-tide` / `-zh-midnight`。

**心得**：画布「适应」必须按真正可见的那块区域算，场景再套一个最小尺寸就等于把缩放下限写死。首屏空间紧时，低频设置收成一行摘要比缩小字号有效得多；展开后用浮层，避免一点开就把主区域推出窗口。窗口记忆最容易错的是「屏幕已经不在了」和「最大化时的尺寸」，两者都要单独处理。

**参考**：React Flow `fitView`（按容器尺寸算缩放，带 `minZoom`）、VS Code `windowsStateHandler` 的「窗口是否仍在某个显示器上」校验思路（只借思路，不抄代码）。

**后续想法**：
- 运行记录可以放进设计区旁的标签页，让页面完全不需要纵向滚动。
- Wayland 下合成器可能忽略应用设置的位置，只能恢复大小；可在 Linux 上检测 Wayland 时跳过位置。
- 每个工作流可以记住自己的缩放 / 滚动位置。

## 2026-12-03：备份从不覆盖已有文件；`backup create` 拒绝不认识的参数，设置页提示改对

- **问题**（严重：数据丢失 / 静默不带密钥）：
  - `backup.create`（`agentctl backup create --out`、`call backup.create`）最后一步 `os.Rename(part, out)`，`out` 上已有的任何文件被直接替换。实测改前：`--out notes.txt` 把用户的 notes.txt 换成了 zip、退出 0；同一路径再做一次，列表里出现 2 行指向同一个文件，删其中一行就把另一份备份的文件也删了。
  - 设置 › 数据与备份提示「要连密钥一起备份：`agentctl backup create --passphrase`」，但没有这个参数；`create` 对不认识的参数一律忽略，于是照做的用户得到一份**不含密钥**的备份、退出 0，什么也没提示。
  - `packs.export` 的 `out` 是相对路径时写到 agentd 的工作目录；用 `os.WriteFile` 直接截断重写，中途失败会留下半个 zip。
- **改法**：
  - `CreateBackup`：`out` 上已有东西（文件、目录、链接）直接回 409 `out_exists`，不做快照；最后一步改为 `publishNoReplace`——先 `os.Link`（在所有平台上都是原子的「不存在才创建」，Windows NTFS 同样返回 `ErrExist`），没有硬链接的文件系统（FAT / exFAT U 盘、部分网络盘）退回「检查后 rename」。归档写完先 `fsync` 再发布。成功后删掉同一路径上「文件不在」的旧行，一个文件只对应一行。
  - `agentctl backup create`：只认 `--out`、`--include-artifacts`、`--with-secrets`、`--passphrase-env`，其余参数报错且不发请求；`--passphrase` / `--password` 单独提示用 `--with-secrets` + 环境变量（口令不进 shell 历史）；`--out` 已存在时在本地先给出中英文提示。
  - 设置页提示改成「把口令放进环境变量 TIDEBOT_BACKUP_PASSPHRASE 后运行 `agentctl backup create --with-secrets`」（中英）。
  - `ExportPack`：拒绝相对 `out`（400 `invalid_out`）；仍允许重新导出覆盖同名包（既有测试约定的行为），但改为 `.part` + `fsync` + rename 原子替换。
- **前后对比**（临时 agentd，同样命令）：

| 操作 | 改前 | 改后 |
|---|---|---|
| `backup create --out notes.txt`（已存在） | notes.txt 被换成 zip，退出 0 | 「notes.txt 已存在，请换一个 --out」，退出 1，文件不变 |
| 同一 `--out` 做两次 | 2 行指向同一文件 | 第二次 409，1 行 |
| `call backup.create` 指向已有文件 | 覆盖 | 409 `out_exists`，文件不变 |
| 文件被删后同一路径再备份 | 旧行「文件不在」+ 新行 | 只剩新行 |
| `backup create --passphrase` | 不含密钥的备份，退出 0 | 报错指向 `--with-secrets`，不发请求 |

- **测试**：`internal/app/backup_noclobber_test.go`（已有文件 / 目录 → 409 且内容不变、无 `.part`；同路径第二次 409 且只有 1 行；文件不在的旧行被替换；`publishNoReplace` 目标已存在时不替换、成功后临时文件消失；`ExportPack` 相对路径 400 且工作目录无文件、`writeReplace` 原子替换无残留）。`cmd/agentctl/backup_test.go`（`--passphrase` / `--passphrase=` / `--password` / 拼错的 `--with-secret` / `--include-artifacts=false` / 多余位置参数都报错且不调用；四个已知参数两种写法照常；`--out` 已存在中文提示含路径且不调用）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过，`build-webui.py` 产物已更新。
- **截图**：`/workspace/tidebot-shots/backup-secrets-hint-{zh-CN-graphite,zh-CN-tide,zh-CN-midnight,en-graphite}-1024x655.png`（1024×655 下该行 577 px 宽、无横向溢出）。

**心得**：接受调用方路径的写文件接口，默认语义应是「不存在才创建」，覆盖要显式要求；「检查后 rename」有竞态，硬链接是标准库里唯一跨平台的原子不覆盖发布方式。CLI 静默忽略未知参数在安全相关的开关上尤其危险——用户以为加了密钥，其实没有；UI 里引用的命令也要有测试兜底。

**参考**：restic `internal/backend/local/local.go` 写文件时先写临时文件、`fsync` 后再改名的做法；Go 社区 `google/renameio` 的「临时文件 + rename」原子替换思路（只借思路，不抄代码）。

**后续想法**：
- 其它接受 `out` 的接口（运行补丁下载、任务导出）可以统一用 `publishNoReplace` / `writeReplace`。
- agentctl 其它子命令同样静默忽略未知参数，可抽出一个小的参数白名单检查逐个接上。
- 设置页的环境变量名可以单独渲染成 `<code>`，并按平台给出 `export` / `$env:` 写法（放进 tooltip）。

## 2026-12-03（续）：`agentctl` 各子命令拒绝不认识的参数；`auth set-password` 不再要求把密码写进命令行

- **问题**（安全 / 静默做错事 / 自相矛盾）：
  - 登录页和设置页都提示「运行 `agentctl auth set-password`」，但照做只会得到「缺少 --password」；唯一的方式是 `--password 明文`，README 也这样教。密码因此进 shell 历史，执行期间本机其他用户用 `ps` 能看到。
  - 除上一轮修好的 `backup create` 外，所有子命令都静默忽略不认识的参数：`runs --taks X` 列出全部运行、退出 0；`tasks create --max-usd 1` 建出没有上限的任务、退出 0；`spend set-budget --max-usd 5usd` 被 `Sscanf` 读成 5，`abc` 读成 0。
  - `agentctl spend --day D`、`agentctl backup --json` 把参数当成子命令名，直接报用法错误；`--help` 要先连上 agentd 才打印用法（agentd 没开时只看到连接失败）。
  - `tasks` 的 switch 里残留一份 `spend` / `webui` / `auth` 的重复分支（`tasks auth set-password` 之类，永远走不到正确的参数），属于死代码。
  - `agentctl runs` 的 PROVIDER 列打印 `map[String:kimi-coding Valid:true]`（sql.NullString 原样输出）。
- **改法**：
  - `cmd/agentctl/flags.go`：每个子命令一张参数表（取值参数 / 开关 / 数字 / 整数 / 允许的位置参数个数），在连接 agentd **之前**检查；不认识的参数、多余的位置参数、缺值、非法数字（负数、NaN、Inf、`5usd`、`1.5` 作整数）都报中英文错误、退出 1、不发请求。未知子命令仍走原来的用法提示。`backup create` 继续用上一轮的专用检查（带 `--passphrase` 提示）。
  - `spend` / `backup` 第一个参数是 `-` 开头时按默认子命令（summary / ls）处理；`help` / `-h` / `--help` 和未知命令不再需要连接 agentd。
  - `tasks pause|resume|run|versions <id>`、`runs stop <id>` 接受位置参数（旧文档里就是这么写的），`providers list` 照常可用。
  - `cmd/agentctl/auth.go`：`auth set-password` 依次取 `--password-env 变量名`；`--password`（老脚本照常可用，但在 stderr 提示会进历史 / 进程列表）；终端里不回显提示两次（`golang.org/x/term`，第一次不足 8 位立即报错不再问第二次，两次不一致不修改）；否则从标准输入读一行（兼容 `\r\n`）。本地先检查至少 8 位（与 `auth.HashPassword` 一致）。
  - README（中英）、`scripts/demo-webui.sh` 改为不在命令行写密码；用法文本补上 set-password 的新写法，「Unix socket」改为「本地 IPC（Unix socket / Windows 命名管道）」。
  - 删除 `tasks` 里的重复分支；`runs` 表格展开可空字段，空值显示 `-`。
  - 依赖：新增 `golang.org/x/term v0.47.0`（BSD-3-Clause，与已有的 x/sys 同源，未升级 x/sys），已写入 `THIRD_PARTY_NOTICES.md`。
- **前后对比**（临时 agentd + 演示数据，同一命令，改前 / 改后二进制）：

| 命令 | 改前 | 改后 |
|---|---|---|
| `runs --taks X` | 列出全部运行，退出 0 | 「--taks 不是 runs 的参数」，退出 1 |
| `tasks create … --max-usd 1` | 建出无上限任务，退出 0 | 报错，不建任务 |
| `spend set-budget --max-usd 5usd` | 设为 $5，「完成」 | 报错，不改预算 |
| `spend --day 2026-12-01` | 用法错误 | 当天汇总 |
| `backup --json` | 用法错误 | JSON 列表 |
| `tasks pause <id>` | 「缺少 --id」 | 按 id 执行 |
| `auth set-password`（终端） | 「缺少 --password」 | 不回显提示两次，pty 实测设置成功、登录 200、错误密码 401 |
| `echo pw \| auth set-password` | 「缺少 --password」 | 设置成功 |
| `auth set-password --password short` | RPC 英文错误 | 历史提示 + 「密码至少要 8 位」 |
| `runs` 的 PROVIDER 列 | `map[String:kimi-coding Valid:true]` | `kimi-coding` |
| `--help`（agentd 未运行） | 连接失败 | 打印用法 |

- **测试**：`cmd/agentctl/flags_test.go`（用法文本 / 演示脚本里的全部写法都通过；18 种错误写法各自报对应错误；`splitSub` 默认子命令；`backup --json`；`cell` 展开可空字段），`cmd/agentctl/auth_test.go`（环境变量 / 空环境变量 / argv 带提示 / 管道带 `\r\n` / 无换行 EOF / 空输入 / 过短；终端两次一致、不一致、过短只问一次、提示里不含密码）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过；`scripts/demo-webui.sh` 用新写法跑通。

**心得**：CLI 的「忽略不认识的参数」等于把拼写错误变成静默的默认行为，对预算、过滤条件这类参数尤其危险；在连接服务之前做一次参数表检查成本很低。界面里提示用户去跑的命令，必须原样跑得通——登录页这句提示自上线起就是错的。密码类输入的标准做法是终端不回显 + 管道 / 环境变量给脚本用，argv 只作兼容。

**参考**：GitHub CLI `cli/cli` 的 `pkg/cmd/auth/login/login.go`（`--with-token` 从标准输入读凭据，而不是命令行参数）、Docker CLI `cli/command/registry/login.go`（`--password-stdin`，并对 `--password` 打印「不安全」警告）的思路（只借思路，不抄代码）。

**后续想法**：
- `tasks.pause` / `tasks.resume` 对不存在的 id 回成功（`SetStatusWhy` 对 `ErrNoRows` 返回 nil），CLI 打印「完成」；RPC 层可先查存在性回 404，内部调用方保持不变。
- `auth totp-setup --secret` 同样把密钥放进 argv，可改为由 agentd 生成后只打印一次、`--code` 确认。
- `call` 的 JSON 参数可以支持 `@文件` / `-`（标准输入），避免在命令行里写含密钥的 JSON。
- 参数表可以顺便生成 `--help` 子命令帮助和 shell 补全。

## 2026-12-03（续）：已删除的任务不再被暂停 / 恢复 / 运行「复活」；不存在的任务 id 不再回成功

- **问题**（业务逻辑自相矛盾 / 静默做错事）：WebUI 删除任务是软删除（`status='archived'`），但 `SetStatusWhy` 只认「找不到行」一种情况，而且找不到也回 `nil`：
  - `agentctl tasks resume <已删除 id>`、`POST /api/tasks/<id>/resume` 把已删除的任务改回 `active`，重新出现在任务列表；`pause` 改成 `paused`。
  - 删除时还在跑的运行失败触发熔断（`policy.go` 的 `Tasks.Pause(..., PauseBreaker)`）、卸载插件时暂停绑定它触发器的任务（`pauseDependents`）——两者都会把已删除的任务改成「已暂停」，用户删掉的任务自己回来了。
  - `tasks run <已删除 id>`、`POST /api/tasks/<id>/run`、运行详情里的「重跑」照常启动已删除任务的运行。
  - `PUT /api/tasks/<已删除 id>`（旧标签页保存）带 `enabled: true` 会把它重新启用。
  - 不存在的 id：`tasks pause / resume` 回成功，CLI 打印「完成」；`POST /api/tasks/task_nope/pause` 回 `200 {"ok":true,"status":"paused"}`。（批量操作和删除接口本来就先检查存在性 / 已删除，没有问题。）
- **改法**：
  - `tasksvc`：新增 `ErrTaskNotFound` / `ErrTaskArchived`。`SetStatusWhy` 找不到行回 `ErrTaskNotFound`；已删除的任务只接受再次 `archived`（无操作，删除保持幂等），其它状态一律 `ErrTaskArchived`，库里状态不变。`PauseFor` 同样返回这两个错误（原来是不带类型的 "task not found"）。`WakeSnoozed` 遇到查询后被删掉的任务跳过，不中断其余任务的唤醒。
  - RPC：`tasks.pause`（含 `for`，即 WebUI 的 `task.pause_for`）/ `tasks.resume` / `tasks.run` 对不存在或已删除的 id 回 `404 not_found`；`tasks.run` 只把 `sql.ErrNoRows` 映射为 404，其它数据库错误照常返回。
  - `startTaskAsync`（WebUI「立即运行」/「重跑」/ 桌面入口共用）拒绝已删除任务。
  - WebUI：单个任务的 `pause` / `resume` 对这两种错误回 404（原来不可能出错）；`PUT /api/tasks/<id>` 对已删除任务回 404，不再先改 spec 再启用。
  - 内部调用方（熔断、插件卸载、导入失败归档、扩展包回滚）原本就忽略或只在成功时记日志，行为自然变为「已删除的保持已删除」。
- **前后对比**（临时 App + 已删除任务，同一调用）：

| 操作 | 改前 | 改后 |
|---|---|---|
| `tasks.pause` / `tasks.resume` 不存在的 id | 成功（CLI「完成」） | 404 not_found |
| `tasks.resume` 已删除任务 | 成功，状态 → `active` | 404，仍 `archived` |
| `tasks.pause` 已删除任务 | 成功，状态 → `paused` | 404，仍 `archived` |
| 熔断 `Pause(breaker)` 已删除任务 | 状态 → `paused` | `ErrTaskArchived`，仍 `archived` |
| `tasks.run` / `startTaskAsync` 已删除任务 | 启动了一次运行 | 404 / 「task not found」，0 次运行 |
| `POST /api/tasks/task_nope/pause` | `200 {"ok":true}` | 404 |
| `PUT` 已删除任务 `enabled:true` | 重新启用 | 404，仍 `archived` |

- **测试**：`internal/tasksvc/deleted_status_test.go`（不存在 id 的暂停 / 恢复回 `ErrTaskNotFound`；已删除任务的恢复 / 暂停 / 熔断暂停 / 插件暂停都回 `ErrTaskArchived` 且状态、暂停原因不变；再次删除仍成功），`internal/app/task_deleted_test.go`（不存在 / 已删除 id 的 `tasks.pause`、`tasks.pause for=1h`、`tasks.resume`、`tasks.run` 都是 404 not_found，`startTaskAsync` 报错，0 条运行，仍 `archived`），`internal/webui/task_deleted_test.go`（单个 pause / resume 对两种 id 回 404，保存已删除任务回 404，任务仍已删除）；`pause_test.go` 里「不存在的 id 回 nil」的旧断言改为 `ErrTaskNotFound`。新测试在改前代码上全部失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过。

**心得**：软删除只是一个状态值时，每个「按 id 改状态」的入口都等于一条复活路径；把「已删除不可逆」放在唯一的状态机函数里，比在每个 handler 前面补检查更可靠（批量接口当初补了，单个接口和内部调用就漏了）。「找不到就当成功」对幂等的删除合理，对暂停 / 恢复只会让脚本和用户误以为操作生效。

**参考**：GitHub CLI `cli/cli` 对不存在资源一律报 404 而非静默成功的做法；Kubernetes `apiserver` 对带 `deletionTimestamp` 的对象拒绝除收尾外的状态变更（只借思路，不抄代码）。

**后续想法**：
- 运行详情里已删除任务的运行仍显示「重跑」，现在会得到 400「task not found」；可以直接隐藏按钮或在 tooltip 里说明任务已删除。
- `tasks.rollback` / `tasks.tag` / `tasks.versions` 对已删除任务仍可操作，可统一走同样的 404。
- `auth totp-setup --secret` 进 argv、`call` 支持 `@文件` / 标准输入，仍待做。

## 2026-12-03（续）：任务回滚 / 打标签只认本任务自己的版本，已删除任务不再被回滚改写（BUG，数据不一致 / 错误映射）

- **问题**：上一轮遗留。`tasks.rollback` / WebUI「回滚」对已删除任务照常执行：current 指针和 tasks 行的 prompt / 工作目录被改写，`updated_at` 变化；`tasks.tag` 不检查版本归属，`agentctl tasks tag --id A --version <B 的版本或技能版本>` 直接写入，A 的标签指向别人的版本（这类外部引用还会挡住对方版本的删除）；不存在的版本 id 以外键错误回 500。WebUI 回滚的所有错误都是 500。`tasks.versions` 对打错的 id 回空列表，像是「没有版本」。
- **改法**：`tasksvc` 增加 `liveTaskStatus` / `taskVersion`，`Rollback` 和 `Tag` 先检查任务存在且未删除、版本存在且属于本任务；回滚在移动指针的事务里再查一次状态（检查与写入之间被删除时整体回滚）。标签去首尾空白，1–64 字符、不含控制字符。RPC：任务不存在 / 已删除 404 `not_found`，版本不存在 404 `version_not_found`，别人的版本 400 `version_mismatch`，坏标签 400 `bad_tag`；`tasks.versions` 不存在的 id 回 404，已删除任务的历史仍可读（与 `tasks.get` 一致）。WebUI `/api/tasks/<id>/rollback` 同样回 404 / 400。
- **测试**：`internal/tasksvc/rollback_tag_test.go`、`internal/app/task_deleted_test.go`（`TestTaskVersionRPCChecks`）、`internal/webui/task_deleted_test.go`（`TestTaskRollbackAPIChecks`），在改前代码上均失败（标签未去空白、别人的版本回 nil、WebUI 回 500）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过。

**心得**：版本表是多实体共用的（任务、技能、扩展），任何接受 `version_id` 的入口都要校验 `entity_type + entity_id`，只靠外键只能挡住「不存在」，挡不住「串到别人身上」。回滚已有这一检查而标签没有，说明这种校验应放在共用的 helper 里而不是逐个入口手写。

**参考**：Git 的 `git tag` 拒绝含控制字符等非法 refname（`refs.c` 的 `check_refname_format` 思路），只借规则思路，不抄代码。

**后续想法**：
- WebUI 回滚按钮传的 `reason: "undo"` 被服务端忽略，可记入版本操作日志区分「回滚」与「撤销回滚」。
- 运行详情里已删除任务的运行仍显示「重跑」（上一轮遗留）。
- `skills.rollback` 等其它实体的回滚 / 标签入口也可以对照检查一遍归属校验和错误码。

## 2026-12-03（续）：技能固定 / 回滚的归属与错误码；已删除任务不再被「存新版本」改写（BUG，数据不一致 / 错误映射）

- **问题**（上一轮后续想法「`skills.rollback` 等其它实体的回滚 / 标签入口对照检查」）：
  - `agentctl skills pin --task <已删除任务>` 照常执行：给已删除任务提交新版本、改写 tasks 行的 prompt / `updated_at`。根因是 `tasksvc.UpdateSpecExpected`（所有「存新版本」入口共用：技能固定、需求合并、技能组合升级、编辑表单）不检查删除状态，只有 WebUI 的两个 handler 在外面各自补了检查。
  - `skills.pin` 用不存在 / 别的技能的版本、不存在的技能或任务，回 500 和原始的 `sql: no rows in result set`。
  - `skills.rollback` 不存在的版本 500 `sql: no rows`，别人的版本 500「version does not belong to skill」。
  - `plugins.rollback` 先停掉插件进程再校验版本：被拒绝的回滚（别的插件的版本 / 未批准权限的版本）也会把正在运行的插件停掉。
- **改法**：`UpdateSpecExpected` 加锁后先 `liveTaskStatus`，并在提交版本的事务里再查一次（检查与写入之间被删除时整体回滚），不存在 / 已删除回 `ErrTaskNotFound` / `ErrTaskArchived`。`skillstore` 新增 `ErrSkillVersionNotFound`（`ResolveBindings` 查不到、`Rollback` 版本不存在）和 `ErrVersionNotOfSkill`。RPC 新增 `skillVerErr`：404 `version_not_found`、400 `version_mismatch`、任务不存在 / 已删除 404 `not_found`。`plugins.rollback` 改为切换成功后才停进程。
- **测试**：`internal/tasksvc/update_deleted_test.go`（不存在 id、已删除任务存版本被拒、版本指针和 prompt 不变）、`internal/app/skill_pin_rollback_test.go`（pin 的四种错误码、已删除任务无新版本仍 archived；rollback 不存在 / 别的技能 / 任务的版本、指针不动），改前均失败（pin 已删除任务回 nil，其余 500）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过。

**心得**：上一轮把「已删除不可逆」收进了状态机函数，但「写新版本」是另一条改写路径；校验放在调用方（WebUI handler）只挡住了界面，CLI / RPC / 后台合并照样穿过去。凡是会改 tasks 行的服务层函数都应自己守住删除状态。

**后续想法**：
- `plugins.rollback` 的错误仍是无类型字符串（500），可以像技能一样区分 404 / 400 / 409（未批准权限）。
- `amend` 的需求合并 `ApplyConsolidation` 现在对已删除任务回 `ErrTaskArchived`，但 `ShouldConsolidate` 的定时检查仍会扫描已删除任务的需求条目，可在查询里排除。
- agentctl 没有 `skills versions` 子命令，用户拿不到可回滚的版本 id；可补一个只读列表。
- `Rename` 也不检查删除状态（目前只有 WebUI 表单调用且已在外层检查）。

## 2026-12-03（续）：已删除任务的运行不再提供「重跑」，运行任务被拒时说清是任务已删除（BUG，矛盾 / 错误映射）

- **问题**（前两轮遗留的后续想法「运行详情里已删除任务的运行仍显示『重跑』」）：任务删除后，它的历史运行页「重跑」按钮照常可点，运行列表失败行也有重跑图标；点了回 400 和英文原文「task not found」。任务页「立即运行」/ 命令面板运行一个在别处刚删掉的任务回 500 加同样的英文。运行检查器里任务名照常是链接，看不出任务已删除。
- **改法**：
  - `runDTO` 新增 `task_deleted`（在已有的 `LEFT JOIN tasks` 上算：有 task_id 且任务 `archived` 或行已不在），详情、列表、导出共用，不多一次查询。
  - `/api/runs/<id>/rerun` 对这类运行直接回 `404 {"code":"task_deleted"}`，不调用启动。
  - `startTaskAsync` 返回带类型的 `tasksvc.ErrTaskNotFound`（仅 `sql.ErrNoRows`，其它数据库错误原样返回）/ `ErrTaskArchived`；`writeStartErr` 把两者映射为 404 `not_found` / `task_deleted`（覆盖立即运行、重跑、桌面按钮）。
  - WebUI：运行页「重跑」对已删除任务的运行禁用，tooltip「任务已删除，不能再按任务重跑」；检查器任务名后加灰色「· 已删除」；列表失败行不再给重跑图标；`startFail` 把 `task_deleted` / `not_found` 翻成中英文案（列表重跑、命令面板运行也改走 `startFail`）；页面打开后任务才被删、点重跑时按钮保持禁用并换上说明。
- **前后对比**：

| 操作 | 改前 | 改后 |
|---|---|---|
| 已删除任务的运行页「重跑」 | 可点，400「task not found」 | 禁用，tooltip 说明 |
| `POST /api/runs/<该运行>/rerun` | 400 英文 | 404 `task_deleted`，0 次启动 |
| `POST /api/tasks/<已删除>/run` | 500 英文 | 404 `task_deleted`，中英文提示 |
| 运行列表失败行 | 有重跑图标 | 不显示 |

- **测试**：`internal/webui/run_task_deleted_test.go`（三种运行的 `task_deleted`、列表只有一条带标记、重跑已删除任务 404 且不启动、活任务照常 202；`ErrTaskArchived` / `ErrTaskNotFound` 映射为 404 + code；前端源码断言），`internal/app/task_deleted_test.go` 断言 `startTaskAsync` 的错误类型，`rundetail_test.go` 同步按钮条件。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。截图：`/workspace/tidebot-shots/2026-12-03-rerun-deleted-task-*-1024x655.png`（石墨 / 潮汐 / 午夜，zh-CN / en，无横向溢出、无页面错误）。

**心得**：后端把「已删除」收紧后，前端仍按「有 task_id 就能重跑」画按钮，就成了必然失败的按钮；状态应随 DTO 一起下发，让界面在点击前就知道，而不是靠点击后的错误。服务层错误带类型，HTTP 层才能统一映射状态码和 code，否则每个 handler 只能各自猜字符串。

**参考**：GitHub Actions 运行页对已删除工作流的历史运行隐藏「Re-run」只保留查看（产品行为借鉴，未读源码、不抄代码）。

**后续想法**：
- 已删除任务的运行仍可在检查器里加载「任务当前配置」，可改为说明「任务已删除，以下为删除前的配置」。
- 运行列表可加「任务已删除」的筛选或在副行灰显任务名。
- `plugins.rollback` 错误码、`skills versions` 子命令仍待做（上一轮遗留）。

## 2026-12-04：扩展回滚的错误码，未批准权限的版本不再给「回滚」按钮（BUG，错误映射 / 必败按钮）

- **问题**（前两轮遗留的后续想法「`plugins.rollback` 的错误仍是无类型字符串」）：
  - AI 迭代抽屉的版本列表对每个非当前版本都给「回滚到此版本」，包括权限从未批准的版本（迭代后拒绝安装、更新待审），点了必然失败，toast 是英文原文 `permissions of this version are not approved`，状态 500。
  - `plugins.rollback` 的所有拒绝都是 500：不存在的版本和别的扩展的版本是同一句「version does not belong to plugin」；不存在 / 已卸载的扩展 id 不检查（版本恰好匹配时会对不存在的行写 0 行并报告变更）；缺 `id` / `version_id` 也走到存储层。
  - `plugin.Store.version` / `Get` 把任何数据库错误都说成「not found」。
- **改法**：`plugin` 新增 `ErrPluginNotFound` / `ErrVersionNotFound` / `ErrVersionNotOfPlugin` / `ErrVersionNotApproved`；`SetCurrent` 先查扩展存在，再查版本归属、批准状态，`UPDATE` 0 行（检查后被卸载）回 `ErrPluginNotFound` 且不触发 `OnChange`；`version` / `Get` 只在 `sql.ErrNoRows` 时说 not found，其它错误原样返回；`SetEnabled` 共用同一错误。RPC 新增 `pluginVerErr`：404 `not_found`、404 `version_not_found`、400 `version_mismatch`、409 `not_approved`，缺参数 400 `bad_request`。WebUI：未批准的版本「回滚」按钮禁用并在 tooltip 说明；回滚被拒时按 code 显示中英文案（`ai.rb_*`），扩展已被卸载时关闭抽屉并刷新列表，点击期间按钮禁用防重复提交。
- **前后对比**：

| 操作 | 改前 | 改后 |
|---|---|---|
| 抽屉里未批准版本的「回滚」 | 可点，500 英文 | 禁用，tooltip 说明 |
| `plugins.rollback` 不存在的扩展 | 500「does not belong」 | 404 `not_found` |
| 不存在的版本 | 500「does not belong」 | 404 `version_not_found` |
| 别的扩展的版本 | 500 | 400 `version_mismatch` |
| 未批准的版本 | 500 | 409 `not_approved` |
| 缺 `id` / `version_id` | 500 | 400 `bad_request` |

- **测试**：`internal/plugin/setcurrent_errors_test.go`（四种拒绝的类型、指针不动、不触发变更，`Get` / `SetEnabled` 未知 id），`internal/app/plugin_rollback_codes_test.go`（六种状态码 + code，被拒后指针不动，正常回滚仍生效），`internal/webui/plugin_rollback_ui_test.go`（前端源码断言），改前均失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。截图：`/workspace/tidebot-shots/2026-12-04-plugin-rollback-unapproved-*-1024x655.png`（石墨 / 潮汐 / 午夜，zh-CN / en，无横向溢出、无页面错误）。

**心得**：同一个按钮列表里「能点但必败」的项，根源是 DTO 已经带了状态（`approved_permissions` 为 null）而界面没用；先看下发的数据能不能让按钮在点击前就知道结果，比把错误文案翻译好更重要。存储层把所有错误都说成「not found」会掩盖真正的数据库故障，sentinel 只该对应 `sql.ErrNoRows`。

**参考**：Helm `helm rollback`（`pkg/action/rollback.go`）的 `prepareRollback` 在切换前先遍历历史确认目标 revision 存在，不存在时报「release has no N version」而不是继续执行（只借「先校验目标再切换」的思路，不抄代码）。

**后续想法**：
- `plugins.approve` / `plugins.enable` / `plugins.uninstall` / `plugins.config_set` 的错误同样是无类型 500，可按同一套 code 映射。
- 版本列表可给未批准的版本加「待审」标记并直接打开审阅，而不只是禁用回滚。
- `ShouldConsolidate` 排除已删除任务、`skills versions` 子命令仍待做。

## 2026-12-04（续）：扩展的启用 / 卸载 / 配置 / 权限 / 密钥 / 审阅调用的错误码；在别处卸载后页面不再停留旧卡片（BUG，错误映射 / 界面不一致）

- **问题**：上一轮遗留。`plugins.get` / `enable` / `uninstall` / `config_get` / `config_set` / `permission` / `set_secret` / `approve` 的所有拒绝都是 500 加英文原文：
  - 在别的窗口卸载扩展后，在旧页面拨启用开关、改权限、保存配置、再点卸载，toast 是 `plugin not found` / `plugin not installed`（500），卡片还留在列表里。
  - 只暂存未批准的扩展（安装审阅中途关掉）和不存在的扩展是同一句「plugin not installed」；数据库故障也被说成「not installed」。
  - 审阅时勾了清单没申请的权限 / 版本已不存在、权限开关碰到没申请的权限、未声明的密钥、配置值不合法都是 500；缺 `id` / `version_id` 直接进存储层。
  - 配置写入时扩展恰好被卸载（`UPDATE` 0 行）照样回成功。
  - 另外发现：写请求被拒时不清页面缓存，紧跟着的软刷新（`refresh()` = `route(true)`）3 秒内直接用缓存，所以上一轮「回滚时扩展已卸载 → 关闭抽屉并刷新」其实看不到卡片消失。
- **改法**：
  - `plugin`：新增 `ErrNotInstalled`、`ErrPermissionNotRequested`、`ErrSecretNotDeclared`、`ConfigError`（消息原样保留字段名）；`installed()` 统一「存在且有当前版本」，`GetConfig` / `SetConfig` / `SetPermission` / `SetSecret` 走它，数据库错误原样返回；`Grant` 多出的权限用 `%w` 包 `ErrPermissionNotRequested`；`SetConfig` 写入 0 行回 `ErrPluginNotFound` 且不触发 `OnChange`。
  - RPC：`pluginVerErr` 扩为 `pluginErr`：404 `not_found` / `version_not_found`、409 `not_installed`、400 `bad_permission` / `bad_secret` / `bad_config`（以及原有的 `version_mismatch` / `not_approved`），其它仍 500；上述 8 个方法缺 `id`（`approve` 缺 `version_id`）回 400 `bad_request`。
  - WebUI：`plFail` 按 code 显示中英文案（`pl.err_*`），扩展 / 版本已不存在时 `plRedraw()`（`swrClear()` + `refresh()`）让卡片立即消失；再次卸载已卸载的扩展算完成（「这个扩展已在别处卸载」）；安装审阅框遇到版本已不存在时关闭；配置框按 code 显示文案、扩展已卸载时关闭；启用开关点击期间禁用，防重复提交；回滚抽屉的「扩展已卸载」同样清缓存再刷新。
- **前后对比**：

| 操作 | 改前 | 改后 |
|---|---|---|
| 别处卸载后拨启用开关 | 500 `plugin not found`，卡片仍在 | 404，「这个扩展已被卸载（可能是在别的窗口里）」，卡片随刷新消失（2 s 时 0 张） |
| 再次卸载已卸载的扩展 | 500 英文 | 「这个扩展已在别处卸载」，列表刷新 |
| `config_get` / `config_set` / `permission` / `set_secret` 未知 id | 500 `plugin not installed` | 404 `not_found` |
| 同上，暂存未批准的扩展 | 500 同一句 | 409 `not_installed` |
| `approve` 未申请的权限 / 不存在的版本 / 缺 `version_id` | 500 / 500 / 500 | 400 `bad_permission` / 404 `version_not_found` / 400 `bad_request` |
| 配置值不合法 | 500（消息原文） | 400 `bad_config`（消息原文） |
| 数据库故障 | 说成「not installed」 | 原样 500 |
| 失败后软刷新 | 3 s 内读缓存，旧卡片不消失（截图实测 2 s 后仍 1 张） | 清缓存后重读，0 张 |

- **测试**：`internal/plugin/call_errors_test.go`（未知 / 未批准 / 未申请权限 / 未声明密钥 / 关库后不报 not installed），`internal/app/plugin_call_codes_test.go`（8 个方法的 400 / 404 / 409 及 code、`bad_config` 保留消息、二次卸载 404），`internal/webui/plugin_call_errors_ui_test.go`（前端源码断言 + 两种语言的 5 个键），改前 app 测试失败（`not requested by the plugin` 非 400）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。截图：`/workspace/tidebot-shots/2026-12-04-plugin-gone-*-1024x655.png`（石墨 / 潮汐 zh-CN、午夜 en；无横向溢出、无页面错误，卡片已消失）。

**心得**：错误码映射之后还要看「失败后的界面」：前端缓存只在写成功时失效，失败的写如果意味着服务端状态已变（资源被删），必须自己清缓存，否则「刷新」只是重画旧数据。截图脚本数卡片个数比肉眼看 toast 更早发现了这一点。

**参考**：Kubernetes `staging/src/k8s.io/apimachinery/pkg/api/errors/errors.go` 用带原因的 `StatusError`（`NewNotFound` / `NewConflict` / `NewBadRequest`）把存储层错误分类成状态码，调用方用 `IsNotFound` 判断而不比字符串（只借思路，不抄代码）。

**后续想法**：
- `plugins.stage` 只暂存就写入 `plugins` 行，审阅框关掉后留下没有当前版本的「扩展」，可在列表里标「待审」或在过期时清掉。
- `plugins.test` / `plugins.install_official` / `plugins.ai.*` 的错误仍是无类型 500。
- 「写失败且资源已不存在」时清缓存可下沉到 `api()`：对 404 `not_found` 的写统一 `swrClear()`。
- `ShouldConsolidate` 没有调用方（死代码），可删或接入定时检查并排除已删除任务。

## 2026-12-04（续）：没批准就关掉审阅框的扩展不再是「装了却不能用」的卡片，改为「待审阅」并可继续审阅（BUG，逻辑矛盾 / 必败控件）

- **问题**（上两轮后续想法「`plugins.stage` 只暂存就写入 `plugins` 行」）：上传扩展或点官方「安装」后，暂存就写入 `plugins` 行（`enabled` 默认 1），审阅框不点「批准并安装」直接关掉，已安装列表里就多出一张卡片：版本号「-」、启用开关显示「开」（实际没有当前版本、不会运行）、权限区「没有权限」、「卸载」。点开关照样提示「已启用 / 已停用」，但什么都不会运行；想装上只能重新上传。扩展能力页的旧扩展列表也把它写成「已启用」。同一个扩展在官方墙上是「安装」、在已安装列表里又是「开」，两处矛盾。
- **改法**（只动 WebUI，加一处排序；不加任何限制）：
  - 卡片渲染抽成 `plCardHtml`。没有当前版本的扩展画成「待审阅」卡：虚线边框，名称 + 最新暂存版本号 + 黄色「待审阅」标签（悬停说明：审阅框没批准就关了，版本已存下但没生效、不会运行），一行说明，按钮只有「继续审阅」和「卸载」；不给启用开关、权限开关、设置这些必然被拒的控件。
  - 「继续审阅」（`plResumeReview`）打开与上传安装相同的审阅框（名称、版本、包哈希、权限勾选、贡献的触发器），审阅的是最新暂存的版本（`plPendingVer`）；批准后提示「已安装」，有设置项时接着打开设置框；扩展已在别处卸载时关闭对话框并刷新。
  - `plugin.Store.Get` 版本按 `created_at, rowid` 排序：同一秒暂存的两个版本也按写入顺序，最后一个就是最新的。
  - 扩展能力页「旧扩展」列表没有当前版本的写「待审阅」，不再写「已启用」。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| 关掉审阅框后的卡片 | 版本「-」、开关「开」、权限空 | 「待审阅」、最新暂存版本号、虚线框 |
| 点开关 | 提示「已启用 / 已停用」，实际不运行 | 没有开关 |
| 想装上 | 重新上传 / 重新点安装 | 「继续审阅」→「批准并安装」 |
| 能力页旧扩展列表 | 「已启用」 | 「待审阅」 |

- **测试**：`internal/app/plugin_pending_test.go`（同一秒暂存两个版本：列表里无当前版本、版本按写入顺序、不运行；批准最新暂存版本后成为当前版本；卸载待审阅扩展后列表里没有它），`internal/webui/plugin_pending_ui_test.go`（node 下跑真实 `plCardHtml` / `plPendingVer`：待审阅卡有「继续审阅」「卸载」、没有开关 / 权限 / 设置、提示与名称转义、无暂存版本时不给「继续审阅」、已安装卡不变；接线、中英文案、`.plug.pending` 样式）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。另用演示 agentd 实跑：暂存一个本地扩展 → 卡片「待审阅」→「继续审阅」→「批准并安装」→ 变成正常卡片（「本地」、开关开），无页面错误。截图：`/workspace/tidebot-shots/2026-12-04-plugin-pending-*-1024x655.png`（石墨 / 潮汐 / 午夜 zh-CN、石墨 en，另一张审阅框；无横向溢出、无页面错误）。
- **不是性能改动**。

**心得**：「暂存」和「安装」共用一张表时，列表必须按「有没有当前版本」区分状态，否则数据库里的默认值（`enabled=1`）会被界面直接当成事实展示。给中间状态一个明确的出口（继续 / 放弃），比让用户靠重新上传绕回来更省事。

**参考**：Chrome 扩展管理页对「需要新权限、尚未接受」的扩展单独标出并提供接受权限的按钮，而不是显示为正常启用（产品行为借鉴，未读源码、不抄代码）。

**后续想法**：
- `StageSource` 对已安装扩展暂存新版本时就改写 `plugins.name` / `source`（如官方扩展暂存一个本地版本后不批准，卡片已改称「本地」、官方墙不再提示更新），可推迟到版本成为当前时再改，需给版本记来源。
- 暂存后长期未审阅的版本文件可在启动时清理，或在存储页统计。
- `plugins.test` / `plugins.install_official` / `plugins.ai.*` 的错误仍是无类型 500；`ShouldConsolidate` 仍无调用方。

### 2026-12-04（续）：WebUI 的 node 测试改走标准输入，Windows CI 不再因 app.js 变大而失败（CI）

- **问题**：上一条提交（e9684c6）推送后 Windows core 失败：`TestIntentPrefetch` 用 `node -e <脚本>` 把截下来的一大段 app.js 放进命令行，加了扩展卡片的函数后超过 Windows 32K 命令行上限（`fork/exec node.exe: The filename or extension is too long`）。Linux / macOS 没有这个上限，本机看不出来。另有 7 个测试用同样写法，迟早一样。
- **改法**：新增 `nodeStdin`（与 `runNode` 一样从标准输入喂脚本），8 个测试的 `exec.Command(node, "-e", script)` 换成它；断言不变。
- **心得**：凡是把生成内容塞进 argv 的测试都要按 Windows 的上限想；`runNode` 早就改走标准输入，但其它测试是各自写的，没跟上——同类调用应收敛到一个辅助函数。

### 2026-12-04（续）：技能金丝雀的时间戳严格递增，Windows 上金丝雀开始前的运行不再算进本次对比（BUG，CI 偶发失败）

- **问题**：5fcdd3a 的 Windows core 里 `TestCanaryCompareCountsOnlyThisCanary` 失败（`fresh canary must start empty, got candidate=0 current=2`），前几次同样代码在 Windows 上通过。原因：`canary_runs.created_at` 与 `canary_started_at` 都取 `nowUTC()`，对比按 `created_at >= 开始时间` 取数；Windows 时钟粒度粗，金丝雀开始前刚记下的两条生产运行与开始时间是同一时刻，被算进新金丝雀的「当前版本」一侧。真实使用中同样可能发生（开始灰度的同一时刻刚结束一条运行），只是概率低。
- **改法**：`nowUTC()` 在进程内严格递增：与上一次相同或更早时加 1 纳秒（混合逻辑时钟的做法）。格式、比较方式不变。
- **测试**：新增 `TestNowUTCStrictlyIncreasing`（连续 2 万次，定长、严格递增）。`go test ./internal/optimize -count=3`、`go vet`（含 GOOS=windows）通过。
- **参考**：cockroachdb/cockroach `pkg/util/hlc/hlc.go` 的 `Clock.Now`：物理时钟未前进时在逻辑部分加一，保证单调（只借思路，不抄代码）。
- **后续想法**：其它按文本时间戳 `>=` 截取窗口的地方（运行列表 `since`、会话 `since` 签名）可排查是否有同样的同刻问题。

## 2026-12-04（续）：只暂存不批准的版本不再改写已安装扩展的名称和来源；官方扩展不会因此停止运行（BUG，不可用）

- **问题**（上一轮后续想法「`StageSource` 暂存时就改写 `plugins.name` / `source`」）：暂存一个版本时 `INSERT … ON CONFLICT DO UPDATE SET name, source` 无条件改写扩展行。实测：已安装官方 RSS（内置运行时）后，上传一个同 id 的本地扩展、审阅框不点批准就关掉 → `plugins.source` 变成 `local`、名称变成本地包的名字；当前运行的仍是官方版本，但 `host.go` 只给 `source=official` 的扩展启动内置运行时，于是触发器预览 / 运行直接报 `builtin runtime unavailable`；官方墙不再显示「更新」，卡片显示「本地」，免费池和日报包同样按来源判断而失效。AI 迭代暂存（`ai-generated`）也会在批准前改写本地扩展的来源。
- **改法**（不加任何限制，没有界面改动）：
  - 迁移 054：`plugin_versions` 加 `source` 列；已有的当前版本取扩展行的来源，其它旧版本为空（未知）。
  - `StageSource` 把来源记在版本上；扩展行只在**还没有当前版本**（待审阅）时跟随最新暂存。
  - 新增 `makeCurrent`：`Approve` / `Grant` / `SetCurrent`（升级、回滚）切换当前版本时一并带上该版本的名称和来源（来源未知的旧版本保留扩展行原值），卡片、官方墙、内置运行时检查始终描述实际运行的版本。`VersionInfo` 输出 `source`。
  - 启动时 `RepairOfficialSources`：当前版本与官方目录逐字节一致（`OfficialVerifier`）但扩展行不是 `official` 的，改回 `official`——修复旧版本已经弄坏的安装；内容不是官方的不动。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| 官方 RSS 已装，暂存同 id 本地包不批准 | 来源 `local`、名称变成本地包名 | 仍是 `official`、原名 |
| 之后触发器预览 / 运行 | `builtin runtime unavailable` | 正常取到条目 |
| 官方墙该行 | `source=local`、无更新提示 | `source=official`、`update=false` |
| 批准本地版本 / 回滚到官方版本 | 来源停在最后一次暂存 | 分别变为 `local` / `official` |
| 旧版本已弄坏的安装 | 一直不能运行 | 启动时修复 |

- **测试**：`internal/plugin/stage_source_test.go`（待审阅时跟随最新暂存；批准官方后暂存本地不变；Grant 本地后变 local + 新名；回滚恢复 official；来源未知的版本保留原值），`internal/app/official_stage_local_test.go`（真实官方 RSS + 本地暂存：来源 / 名称 / 官方墙不变、`triggers.preview` 取到条目——改前分别失败于 `source="local"` 和 `builtin runtime unavailable`；`RepairOfficialSources` 只修官方内容、二次执行无操作），`internal/db/plugin_version_source_test.go`（054 回填）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动**；没有界面改动，未截图。

**心得**：「暂存」和「生效」是两件事，凡是描述「正在运行的东西」的字段（名称、来源）都应该挂在版本上、随当前指针切换，而不是在暂存时写到父行。安全检查（内置运行时只给官方）依赖的字段被非生效操作改写，结果不是放宽而是把正常功能锁死。

**参考**：microsoft/vscode `src/vs/platform/extensionManagement/common/extensionManagement.ts` 的 `InstallSource`（`gallery` / `vsix` / `resource`）记在每个已安装扩展的元数据上，而不是一个全局字段（只借思路，不抄代码）。

**后续想法**：
- 待审阅的新版本可以在卡片上加一个小提示（「有一个未批准的本地版本 9.0.0」+ 继续审阅 / 丢弃），现在只能在 AI 迭代抽屉的版本列表里看到。
- 同一份内容以不同来源再次暂存时返回旧版本、来源不变（如先本地上传官方原包再点官方安装），可考虑升级为 `official`。
- `plugins.test` / `plugins.install_official` / `plugins.ai.*` 的错误仍是无类型 500；`ShouldConsolidate` 仍无调用方。

## 2026-12-05：扩展的连接测试 / 触发器预览 / 官方安装 / AI 生成调用回带 code 的错误（BUG）

- **问题**（前几轮遗留的后续想法「`plugins.test` / `plugins.install_official` / `plugins.ai.*` 的错误仍是无类型 500」）：这些调用被拒时一律返回无类型错误（IPC 是 500，HTTP 是不带 code 的 400），界面原样弹英文。实测：
  - 扩展设置里点「测试发送」、新建触发器里点「试一下」：未知扩展、待审阅扩展、已停用扩展都显示同一句 `plugin not installed or disabled`；RSS 地址 404 时显示 `http 404`，看不出是扩展自己报的。
  - AI 生成扩展时 tidebot 重启，轮询直接弹 `builder session not found (it may have expired)`；「重新生成」「取消」失败后按钮一直禁用。
  - `plugins.trigger_fields` 的触发器不存在 / 扩展未装、`plugins.install_official` 不在官方目录的 id 同样是英文 500；缺 id 直接打到存储层。
- **改法**（不加任何限制，只是把已有的拒绝说清楚）：
  - `plugin/host.go` 给 `Host.Call` 的失败定义哨兵错误（`ErrBreakerOpen` / `ErrHostUnavailable` / `ErrNoRuntime` / `ErrBuiltinUnavailable` / `ErrPluginExited` / `ErrCallTimeout`，文字不变），扩展自己回的错误包成 `*CallError`（仍是脱敏后的原文）；官方目录加 `ErrNotOfficial`。
  - 新增 `pluginCallErr`：未知扩展 404 `not_found`、待审阅 409 `not_installed`、已停用 409 `disabled`、熔断 409 `breaker_open`、无运行时 / 内置运行时不可用 409、进程退出 / 超时 409 `plugin_exited` / `plugin_timeout`、扩展自己报错 422 `plugin_error`（保留原文）；数据库等其它错误原样。`plugins.test` / `triggers.preview` 走它，缺 id 400。
  - `plugins.trigger_fields`：未知 404、待审阅 409、触发器不存在 404 `trigger_not_found`。`plugins.install_official`：不在官方目录 404 `not_official`。
  - `plugins.ai.*`：会话丢失 404 `job_not_found`；描述 / 修改说明长度 400 `bad_description` / `bad_message`；规格不合法 400 `bad_spec`（保留原因）；未确认规格 409 `spec_required`；没有可安装内容 / 自检未过 409；官方扩展 409 `official_readonly`；暂存 / 批准失败走 `pluginErr`。
  - WebUI：新增 `plErrText`（`plFail`、设置弹窗、触发器预览共用），`plugin_error` 显示「扩展返回错误：<原文>」；AI 生成面板与迭代抽屉用 `aiFail`，「重新生成」「取消」失败后按钮恢复；扩展在别处卸载时迭代抽屉关闭、列表刷新。中英文案 17 条。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| 试一下：RSS 地址 404 | `http 404` | 「扩展返回错误：http 404」（422 `plugin_error`） |
| 测试发送：扩展已停用 | `plugin not installed or disabled` | 「这个扩展已停用，先在扩展页启用它」（409） |
| 测试发送：扩展在别处卸载 | 同上 | 「这个扩展已被卸载」并刷新列表（404） |
| AI 生成中 tidebot 重启 | `builder session not found …`、500 | 「这次生成会话已失效（可能 tidebot 重启过），请重新开始」（404） |
| AI 迭代官方扩展 | `official plugins cannot be edited`、500 | 「官方扩展不能用 AI 修改」（409） |
| 「重新生成」被拒 | 按钮一直禁用 | 按钮恢复、提示原因 |

- **测试**：`internal/app/plugin_host_codes_test.go`（真实 agentd 内核：缺 id、不在官方目录、未知 / 待审阅 / 已停用扩展、触发器不存在、无运行时、真实官方 RSS 对 404 地址回 422 且保留原文、AI 会话丢失 / 描述太短 / 官方扩展 / 未确认规格 / 无可安装内容；熔断 / 退出 / 超时 / 包装后的错误按哨兵映射、未知错误原样），`internal/webui/plugin_host_errors_ui_test.go`（node 下跑真实 `plErrText` / `plFail` / `aiFail`：中英文案、`plugin_error` / `bad_spec` 带原文、无 code 交给 `fail`、扩展已卸载刷新列表；接线）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。演示 agentd 实跑新建触发器「试一下」，截图：`/workspace/tidebot-shots/2026-12-05-1145-plugin-host-errors{,-en,-midnight}.png`（1024×655，无横向溢出、无页面错误）。
- **不是性能改动**。

**心得**：宿主层把不同原因拼成一句英文（「未安装或已停用」）时，调用方就无法给出可操作的提示；在最底层定义哨兵错误、保持原文字不变，上层按需细分（再查一次存储区分未知 / 待审阅 / 停用），改动面最小。扩展自己报的错误和 tidebot 拒绝的错误要分开标出，否则用户分不清是配置错了还是 tidebot 出了问题。

**参考**：golang/go `src/io/fs/fs.go` 的 `ErrNotExist` 等哨兵错误配合 `errors.Is`，调用方按语义判断而不是比较字符串（只借思路，不抄代码）。

**后续想法**：
- 新建触发器弹窗里输入订阅地址后直接点「试一下」：输入框失焦时出现「这是内网或本机地址…」提示，按钮在按下鼠标的瞬间下移约 18px，点在按钮上半部的点击会丢失（Playwright 实测复现）。提示位置可预留或改为不推动布局。
- 通过 `agentctl call` 看到的仍是英文原文（IPC 只带消息），CLI 可按 code 打印中文提示。
- `ShouldConsolidate` 仍无调用方；长期未审阅的暂存版本可在启动时清理。

## 2026-12-05（续）：自动填充提示等按下变成点击后再画，离开输入框直接点「试一下」不再丢点击（BUG，不可用 / 1024×655）

- **问题**（上一轮后续想法「输入订阅地址后直接点『试一下』，按钮下移约 18px，点击丢失」）：官方扩展的自动填充（`wirePluginAutofill`）在输入框 `change` 时写提示（「正在检测…」「这是内网或本机地址…」「打不开这个网址」）。从输入框直接点下面的按钮时，`change` 在 pointerdown 那一刻触发，提示行插进来把按钮推下 18.5px，pointerup 落在按钮外，浏览器不派发 click：「试一下」「创建触发器」、扩展设置里的「测试发送」「保存」都一样，用户只看到提示变了、按钮没反应。
- **改法**（只动 WebUI，不加任何限制）：`plugins.js` 新增 `afterPress(fn)`：页面加载时在 document 捕获阶段记录 pointerdown，按住期间的布局改动排队，pointerup / pointercancel / 窗口失焦后下一拍（click 已派发）按顺序执行；没按着时立即执行，键盘 Tab 离开照旧当场显示提示。`note()` 和邮箱地址提示都走它；提示里的「仍要检测」链接和多个订阅源的 chip 改由 `note` 的回调在实际画出的节点上绑定（改前在 `note` 之后立刻按 root 查找，延后画出就会找不到）。
- **前后对比**（Playwright，1024×655，真实鼠标按下 / 抬起，内网与公网地址各 6 次：按钮上 15% / 50% / 85% 处 × 按住 40 / 400 ms）：

| | 改前 | 改后 |
|---|---|---|
| 按下时按钮位移 | 18.5 px | 0 px |
| 点击生效 | 4 / 12（只有按在按钮下 15% 的成功） | 12 / 12 |
| 提示最终出现 | 是 | 是（抬起后） |
| Tab 离开后提示 | 立即 | 立即 |

- **测试**：`internal/webui/autofill_press_test.go`（node 下模拟 pointer 事件：空闲立即执行、按住时排队、抬起后下一拍按序执行、第二次按下未抬起时不执行、pointercancel / 窗口失焦也会放行、一个回调抛错不挡后面的；源码断言提示控件在画出的节点上绑定），改前失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。另用 Playwright 实测「仍要检测」链接延后绘制后仍可点、Tab 离开时提示当场出现。截图：`/workspace/tidebot-shots/2026-12-04-autofill-press-*-1024x655.png`（石墨 / 潮汐 / 午夜，zh-CN / en，无横向溢出、无页面错误）。
- **不是性能改动**。

**心得**：「blur 时插提示」与「点下面的按钮」天然冲突：浏览器只在 pointerdown 和 pointerup 落在同一元素上时才派发 click，所以任何在按下瞬间改变布局的代码都会吞掉点击，而且只在按钮上半部复现，很难被手工发现。比起给每个提示预留高度（浪费 8px 网格的竖向空间），把布局改动推迟到按下结束更通用，也不影响键盘路径。延后渲染时，紧跟在渲染后面按选择器找子元素的代码要一起改成回调。

**后续想法**：
- 其它在 `change` / `blur` 时插入提示或校验文字的表单（任务表单的目录检查、技能导入预览等）可排查同样的问题，必要时把 `afterPress` 挪到公共模块。
- 新建触发器弹窗里「插件触发器」下拉和订阅地址之间缺少间距（截图可见），可统一 `#tr-pf` 的上边距。
- `agentctl call` 看到的扩展错误仍是英文原文；`ShouldConsolidate` 仍无调用方。

## 2026-12-05（续二）：任务标签输入框里先打字筛选再点「+ 已有标签」/ ×，不再丢点击、不再多出半截标签（BUG，不可用 / 数据错误）

接上一轮后续想法「其它在 change / blur 时插入内容的表单可排查同样的问题」。排查 `src/` 里所有文本框的 blur / change 处理，任务表单的标签输入框最严重。

- **问题**：标签框下面的「已有」建议会按输入内容过滤，正常用法就是打几个字再点建议。但按下建议按钮时输入框先 blur，blur 把半截文字（如 `op`）当成标签加进去并重画建议列表，被点的按钮在抬起前已被替换，click 丢失：结果多出一个 `op` 标签，想要的 `ops` 没加上。框里有文字时点标签上的 × 也一样：先加了文字标签、重画了 chip，× 没生效。另外 blur 新加的 chip 若让标签行换行，会把下面的控件在按下瞬间推走。
- **改法**：
  - 标签框和建议列表上对 `[data-rm]` / `[data-add]` 的左键 `mousedown` 调 `preventDefault`，焦点留在输入框，不触发 blur（同 `providers.js` 模型下拉已有做法）。
  - 点建议后清空输入框：打的字只是用来找它的筛选词。点 × 时打的字保留在框里。
  - blur 仍把打的字存成标签（数据当场改），但 chip 用 `afterPress` 等按下变成点击后再画；`afterPress` 从 `plugins.js` 挪到 `page-lifecycle.js` 作为公共函数。键盘 Tab 离开仍当场画出。
- **前后对比**（Playwright + Chrome，1024×655，新建任务，已有标签 ops / daily / backup，真实鼠标按下 80 ms 后抬起）：

| 操作 | 改前 | 改后 |
|---|---|---|
| 打 `op` 后点「+ ops」 | 0/4 加上 ops，4/4 多出 `op` | 6/6 加上 ops，0 次多出 |
| 框里有 `zz` 时点 chip 的 × | 0/4 删除，且多出 `zz` | 6/6 删除，`zz` 留在框里 |
| 打字后点别的字段 / Tab | 存成标签 | 存成标签（点击时抬起后画） |

- **测试**：`internal/webui/tag_input_press_test.go`（源码断言 mousedown 保焦点、选建议清空输入、blur 用 `afterPress`、`afterPress` 只定义一次且在公共部分），改前失败；`TestAutofillWaitsForPress` 仍通过。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。截图：`/workspace/tidebot-shots/2026-12-05-tag-suggest-click-graphite-zh-CN-1024x655.png`。
- **参考**：JedWatson/react-select `packages/react-select/src/Select.tsx`：菜单的 `onMenuMouseDown` 和多选值的删除按钮 `onMouseDown` 都 `preventDefault`，让焦点留在输入框；选中选项后把输入值清空。只借思路，未复制代码。
- **不是性能改动**。

**心得**：「blur 时提交输入」和「输入框旁边的按钮」放在一起时，按钮必须在 mousedown 阻止焦点转移，否则 blur 先改状态、再重画按钮所在区域，click 无处落地。Safari / WKWebView 点按钮本来就不给按钮焦点（`relatedTarget` 为空），所以靠 `relatedTarget` 判断不可靠，mousedown `preventDefault` 是跨平台的做法。

**后续想法**：
- 批量加标签弹窗（`tagBatchModal`）的建议点了只填入不提交，可考虑与表单一致（点即选中并可直接加）。
- `task-detail.js` / `spend.js` 的行内编辑在 blur 时提交并重画整行，点同一行的其它按钮可能同样丢点击，可排查。
- 新建触发器弹窗 `#tr-pf` 上边距仍待统一（上一轮遗留）。

## 2026-12-05（续三）：任务页行内编辑名称 / 提示词、花费页改上限后直接点别处，不再丢点击；「立即运行」「编辑」等用上刚输入的内容（BUG，不可用 / 数据不一致）

接上一轮后续想法「`task-detail.js` / `spend.js` 的行内编辑在 blur 时提交并重画整行，点同一行的其它按钮可能同样丢点击」。

- **问题**（Playwright，1024×655，按下 80–100ms 再抬起）：
  - 任务概览里点提示词变成 4 行编辑框，输入后直接点下面的「复制路径」「下次运行」：blur 在按下时触发，编辑框当场收回，下面的控件上移 62–99px，抬起落在别处，点击丢失。
  - 不移位的控件也丢：保存（先 GET form 再 PUT）在本机几十毫秒内返回，`reload()` 在按住期间整页重画，按下的元素被换掉。改名称后点「编辑」、改提示词后点「运行」页签都是 0/6。
  - 顺序问题：即使点上了，「立即运行」「编辑」「复制」会先于保存执行——用旧提示词跑、表单显示旧名称，在表单里保存还会盖掉刚改的名字；保存后的 `reload()` 固定按旧页签重画，不管用户已经去了别的页签。
  - 编辑框离开后 `el.focus()` 把焦点拉回原处（Tab / 点按钮都被拉回）。
  - 花费页改预算上限后直接点「30 天」「导出」或另一个上限：保存后的 `refresh()` 在按住期间重画，0/4。
- **改法**（无新限制、无新文案）：
  - `inlineEdit`：blur 时立即开始保存，编辑框等按下变成点击后（`afterPress`）再收回；离开不再拉回焦点；Enter / Esc 仍当场关闭并留焦点。保存失败恢复原文（失败早于抬起也一样）。
  - 任务页：行内保存进行中时，「立即运行」「编辑」「复制」先等它完成（`saved` 包装）；保存后的重画等按下结束，且只在仍停留在这个任务（任意页签，`taskHashIs`）时软刷新当前页签，不再按旧页签整页重画、也不会盖住已去的页面。
  - 花费页 `editCap`：离开时收起编辑框、为 0 时的确认框都等按下结束；保存后的刷新等到没有按下、也没有其它上限编辑框打开（正在保存的那个不算，`capIdle`），离开时不再把焦点移到上限按钮。
- **前后对比**（Playwright，同一演示数据）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 改提示词后点「复制路径」/「下次运行」 | 0/6（控件上移 62–99px） | 6/6（不移位） |
| 改提示词后点「运行」页签 | 0/6，且回到概览 | 6/6，停在运行页签 |
| 改名称后点「编辑」 | 0/4 打开 | 4/4 打开，表单是新名称 |
| 改名称后点「运行」页签 | 0/6（上移 10px） | 6/6 |
| 花费页改上限后点「30 天」/「导出」/另一个上限 | 0/4 | 4/4，第二个编辑框不被刷掉 |
| 键盘 Enter / Esc / Tab | 保存 / 取消 / 保存 | 不变 |

- **测试**：`internal/webui/inline_edit_press_test.go`：`TestInlineEditKeepsClick`（node 模拟：blur 即保存、按住期间编辑框不收、抬起后收、不拉回焦点、Enter / Esc、失败恢复），`TestTaskInlineSaveOrder`（运行 / 编辑 / 复制等保存、重画等按下且只在本任务；`taskHashIs` 不把 `t12` 当成 `t1`），`TestSpendCapKeepsClick`（`capIdle` 等按下和其它编辑框）。改前三项均失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。截图：`/workspace/tidebot-shots/2026-12-05-inline-edit-press-graphite-zh-CN-1024x655.png`（按住「运行」页签时编辑框仍在、「已保存」已出现）。
- **参考**：沿用上两轮的 `afterPress`（思路来自 JedWatson/react-select `packages/react-select/src/Select.tsx` 的 mousedown 处理）；「操作先等待进行中的保存」参考 n8n-io/n8n `packages/frontend/editor-ui/src/app/composables/useWorkflowSaving.ts`：保存进行中记下 `pendingSave`，之后的保存先等它完成，结束时只清掉仍是自己的那个（只借思路，未复制代码）。
- **不是性能改动**。

**心得**：blur 提交有两种丢点击：一是收起编辑框造成的布局移动，二是保存太快、重画在按住期间换掉了按下的元素——后者本机最容易出现、远程反而少见，所以「重画」和「收起」都要等按下结束。但保存本身要立刻发出：点击「运行」正是结束编辑的那一下，若连保存也推迟，运行就会先于保存。

**后续想法**：
- 回车保存后整页刷新会丢焦点（改前也如此），可在刷新后把焦点还给 `#ie-name` / `#ie-prompt`。
- `#t-run` 等操作成功后的 `reload()` 同样按旧页签重画、不检查是否仍在本任务，可统一改为 `taskHashIs` + `refresh()`。
- 批量加标签弹窗的建议点了只填入不提交；新建触发器弹窗 `#tr-pf` 上边距仍待统一。

## 2026-12-05（续四）：任务页 / 技能页的操作在应答回来前离开，不再把旧页面画回来（BUG，状态不一致）

接上一轮后续想法「`#t-run` 等操作成功后的 `reload()` 同样按旧页签重画、不检查是否仍在本任务」。

- **问题**（Playwright，1024×655，在页面里把 `POST …/run` 的应答延后 800ms 模拟远程 / 慢机）：
  - 任务概览点「立即运行」后马上点「运行」页签：地址是 `…/runs`，页面却被画回概览，0/4。
  - 点「立即运行」后马上去「技能」页：地址是 `#/skills`，页面却是这个任务的概览（左侧导航也跳回「任务」），0/4。
  - 版本页签回滚后去「运行」列表，再点 toast 上的「撤销」：任务的版本页签被画到运行列表上，0/4。
  - 原因：任务页的 `reload` 直接调 `renderTaskDetail(id, tab)`，用的是闭包里的旧页签、不看当前地址。技能页的 `reload` 先 `syncHash()`——离开后会把地址用 `replaceState` 改回这个技能（在别的技能页上就改成旧技能的地址），或因 `#d-a` 不在而抛 TypeError。
- **改法**（无新限制、无新文案）：
  - 任务页 `reload` = `afterPress` 后，仅当 `taskHashIs(id)` 时 `refresh()`（软刷新当前地址对应的页签，保留滚动位置）；所有用 `reload` 的地方（立即运行、暂停 / 恢复、跳过一次、回滚及其撤销、确认 / 驳回 / 编辑 / 裁决需求）一起生效。写操作已清空页面缓存，软刷新拿到的是新数据。
  - 技能页：只有这次渲染仍在屏幕上（`document.contains` 渲染时的 `#d-a`）才 `syncHash()` + 重画；同一技能的更新渲染只 `refresh()`；其它页面不动。新增 `skillHashIs`（`#/skills/s1` 不匹配 `s12`）。
- **前后对比**（同一演示数据，每项 4 次）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 立即运行 → 立刻点「运行」页签 | 0/4（地址 runs、显示概览） | 4/4 |
| 立即运行 → 立刻去「技能」页 | 0/4（显示任务概览） | 4/4 |
| 回滚 → 去「运行」列表 → 点「撤销」 | 0/4（版本页签盖住运行列表） | 4/4（撤销照常生效） |
| 停留本页：立即运行 / 回滚 / 撤销 | 刷新 | 不变（新运行出现、版本号 v8→v7→v8） |

- **测试**：`internal/webui/late_reload_test.go`：`TestTaskReloadOnlyWhileShown`（另一页签刷新、离开 / `t12` 不刷新、按住期间不画、不直接调 `renderTaskDetail`）、`TestSkillReloadOnlyWhileShown`（本次渲染才 `syncHash`、更新渲染只刷新、离开不动地址、`skillHashIs`）。改前两项均失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` + `node --check` 通过。截图：`/workspace/tidebot-screenshots-notes/2026-12-05-late-reload-graphite-zh-CN-1024x655.png`（立即运行后立刻去技能页，应答回来后仍是技能页，只有「运行已启动」toast）。
- **参考**：remix-run/react-router `packages/react-router/lib/router/router.ts` 的 fetcher action 处理：action 完成后重新验证的是「此刻所在位置」的 loader，而不是发起 action 时那一页的（只借思路，未复制代码）。
- **不是性能改动**。

**心得**：「操作成功后重画」不该记住发起时的页面，而应重画此刻地址对应的页面；凡是会改地址的重画（`syncHash`）尤其要先确认自己仍在屏幕上，否则一个迟到的应答就能把用户拉回去。

**后续想法**：
- 其它页面的类似直接重画（如工作流编辑器、运行详情里操作后的 `render…()`）可逐个改成「仍在本页才 `refresh()`」。
- 回车保存后整页刷新会丢焦点，可在刷新后把焦点还给 `#ie-name` / `#ie-prompt`。
- 批量加标签弹窗的建议点了只填入不提交；新建触发器弹窗 `#tr-pf` 上边距仍待统一。

## 2026-12-05（续五）：操作的应答回来前离开，不再把刚去的页面重画（BUG，丢输入）

接上一轮后续想法「其它页面的类似直接重画可逐个改成『仍在本页才 refresh()』」。

- **问题**（Playwright，1024×655，在页面里把 `POST …/stop` 的应答延后 800ms 模拟远程 / 慢机）：运行详情点「停止」并确认后马上去「运行」列表，在搜索框输入 `Dai`：应答一到，`refresh()` 把运行列表整页软刷新，搜索框清空、焦点丢失，0/4（对照组不点停止直接去打字 4/4）。原因：大量操作在应答回来后直接调 `refresh()`，它重画的是「此刻地址」的页面，而不是发起操作的页面。慢的操作最容易撞上：扩展启用 / 安装审批 / 卸载 / 权限、触发器启停 / 测试 / 新建 / 删除、立即备份、能力回滚 / 停用 / 清理 / 卸载、技能清单保存、技能库应用 / 清缓存、任务批量操作及撤销、批量标签、任务表单保存、改密码 / 关两步验证、首页按钮运行。
- **改法**（无新限制、无新文案）：`page-lifecycle.js` 新增 `refreshHere()`：操作开始时取一次，记下当时的地址；返回的函数在应答回来时等按下结束（`afterPress`），只在地址仍相同时 `refresh()`。上述 26 处改用它；本来就先改地址（`location.hash = …`）或已有页面判断（`runTaskNow`、技能库扫描、任务页 / 技能页 `reload`）的地方不动。离开去的页面本来就是新加载的，不需要再刷。
- **前后对比**（同一演示数据）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 停止运行 → 立刻去「运行」列表搜索框打字 | 0/4（文字清空、失焦） | 4/4 |
| 对照：不停止直接去打字 | 4/4 | 4/4 |
| 停留在运行详情：停止后刷新 | 刷新 | 刷新（3/3，停止按钮消失） |

- **测试**：`internal/webui/late_refresh_test.go`：`TestRefreshHereOnlyWhileShown`（node：同地址刷新、离开 / `r12` 不刷新、按住期间不画抬起后画、地址在开始时取）、`TestLateActionsUseRefreshHere`（26 处旧写法不再出现、`refreshHere()` 至少 25 处）。改前两项均失败。`repository_ui_test.go` 的 node 上下文补上 `refreshHere` 桩。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` + `node --check` 通过。截图：`/workspace/tidebot-screens/2026-12-05-late-refresh-runs-search-graphite-zh-CN-1024x655.png`（停止后立刻去运行列表打字，应答回来后搜索框仍是 `Dai`、只多一个「已停止」toast）。
- **参考**：remix-run/react-router `packages/react-router/lib/router/router.ts`：导航时会中止旧位置上进行中的 loader / 重新验证，迟到的结果不会落到新位置上（只借思路，未复制代码）。
- **不是性能改动**（顺带少了一次多余的整页请求与重画）。

**心得**：`refresh()` 的含义是「重画现在的页面」，而操作的回调要的是「重画我发起操作的那个页面」；两者在应答迟到时不同。把「发起时的地址」在点击那一刻取下来（而不是在回调里取）是关键，否则判断永远为真。

**后续想法**：
- 新建 webhook 触发器的应答若在离开后才到，带 token 的一次性弹窗仍会弹在别的页面上（token 只显示一次，宁可弹出，暂不改），可考虑改成 toast 带「查看」入口。
- `plRedraw`（扩展已在别处卸载时）仍是直接刷新；能力来源面板、设置页 `setTimeout(refresh, 400)` 可同样排查。
- 回车保存后整页刷新会丢焦点；批量加标签弹窗的建议点了只填入不提交；新建触发器弹窗 `#tr-pf` 上边距仍待统一。

## 2026-12-05（续六）：设置页改币种 / 汇率后不再整页刷新，正在填的每日预算不丢（BUG，丢输入）

接上一轮后续想法「设置页 `setTimeout(refresh, 400)` 可同样排查」。

- **问题**（Playwright，1024×655，演示数据）：
  - 「设置 › 预算」改汇率后直接点「每日总预算」输入金额：保存应答回来 400ms 后整页 `refresh()`，输入框被重画，焦点丢失、打到一半的数字丢掉，0/4。
  - 改汇率后马上去「运行」列表在搜索框打字：400ms 后重画的是运行列表，搜索框失焦，0/4。
  - 另外「已保存」标记作为单独一行加在下拉框下面，整排输入框下移 25px（改前随整页刷新消失，所以只是短暂跳动；不整页刷新后会一直占位）。
- **改法**（无新限制、无新文案）：
  - 汇率 / 币种保存后不再整页刷新，改为 `api("/api/settings", { fresh: true })` 后 `fxRepaint` 就地更新：只改「每日总预算 (¥/$)」的符号和服务端已换算好的金额；页面已不在（`document.contains`）就什么都不做；正在编辑的预算框（有焦点且与上次保存值不同）保留你输入的内容，只换符号。
  - 预算保存成功后把 `defaultValue` 记为已保存值，用来区分「正在编辑」与「旧值」。
  - `savedMark`：宿主是竖排的 `.field` 时，标记放进标签行（`<span>` 里），不再另起一行。设置行（`.set-row`）不变。
- **前后对比**（同一演示数据）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 改汇率 → 点每日预算打字 | 0/4（失焦、丢字） | 4/4 |
| 改汇率 → 立刻去「运行」搜索框打字 | 0/4（运行列表被重画、失焦） | 4/4（无重画） |
| 保存后每日预算输入框位置 | 下移 25px（273→298） | 不动（273） |
| 切到 CNY / 切回 USD | 标签 ¥ / 金额 70；$ / 10 | 不变（就地更新） |
| 改汇率后再改预算并离开 | 已保存 | 已保存 |

- **测试**：`internal/webui/fx_inplace_test.go`：`TestFxRepaintInPlace`（node：换符号与换算后金额、只取全局日预算、有焦点未改动也更新、正在输入不覆盖、无预算为空、页面不在不动、空参数不抛错），`TestFxSaveNoPageRefresh`（不再 `setTimeout(refresh, 400)`、就地更新接线、保存后记 `defaultValue`），`TestSavedMarkInLabelLine`（`.field` 放进标签行且只加一次、`.set-row` 不变）。改前三项均失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` + `node --check` 通过。截图：`/workspace/tidebot-shots/2026-12-05-fx-inplace-graphite-zh-CN-1024x655.png`（切到人民币后「已保存」在标签行，预算标签变 ¥、金额就地换算为 36.5，输入框未移位）。
- **不是性能改动**（顺带少了一次整页请求与重画）。

**心得**：「保存后过一会儿整页刷新」是为了让少数依赖该设置的显示跟上，但整页刷新会波及用户此刻在做的一切；先找出真正依赖它的元素（这里只有一个标签和一个金额），就地更新更安全也更省。

**后续想法**：
- `plRedraw`（扩展已在别处卸载时）仍是直接 `swrClear()` + `refresh()`，可改成 `refreshHere` 风格。
- 新建 webhook 触发器的应答若在离开后才到，带 token 的弹窗仍会弹在别的页面上。
- 回车保存后整页刷新会丢焦点；批量加标签弹窗的建议点了只填入不提交；新建触发器弹窗 `#tr-pf` 上边距仍待统一。

## 2026-12-06：行内改名回车保存后焦点不丢、编辑框不再闪开又被抹掉（BUG，键盘不可用）

接上一轮后续想法「回车保存后整页刷新会丢焦点，可在刷新后把焦点还给 `#ie-name` / `#ie-prompt`」。

- **问题**（Playwright，1024×655，演示数据，任务页）：点任务名改名后按 Enter（提示词按 Ctrl+Enter）保存，1.5 秒后焦点在 `<body>`，再按 Enter / Tab 都没反应，名称 0/4、提示词 0/4。实测还发现两层原因：
  1. 输入框上的 Enter 没有 `stopPropagation`，同一个按键冒泡到标题 `#ie-name`，标题的 keydown 看到「不在编辑」就**立刻又打开了编辑框**（4/4）；随后保存应答回来软刷新，把这个刚打开的编辑框抹掉。
  2. 软刷新（`route(true)`）用 `innerHTML` 整页重画，原来有焦点的节点被移除，焦点落到 `<body>`；按 id 能找到的同一控件就在新页面上，却没人把焦点还回去。
- **改法**（无新限制、无新文案）：
  - `inlineEdit`：保存用的 Enter / Mod+Enter 也 `stopPropagation()`（Escape 早就这样做）。
  - `page-lifecycle.js` 新增 `softFocus()`：软刷新前取一次，记下有焦点的控件（id，或 `keepFocus` 用的 `data-pick` / `data-runnow` / `data-href`）；重画完成后，只在旧节点已被换掉、焦点落在 `<body>` 时，把焦点还给新页面上的同一控件（`preventScroll`），文本框文字没变时连光标位置一起还原。期间用户自己离开（节点仍在页面上时 blur）或焦点已到别的控件，就不动。Chrome 在 `innerHTML` 移除有焦点的节点时会先发 blur（此刻节点还连着），所以「是否主动离开」放到当前任务结束后再判断。
  - `route(soft)` 接上：仍是最新一次路由、地址没变才还焦点。所有软刷新（操作后的 `refresh()` / `refreshHere()`）一起受益。
- **前后对比**（同一演示数据，每项 4 次）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 改名 → Enter → 1.5s 后焦点在标题、再按 Enter 能重新编辑 | 0/4（焦点在 body） | 4/4 |
| 改提示词 → Ctrl+Enter → 同上 | 0/4 | 4/4 |
| Enter 保存后编辑框又被打开 | 4/4（随即被刷新抹掉） | 0/4 |
| 对照：改名后点空白处离开（blur 保存） | 焦点不在标题，已保存 | 不变 4/4（不会把焦点拉回） |

- **测试**：`internal/webui/soft_focus_test.go`：`TestSoftFocusBack`（node：按 id / `data-href` 还焦点、主动离开不拉回、焦点已在别的控件不抢、节点没被换掉不动、无 key 不动、新页面没有该控件不抛错、文本框光标还原）、`TestSoftRouteRestoresFocus`（`route` 接线且只在最新路由、同地址时还）、`TestInlineEditEnterStaysClosed`（node：Enter 保存后编辑框不再被打开）。改前三项均失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` + `node --check` 通过。截图：`/workspace/tidebot-shots/2026-12-06-inline-enter-focus-graphite-zh-CN-1024x655.png`（回车保存后标题保留焦点环、「已保存」toast）。
- **参考**：bigskysoftware/htmx `src/htmx.js` 的 swap：替换内容前记下 `document.activeElement` 及其 `selectionStart/End`，替换后若旧节点已不在文档里且有 id，就按 id 找到新节点重新聚焦并还原选区（只借思路，未复制代码）。
- **不是性能改动**。

**心得**：「保存后焦点回到原处」的代码（`el.focus()`）本身是对的，但被两个不相干的东西抵消：一个冒泡出去的同名按键，和一次随后到来的整页重画。键盘相关的 bug 要用真实按键序列测，只看 DOM 结果容易漏掉「打开又被抹掉」这种一闪而过的状态。

**后续想法**：
- 实时跟随（`liveFollow`）的重画用的是各页自己的 `keepFocus`，可以考虑也统一走 `softFocus`。
- `plRedraw`（扩展已在别处卸载时）仍是直接 `swrClear()` + `refresh()`，可改成 `refreshHere` 风格。
- 新建 webhook 触发器的应答若在离开后才到，带 token 的弹窗仍会弹在别的页面上；批量加标签弹窗的建议点了只填入不提交；新建触发器弹窗 `#tr-pf` 上边距仍待统一。

## 2026-12-06（续）：绑定已删除任务的按钮不再把任务「复活」运行；命令面板不再列出已删除任务（BUG，数据不一致 / 必败控件）

换个方向（前几轮都在 WebUI 焦点 / 重画），从「全局搜索」接口顺藤摸瓜查到按钮。

- **问题**（演示数据，删除「Clean Logs」任务后）：
  1. **按钮会运行已删除的任务**：「按钮」绑定任务时走 `startCapabilityButton`，它只 `GetTask` 不看状态，删除（归档）后的任务照样以它的目录、权限、费用跑起来（实测 `POST /api/buttons/clean-logs/run` → 202，运行列表多出一条「Clean Logs」运行、`task_deleted: true`）。「立即运行」/ 重跑 / agentctl / 触发器早就拒绝已删除任务，只漏了这条路径。
  2. 按钮页、首页「常用按钮」、命令面板、桌面托盘仍把这个按钮当可运行的；按钮页卡片上任务名显示成原始 id（`/api/tasks` 不含已删除任务）；编辑它时任务下拉框悄悄选中列表第一个任务，一保存就改绑了。
  3. Ctrl+K 搜「Clean」列出「任务 | Clean Logs | 已归档」和「立即运行任务：Clean Logs」（点了只能失败）。
  4. 命令面板「运行技能」一行的类别标签显示原始 key `pal.kind.run_skill`（中英都缺）。
- **改法**（无新限制）：
  - `startCapabilityButton`：任务不存在回 `ErrTaskNotFound`，已归档回 `ErrTaskArchived`，与 `startTaskAsync` 一致；`/api/buttons/{id}/run` 的错误走 `writeStartErr`，回 404 `task_deleted`（改前 500 英文原文），页面用 `startFail` 显示中英文案，并在原页面时软刷新。
  - `GET /api/buttons`、`/api/overview` 的按钮、`PUT` 的应答都带计算出来的 `task_deleted`（任务已归档或不存在）；只在读时算、不存库（`PUT` 解码到 `buttonDTO`，页面原样回传的字段被丢掉）。桌面托盘 `Buttons()` 不列这种按钮。
  - 按钮页：卡片图标置灰，底部写「任务已删除」（警示色，tooltip 说明），右侧「运行」换成「编辑」；点击 / Enter 打开编辑框而不是运行。编辑框里任务下拉框多一个选中且禁用的「（任务已删除，请重新选择）」，不选新任务就保存会提示「请选择一个任务」，不再悄悄改绑。
  - 首页常用按钮：置灰、副标题「任务已删除」，点击去「按钮」页。命令面板不列这种按钮。
  - `/api/search` 的任务只查 `status <> 'archived'`（参数化不变）。补上 `pal.kind.run_skill`。
- **前后对比**（同一演示数据）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 运行绑定已删除任务的按钮 | 202，已删除任务被运行 | 404 `task_deleted`，不产生运行 |
| 按钮页点该卡片 | 运行已删除任务 | 打开编辑框，0 次运行 |
| 编辑该按钮直接保存 | 悄悄改绑到第一个任务 | 提示「请选择一个任务」 |
| Ctrl+K 搜「Clean」 | 3 项（已归档任务、立即运行、运行按钮） | 0 项 |
| 「运行技能」行类别 | `pal.kind.run_skill` | 运行 / Run |

- **测试**：`internal/app/button_task_deleted_test.go`：`TestCapabilityButtonDeletedTask`（已删除 → `ErrTaskArchived` 且 0 次运行、任务仍归档；不存在 → `ErrTaskNotFound`；正常任务照跑）。`internal/webui/button_task_deleted_test.go`：`TestButtonOfDeletedTask`（GET / overview / PUT 应答的标记、标记不入库、托盘不列、运行 404 `task_deleted`、未知按钮 404、正常按钮 202）、`TestSearchSkipsDeletedTasks`（按名称、按 id 都搜不到已删除任务）、`TestButtonOfDeletedTaskUI`（面板过滤、`startFail`、卡片 / 首页 / 编辑框接线、CSS、命令面板每个 `kind` 在中英文件里都有 `pal.kind.*`）。改前四项均失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` + `node --check` 通过。Playwright 1024×655 实测上表各项。截图：`/workspace/tidebot-shots/2026-12-06-button-task-deleted-graphite-zh-CN-1024x655.png`。
- **不是性能改动**。

**心得**：「已删除任务不能再运行」这条规则已经在五六个入口各写了一遍，最后一个漏网的是按钮在接入能力包时新加的启动函数。规则散落在调用方时，新入口很容易漏；以后新增「按任务 id 启动」的路径，应先过 `startTaskAsync` 同款检查（或者把检查下沉到 `runTaskTriggerOn`）。另外 `T()` 找不到 key 时原样返回 key，`check-i18n.py` 只比两份文件的 key 集合，查不出「代码用了但两边都没有」的 key；这次在测试里按 `kind:` 枚举补了一处，可推广成通用检查。

**后续想法**：
- 把「任务已归档就拒绝」下沉到 `runTaskTriggerOn` 一处，各入口不再各写一遍（注意调度 / 策略重试路径的语义）。
- 绑定的技能被卸载后，按钮运行仍回 500 英文原文、页面也照常显示可运行；可同样标 `skill_missing`。
- 写一个通用的 i18n 用量检查：扫描 `T("…")` 字面量，确认两份语言文件都有。
- 命令面板还搜不到工作流和会话。

## 2026-12-06（续）：技能按钮的技能已不存在时不再 500；按钮页 / 首页 / 命令面板 / 托盘标为「技能已不存在」（BUG，必败控件 / 英文报错）

接上一轮的后续想法「绑定的技能被卸载后，按钮运行仍回 500 英文原文」。

- **问题**（演示数据：导入技能 pdf-tools，建「Fill PDF」技能按钮，再按扩展卸载的做法删掉该技能的 `skills` / `pointers` 行）：
  1. `POST /api/buttons/fill-pdf/run` → **500** `{"error":"skill skill_… or its selected version is unavailable: skill version not found"}`，页面只能弹英文原文。固定版本（`skill_version_id`）不存在时同样 500。
  2. 按钮页、首页常用按钮、命令面板、桌面托盘仍把它当可运行的；按钮页卡片的技能名显示原始 id。
  3. 编辑这个按钮：技能下拉框悄悄选中列表第一个技能，一保存就改绑；固定版本不存在时版本框悄悄显示「最新」，一保存就从固定版本变成跟随最新。
- **改法**（无新限制）：
  - `app.unknownSkill`：`skillstore.ErrSkillVersionNotFound` 包成 `webui.ErrUnknownSkill`（双 `%w`，原错误链保留），`startCapabilityButton` 与 `startQuickRunSkill` 的暂存失败都过一遍；`writeStartErr` 对 `ErrUnknownSkill` 回 404 `code: skill_missing`；`/api/runs/quick` 原有的 404 也带上同一 code。
  - `buttonViews` 多一个读时计算、不入库的 `skill_missing`：只看没绑任务的技能按钮（任务优先，与运行路径一致），用与 `ResolveBindings` 同样的规则（固定版本，或技能的 `current` 指针）一条参数化 SQL 判断；按 技能@版本 去重。`blocked()` 合并两种标记，托盘不列。
  - 页面：按钮页卡片、首页常用按钮复用上一轮的置灰样式，文案换成「技能已不存在」及对应 tooltip；命令面板不列；`startFail` 显示「这个技能（或所选版本）已不存在」，在原页面时软刷新。编辑框：技能不在列表时多一个选中且禁用的「（技能已不存在，请重新选择）」，固定版本不在列表时多一个「（所选版本已不存在，请重新选择）」（`data-lost`），不重选就保存分别提示「请选择一个技能」/「所选版本已不存在，请选择「最新」或别的版本」。
- **前后对比**（同一演示数据，改前用 HEAD 5396065 构建的 agentd 跑同一份数据库副本）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 运行技能已删除的按钮 | 500，英文原文 | 404 `skill_missing`，中英文案，0 次运行 |
| 运行固定版本不存在的按钮 | 500 | 404 `skill_missing` |
| `GET /api/buttons` 标记 | 无 | `skill_missing: true`（仅这两个） |
| 按钮页点该卡片 | 运行失败 | 打开编辑框 |
| 编辑后直接保存 | 悄悄改绑第一个技能 / 固定版本变跟随最新 | 提示重选，不保存；改选「最新」后保存，标记消失 |
| 正常技能按钮 | 202 | 202（不变） |

- **测试**：`internal/app/button_skill_missing_test.go`：`TestSkillButtonMissingSkill`（已删除技能 / 未知 id / 不存在的固定版本，两条启动路径都回 `ErrUnknownSkill`、0 次运行、不留暂存目录；无关错误不被误标；存在的技能跟随 / 固定版本照跑）。`internal/webui/button_skill_missing_test.go`：`TestButtonOfMissingSkill`（GET / overview / PUT 应答的标记、标记不入库、托盘不列、三种失效按钮运行 404 `skill_missing`、正常按钮 202、任务按钮不看技能）、`TestButtonOfMissingSkillUI`（接线与中英文案）。改前两个后端测试均失败。`TestButtonOfDeletedTaskUI` 的字符串断言随合并后的写法更新。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` + `node --check` 通过。Playwright（系统 Chrome）1024×655 中英文实测上表。截图：`/workspace/tidebot-shots/2026-12-06-button-skill-missing-graphite-zh-CN-1024x655.png`（卡片 tooltip）、`…-editor-graphite-zh-CN-1024x655.png`（编辑框保存被拦下）。
- **不是性能改动**。

**心得**：「技能不存在」在 `skillstore` 里早有哨兵错误（`ErrSkillVersionNotFound`），`/api/runs/quick` 也早有 `ErrUnknownSkill` → 404，只是按钮这两条启动路径没把前者翻译成后者。错误分类放在各入口时，新入口最容易漏的就是这种「翻译一层」；下一步可以让 `stageSkills` 自己返回 `ErrUnknownSkill`，所有暂存技能的入口一起受益（需核对任务 / 工作流节点 / 会话的现有错误码不被改变）。

**后续想法**：
- 错误 toast 常驻右下角，在 1024×655 下正好盖住弹窗的「保存」按钮（本轮实测：提示「请选择一个技能」后，点保存被 toast 挡住，须先关掉 toast）；所有弹窗里的校验提示都受影响，可考虑弹窗打开时 toast 上移、或校验提示就地显示在字段下。
- `stageSkills` 统一返回 `ErrUnknownSkill`（见心得）；任务 / 工作流节点绑定的技能被卸载后，任务页是否也该标出来，待查。

## 2026-12-06（续）：弹窗里的错误不再浮在右下角挡住「保存」（BUG，控件被挡 / 不可用）

接上一轮的后续想法「错误 toast 常驻右下角，在 1024×655 下正好盖住弹窗的『保存』按钮」。

- **问题**：错误 toast 不会自动消失，固定在右下角（z-index 高于弹窗）。1024×655 下弹窗几乎占满高度，底部按钮行正好在 toast 下面。实测「新建按钮」只填名称点「保存」→ 提示「请先填写提示词。」；补上提示词再点「保存」，点击落在 toast 上，弹窗不保存，必须先找到 toast 的 × 关掉。所有在弹窗里用 `toast(…, true)` / `fail` 报错的表单都一样（22 处校验提示，外加服务端报错）。
- **改法**（不加任何限制）：`toast` 在有弹窗打开、且是错误（非撤销类）时，改为调用 `modalErr`：把错误放进弹窗最后一个 `.actions`（即底部按钮行）的最前面，左侧红字 + 图标，`role="alert"`，最多两行、全文在 tooltip。同一弹窗再报错替换旧的一条；用户再编辑表单（`input` / `change`）即清除。没有可见按钮行（放弃编辑确认条正显示、按钮行隐藏）时照旧浮出；报错后弹窗立刻被关掉（`fail(e); close()`）时，下一拍检测到弹窗已不在文档里，改为浮出，不会丢消息。断网提示加 `float` 参数始终浮出（它要在弹窗关掉后继续显示到恢复连接）。成功 / 撤销类 toast 不变。
- **前后对比**（演示数据，Playwright 系统 Chrome 1024×655，各 4 次；改前用 HEAD 890485a 构建）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 报错后「保存」中心点被遮挡（zh-CN / en） | 4/4 / 4/4 | 0/4 / 0/4 |
| 补好提示词后再点「保存」能保存（zh-CN / en） | 0/4 / 0/4（点击被 toast 拦截） | 4/4 / 4/4 |
| 报错出现时按钮行高度 | — | 72px → 72px，不跳动 |
| 浮出的 toast 数 | 1 | 0 |

- **测试**：`internal/webui/modal_err_test.go`：`TestModalErrInline`（node：无弹窗照旧浮出；弹窗内错误放在按钮行最前、`role=alert`、tooltip 全文；再报错替换；`input` / `change` 清除；返回的关闭函数可移除；成功 / 撤销 / `float` 仍浮出；放弃确认条或按钮行隐藏时浮出；报错后弹窗立即关闭则改为浮出）、`TestModalErrWiring`（断网提示带 `float`、样式）。去掉接线后两项均失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` + `node --check` 通过。石墨 / 潮汐 / 午夜与 en 实测颜色可读、无横向滚动。截图：`/workspace/tidebot-shots/2026-12-06-modal-error-inline-{graphite,tide,midnight}-zh-CN-1024x655.png`、`…-graphite-en-1024x655.png`。
- **不是性能改动**。

**心得**：「错误常驻、等用户关」本来是为了不让人错过错误，但常驻的浮层只要叠在操作区上，就从提示变成了障碍。放错误的位置应跟着「用户此刻在看哪里」走：弹窗打开时就放进弹窗。统一在 `toast` 一处分流，比去改 22 处调用点省事也不易漏；但要留出口（断网提示、弹窗随即关闭）以免消息被弹窗一起带走。

**后续想法**：
- 能定位到字段的校验（如「请先填写提示词」）可以进一步标在字段下并聚焦该字段（`aria-invalid`）。
- 弹窗外的页面级错误 toast 是否也该在一段时间后淡出或可堆叠收起，待观察。

## 2026-12-07 07:55 Asia/Shanghai：绑定的技能已不存在时，任务「立即运行」回 404 skill_missing（BUG，报错不可读）

接 2026-12-06 技能按钮那一轮的后续想法「`stageSkills` 统一返回 `ErrUnknownSkill`；任务绑定的技能被卸载后待查」。

- **问题**：任务绑定的技能随扩展卸载被删掉，或固定的版本已不存在时，任务页 / 列表的「立即运行」、运行页「再跑一次」、首页 / 托盘绑定该任务的按钮都回 500（重跑 400），toast 是英文原文 `stage skills: skill skill_… or its selected version is unavailable: skill version not found`。前端 `startFail` 早就会翻译 `skill_missing`，只是任务这条启动路径（`runTaskTriggerOn` 暂存技能）没把 `skillstore.ErrSkillVersionNotFound` 翻成 `webui.ErrUnknownSkill`。
- **改法**（不加任何限制）：`runTaskTriggerOn` 暂存技能失败时经过已有的 `unknownSkill` 包一层，`writeStartErr` 统一回 404 `code=skill_missing`，界面显示中英文案「这个技能（或所选版本）已不存在，不能运行。」。其他错误原样返回；仍在建运行行之前拒绝，0 次运行、不留暂存目录。定时运行同一路径，错误文本多了前缀，`policy.Classify` 仍归为 unknown（不重试），行为不变。

| 场景 | 改前 | 改后 |
|---|---|---|
| 「立即运行」绑定已删技能的任务 | 500，英文原文 | 404 `skill_missing`，中英文案 |
| 固定版本不存在 | 500 | 404 `skill_missing` |
| 两个技能其一已删 | 500 | 404 `skill_missing` |
| 「再跑一次」上述任务的旧运行 | 400，英文原文 | 404 `skill_missing` |
| 创建的运行 / 残留暂存目录 | 0 / 0 | 0 / 0 |
| 技能正常的任务 | 202 | 202（不变） |

- **测试**：`internal/app/task_skill_missing_test.go` 的 `TestTaskRunMissingSkill`（已删技能、丢失的固定版本、两个技能其一已删都回 `ErrUnknownSkill`，0 次运行、无暂存目录残留；正常技能照跑）。改前 3 个子场景全部失败。`TestStartErrTaskCodes` 增加包了一层的 `ErrUnknownSkill` → 404 `skill_missing`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是 UI 改动**（文案已有），**不是性能改动**。

**心得**：错误分类放在各入口时，「翻译一层」最容易漏。这次只补了任务入口；工作流节点暂存失败记在工作流运行里，会话 / 依赖检查 / 技能组合评测各有自己的错误路径，没有一并改，以免改变它们现有的错误码。

**后续想法**：
- 任务页 / 任务列表能否像按钮页一样提前标出「绑定的技能已不存在」（`GET /api/tasks` 带 `skill_missing`），点「立即运行」前就提示去编辑重选技能。
- 定时运行遇到技能缺失目前算作一次 unknown 失败、累计触发熔断后暂停，暂停原因显示为 unknown；可以加 `skill_missing` 分类，让暂停原因说清楚。

## 2026-12-06 21:50 Pacific/Honolulu (HST)：失败分类不再把 id / 数字里碰巧出现的 500 / 401 / 429 / 529 当成状态码（BUG，误重试 / 误报暂停原因）

接上一轮的后续想法「定时运行遇到技能缺失，暂停原因显示为 unknown」。查 `policy.Classify` 时发现它用子串匹配状态码：`500`、`502`、`503`、`401`、`429`、`529`、`eof` 出现在消息任意位置都算。

- **问题**：tidebot 的 id 是十六进制（`skill_18f3c500ab…`），错误消息里常带 id、路径、数量。实测 10 万条随机技能 id 的「技能已不存在」错误：**2417 条（2.4%）被判为可重试**（server_error 1466、overloaded 478、rate_limit 473），另有 465 条判为 authentication_failed。后果：定时任务对一个永远不会成功的错误按 1 分钟 / 5 分钟退避重试；熔断暂停后暂停原因显示成「服务端错误 / 认证失败」，误导用户去查供应商或 API Key；工作流节点同样按 `Classify` 决定是否重试；运行错误的界面文案（`explainClassified`）也会贴错标签。普通文本也中招：「wrote 1500 lines」→ server_error，「exit status 1 after 4012 ms」→ authentication_failed（本应 process_exit），「thereof」→ network。
- **改法**（不加任何限制，只改分类）：新增 `hasToken`，状态码和 `eof` 只在作为整词出现时才算：前后不能紧挨字母、数字或 `_`，也不能是小数的一部分（`1.500`、`2.503.1`）。`API Error: 500 {…}`、`HTTP 502`、`status 503.`、`(500)`、`429 Too Many Requests`、`unexpected EOF`、`io.EOF` 照旧识别。其余关键字（rate_limit、overloaded、connection…）不变。
- **前后对比**（10 万条随机 id 的技能缺失错误）：

| 指标 | 改前 | 改后 |
|---|---|---|
| 判为可重试 | 2417（2.4%） | 0 |
| 判为非 unknown | 2882（2.9%） | 0 |
| 真实状态码样例识别 | 10/10 | 10/10 |

- **测试**：`internal/policy/classify_token_test.go`：`TestClassifyStatusCodeTokens`（真实状态码 / EOF 样例仍识别；id、数量、小数、版本号、`thereof` 不再误判；`exit status 1 after 4012 ms` 归 process_exit），`TestClassifyRandomIDsStayUnknown`（2 万条随机 id 全部 unknown、不重试）。改前两项均失败（9 个样例 + 随机 id）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是 UI 改动**，**不是性能改动**。

**心得**：用子串匹配短数字做分类，在 id 是十六进制的系统里必然撞车，概率还不低（每个三位码约 0.7%）。凡是靠关键字识别错误的地方，短关键字都应按整词匹配；更好的是让源头带上结构化的类别（哨兵错误 / code），字符串匹配只兜底。

**后续想法**：
- 给 `Classify` 加 `skill_missing` 等由哨兵错误决定的类别（调用方传 `error` 而不只是字符串），让熔断暂停原因说清楚「技能已不存在」。
- `strings.Contains(m, "signal")`、`"connection"`、`"timeout"` 仍是子串匹配，可能被提示词 / 输出原文误触，可同样审一遍。

## 2026-12-07 02:30 Pacific/Honolulu (HST)：定时任务的技能已不存在时，第一次触发就暂停并说清原因（BUG，静默失败 / 暂停原因误导）

接上一轮的后续想法「给 `Classify` 加 `skill_missing` 类别，让熔断暂停原因说清楚『技能已不存在』」。

- **问题**：任务绑定的技能随扩展卸载（或固定版本不存在）后，定时运行在建运行行之前就被拒绝（上上轮改成 `ErrUnknownSkill`），所以「运行」页一条失败记录都没有。熔断按普通失败计数：前两次触发静默失败，第三次才暂停，原因显示「连续失败 3 次（其他错误）」，通知正文是英文类名 `unknown`；暂停提示里的「查看失败运行」链接打开的是空列表。这个错误永远不会自己好，等三次只是白白错过三次计划。
- **改法**（不加任何限制）：`runWithPolicy` 遇到 `webui.ErrUnknownSkill` 不再重试、不等熔断，直接以新的暂停原因 `skill`（`tasksvc.PauseSkill`）暂停，仍记一次失败；「恢复」照旧清零计数，下次触发若技能仍缺失会再次暂停。复用 `breaker_tripped` 事件（通知分组、紧急程度不变），`Detail=skill_missing` 时消息键改为 `skill_paused`，标题 / 正文为中英文案。界面：状态胶囊「技能缺失暂停」、tooltip 说明时间、暂停提示条说明原因并带「编辑任务」按钮（直接打开编辑框改选技能，不再链到空的失败列表）。`policy.Classify` 新增 `skill_missing`（不重试），只认 tidebot 自己的哨兵文案 `skill not found` / `skill version not found`，放在最后，供应商文案优先。
- **前后对比**（测试内实测：任务绑定的技能被删，逐次调用定时路径 `runWithPolicy`）：

| 指标 | 改前 | 改后 |
|---|---|---|
| 暂停前的定时触发次数 | 3 | 1 |
| 暂停原因 | breaker / `unknown`（「其他错误」） | `skill`（「技能缺失暂停」） |
| 通知 | 「连续失败已暂停」+ 正文 `unknown` | 「技能已不存在，已暂停」+ 说明 |
| 提示条的操作 | 查看失败运行（空列表） | 编辑任务（打开编辑框） |
| 产生的运行行 | 0 | 0 |

- **测试**：`internal/app/task_skill_pause_test.go` 的 `TestScheduledTaskMissingSkillPauses`（一次触发即以 `skill` 暂停、0 次运行、事件与 `skill_paused` 消息、恢复后再触发再次暂停），改前失败（触发后仍 active）。`internal/policy/classify_token_test.go` 新增 `TestClassifySkillMissing`，随机 id 用例改为期望 `skill_missing`。`TestPauseReasonUI` 补新暂停类型、按钮接线与中英文案。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` + `node --check` 通过。Playwright（系统 Chrome）1024×655 石墨 / 潮汐 / 午夜 zh-CN 与石墨 en：无横向滚动，「编辑任务」打开编辑框。截图：`/workspace/tidebot-shots/2026-12-07-task-skill-paused-{graphite,tide,midnight}-zh-CN-1024x655.png`、`…-graphite-en-1024x655.png`。
- **不是性能改动**。

**心得**：熔断的「连续 N 次」是给可能自愈的错误留余地；对确定不会自愈、而且不留运行记录的错误（配置缺失），等 N 次只会让失败更隐蔽。按哨兵错误（`errors.Is`）分流比字符串分类可靠，字符串分类只给历史数据和工作流节点兜底。

**后续想法**：
- 现有熔断通知正文直接是类名（`unknown`、`rate_limit`），通知中心 / 渠道应显示本地化的类别文案。
- 工作流节点的技能缺失目前在节点上报错，工作流（或触发它的任务）是否也该同样提前暂停，待查。
- 任务列表 / 任务页在未运行前就标出「绑定的技能已不存在」（`GET /api/tasks` 带标记），与按钮页一致。

## 2026-12-07 06:20 Pacific/Honolulu (HST)：熔断暂停通知正文不再是类名 `rate_limit` / `unknown`（BUG，通知不可读）

接上一轮的后续想法「现有熔断通知正文直接是类名，通知中心 / 渠道应显示本地化的类别文案」。

- **问题**：任务连续失败被熔断暂停时，`breaker_tripped` 通知的正文就是 `policy.Classify` 的类名：铃铛里写「连续失败已暂停：Sync Issues / rate_limit」，邮件、聊天机器人、托盘同样只收到 `rate_limit`、`unknown`、`authentication_failed`，中文界面也是英文类名，也没说怎么恢复。任务页的暂停提示早就用 `pz.cls.*` 显示「请求过于频繁」，同一件事两处说法不一致。
- **改法**（不加任何限制，只改文案）：后端 `EventToMessage` 用新的 `notify.breaker_body` +`notify.cls.<类>`（中英，与 WebUI `pz.cls.*` 同一套词；未知类归「其他错误」）生成正文：「最近一次错误：请求过于频繁。修好后在任务页点「恢复」，失败计数会清零。」；`params.detail` 仍存原类名，WebUI 的 `notifText` 用已有的 `pauseClass` 按查看者语言渲染 `ntf.breaker_tripped.b`（`{c}`）。已存的旧通知（params 里只有类名）也会按新文案显示。

| 场景 | 改前正文 | 改后正文 |
|---|---|---|
| 铃铛（zh-CN），rate_limit | `rate_limit` | 最近一次错误：请求过于频繁。修好后在任务页点「恢复」… |
| 渠道 / 托盘（en），unknown | `unknown` | Last error: other error. Fix it, then click Resume… |
| 未登记的类名 | 原样类名 | 「其他错误」 |

- **测试**：`internal/app/breaker_notice_test.go`：`TestBreakerNoticeNamesClass`（中英各 4 个类，正文含类别文案、不含类名，改前 8 项全部失败）；`TestBreakerClassWordsCoverClassify`（`Classify` 能返回的每个类、WebUI 的每个 `pz.cls.*` 在两种语言都有 `notify.cls.*`，WebUI 正文用 `{c}`）。`internal/webui/pause_reason_test.go` 新增 `TestBreakerNoticeBellWords`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check`、`node --check` 通过。Playwright（系统 Chrome）1024×655 石墨 zh-CN / en：铃铛里显示新文案，无横向滚动。截图：`/workspace/tidebot-shots/2026-12-07-breaker-notice-graphite-{zh-CN,en}-1024x655.png`。
- **不是性能改动**。

**心得**：「把机器值放进 detail、界面再翻译」只在界面那一端成立；同一条消息还会走渠道、托盘这些没有前端翻译的出口，所以服务端生成的正文也必须是人话。两套词表（Go `notify.cls.*` 与 WebUI `pz.cls.*`）用测试锁住一致，比只靠人记更稳。

**后续想法**：
- 熔断通知可带上最近一次失败的运行 id（params.run），铃铛点开直接到那次运行。
- `run_failed` 通知正文仍是错误原文，可考虑前面加一句分类文案。

## 2026-12-07 09:58 Pacific/Honolulu (HST)：技能说明超出上下文上限不再显示成「预算不足」；`dangerously…` 选项名不再算「危险操作被拦截」（BUG，报错误导）

接 2026-12-06 那一轮的后续想法「`Classify` 里其余子串匹配可能误触，可同样审一遍」。

- **问题**：`policy.Classify` 只要消息里有 `budget` 就归为 `budget`。tidebot 自己在技能 / 插件说明放不进模型上下文时拒绝运行，文案是 `skill instructions exceed the 256 KiB context budget …`（`skillstage.go`、`skillpkg`、`contextplan`），于是「立即运行」的 toast、运行 / 工作流节点的错误说明显示「预算不足。」，定时任务熔断暂停的原因也是「预算不足」，把人引去看花费设置——和「先不设限」的产品模型直接矛盾（明明没有设任何金额上限）。能力依赖解析的 `search budget` / `metadata budget` 同样被当成钱。另外 `danger_blocked` 用子串匹配 `dangerous`，Claude Code 的报错里出现 `--dangerously-skip-permissions`（例如 Docker 里以 root 运行时的拒绝）或 `dangerouslyDisableSandbox` 就显示「危险操作已被拦截」，真正原因被掩盖。
- **改法**（不加任何限制，只改分类与文案）：新增类别 `context_too_large`（不重试），认 `context budget` / `instructions exceed`，排在 `budget` 之前；`budget` 只认花费类（忽略 `search budget`、`metadata budget` 这两个内部工作量上限）；`dangerous` 改用已有的整词匹配 `hasToken`。中英文案：`pz.cls.*` / `notify.cls.*`「技能说明超出上下文上限」，`wfe.run_context_too_large`「技能说明太长，超出上下文上限（没有截断）。请精简 SKILL.md 或拆分技能；旧版 Claude Code 的上限更小，可先升级。」；`classifiedRunCodes` 补上新码。旧运行记录不用迁移，按新分类显示。
- **前后对比**（测试里的 9 条真实文案）：

| 消息 | 改前 | 改后 |
|---|---|---|
| 技能 / 插件说明超出 256 KiB 上下文（4 条）、旧版 Claude 上限（1 条） | budget「预算不足」×4、unknown ×1 | context_too_large（不重试） |
| `search budget` / `metadata budget exceeded` | budget | unknown（原文） |
| `--dangerously-skip-permissions …: exit status 1`、`dangerouslyDisableSandbox …` | danger_blocked | process_exit |
| 花费预算（daily / workflow / cost / evaluation） | budget | budget（不变） |

- **测试**：`internal/policy/classify_context_test.go`（`TestClassifyContextTooLarge`、`TestClassifyMoneyBudgetOnly`、`TestClassifyDangerousWord`，改前 9 个用例失败）；`errinfo_test.go` 补 `run_context_too_large` 的识别、覆盖表和页面中文文案；`TestBreakerClassWordsCoverClassify` 补样例。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **不是性能改动**；界面只换了错误文案，未截图。

**心得**：分类关键字是英文普通词时（budget、signal、connection），要先问「tidebot 自己的消息里这个词还有什么意思」——这次的误判全部来自 tidebot 自己的文案，而不是供应商。

**后续想法**：
- `signal`、`connection`、`timeout` 仍是子串匹配，Claude 的 `is_error` 结果文本若含这些词会被判为可重试，可按同样方式收紧。
- 上下文超限和技能缺失一样永远不会自愈，定时任务可以第一次就暂停并给「编辑技能」入口，而不是等熔断三次。

## 2026-12-07 13:52 Pacific/Honolulu (HST)：定时运行到了设定的最长时长不再被当成「网络或超时」自动重试（BUG，绕过用户设的时长上限、多花钱）

接上一轮的后续想法「`signal`、`connection`、`timeout` 仍是子串匹配，可按同样方式收紧」——审 `timeout` 时发现 tidebot 自己的文案被误判。

- **问题**：工作流任务设了「最长时长」（可选上限）后跑满，`runTaskWorkflow` 返回 `workflow run …: task timeout (30 min)`；工作流自己的 `timeout_minutes` 跑满时是 `workflow timeout`。两者都含 `timeout`，被 `policy.Classify` 归为 `network`（可重试），定时运行于是按 `RetryMax`（默认 2）再跑两遍：一次触发跑 3 × 30 分钟、花 3 倍的钱，用户设的上限形同虚设；界面错误说明也写「网络异常或超时，稍后重试」。普通技能任务超时（`context deadline exceeded`）反而不重试，两种任务行为不一致。另外 Claude Code 自己的 `API Error: Request timed out.` 不含 `timeout`，被归为「其他错误」、不重试，和「网络或超时」的说法相反。
- **改法**（不加任何限制，只改分类与文案）：新增类别 `time_limit`（不重试），只认 tidebot 自己的文案：`…: task timeout (N min)`、`workflow timeout`（整条或 `: workflow timeout` 结尾）、整条 `context deadline exceeded` / `run timed out`；文案抽成 `policy.TaskTimeoutMsg` / `WorkflowTimeoutMsg`，`runTaskWorkflow`（新 `taskTimeoutError`）和工作流引擎共用。HTTP 客户端的 `… context deadline exceeded (Client.Timeout …)`、`i/o timeout`、供应商超时仍是 `network`；`request timed out` 补进 `network`（可重试）。中英文案：`pz.cls.*` / `notify.cls.*`「超出设定的最长运行时长」，`wfe.run_time_limit`「运行到了你设定的最长时长，已停止，不会自动重试。需要更久可在任务设置里调大最长时长或改为不限。」；`classifiedRunCodes` 补新码。熔断仍照常计一次失败。
- **前后对比**（`TestScheduledTimeLimitNotRetried`：定时路径 `runWithPolicy`，运行以 `task timeout (30 min)` 结束，默认 RetryMax=2）：

| 指标 | 改前 | 改后 |
|---|---|---|
| 一次定时触发产生的运行 | 3 | 1 |
| 设 30 分钟上限时实际最长占用 | 约 90 分钟（3 倍花费） | 30 分钟 |
| 分类 / 说明 | network「网络异常或超时，稍后重试」 | time_limit「运行到了你设定的最长时长…」 |
| `API Error: Request timed out.` | unknown，不重试 | network，重试 |

- **测试**：`internal/policy/classify_timelimit_test.go`（`TestClassifyOwnTimeLimit`、`TestClassifyProviderTimeoutStillNetwork`，改前 6 个用例失败）；`internal/app/time_limit_retry_test.go`（改前 3 次运行）；`errinfo_test.go` 补 `run_time_limit` 识别、覆盖表与中文文案，`Request timed out` 归 `run_network`；`TestBreakerClassWordsCoverClassify` 补样例。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **不是性能改动**；界面只换了错误 / 暂停原因文案，未截图。

**心得**：「可重试」类别里的关键词如果也出现在 tidebot 自己的限制文案里，重试就会把用户的上限乘以 (1+RetryMax)。凡是用户主动设的上限（时长、预算），触发后的错误都应有独立且不重试的类别。

**后续想法**：
- 熔断对 `time_limit` 是否也该第一次就提示「上限可能太小」（而不是连续 3 次才暂停），可观察真实使用再定。
- `connection`、`signal` 仍是子串匹配（如 `signal: killed` 之外的普通词），可继续收紧为整词。
- 工作流节点的子运行超时（全局 default_timeout）在节点上也归 `time_limit`，节点详情可显示上限分钟数。

## 2026-12-07 11:56 Pacific/Honolulu (HST)：订阅用量用完 / 账户余额不足的定时运行不再当成「进程异常退出」重试（BUG，资源浪费 / 暂停原因误导）

接上一轮的后续想法「`signal`、`connection` 等仍是子串匹配，可继续审」。审 `policy.Classify` 的输入时发现更直接的问题：失败运行交给分类的是 `<Claude 的结果文本>: exit status 1`（`runTaskTriggerOn` 把 `ErrorMessage` 拼在退出码前面）。Claude Code 自己的几类「账户 / 额度」报错都没有对应关键字，于是一路落到最后的 `exit status` → `process_exit`（可重试）。

- **问题**：
  - 订阅时段 / 每周额度用完（Claude Code 2.1.301 的原文：`You've hit your limit · resets 5pm (…)`、`Usage limit reached · limit resets …`、旧版 `Claude AI usage limit reached|<epoch>`）：定时任务按 1 分钟 / 5 分钟退避重试 2 次，额度要几小时后才重置，必然再失败；连续三次触发后熔断暂停，原因写「进程异常退出」。运行页 / 工作流节点的错误说明同样是「进程异常退出。」，看不出是额度问题。
  - 账户没钱（`Credit balance is too low`、`You've hit your monthly spend limit`、`You're out of extra usage`）：同样被重试、归为进程退出；`You've hit your team's shared budget` 因含 `budget` 被归为 tidebot 自己的「预算不足」，把人引去看花费设置——而用户根本没设预算（与「先不设限」矛盾）。
- **改法**（只改分类，不加任何限制）：
  - 新增 `usage_limit` 类别（不重试），只认 Claude Code 的固定说法（`usage limit reached`、`weekly / session limit reached`、`you've hit your limit / session / weekly / fast / opus / sonnet limit`，兼容弯引号），不碰单独的 `limit`（上下文、输出、tidebot 自己的上限）。
  - `providerBilling` 在 `moneyBudget` 之前判断服务商账户余额类说法，归 `billing_error`（不重试）。真正的 429 / `rate_limit_error` 仍是 `rate_limit` 可重试；tidebot 自己的预算文案仍是 `budget`。
  - 文案：`notify.cls.usage_limit` / `pz.cls.usage_limit`「服务商用量已达上限」，`wfe.run_usage_limit` 说明不会自动重试、额度重置后再运行，并附「服务商原文」（`explainClassified` 对该类带 `detail`：第一行、去掉 `: exit status N`、最多 200 字），保留重置时间。
- **前后对比**（mock Claude 以真实原文 exit 1，默认 RetryMax=2）：

| 指标 | 改前 | 改后 |
|---|---|---|
| 一次定时触发启动的运行（用量用完） | 3 | 1 |
| 一次定时触发启动的运行（余额不足） | 3 | 1 |
| 暂停原因 / 错误说明（用量用完） | 进程异常退出 | 服务商用量已达上限 + 原文（含重置时间） |
| `team's shared budget` | 预算不足（tidebot 预算） | 账户额度或计费问题 |

- **测试**：`internal/policy/classify_usage_test.go`（7 条用量原文、4 条余额原文；429 / tidebot 预算 / 普通 exit / `context limit reached` 不受影响，改前 11 条失败）；`internal/app/usage_limit_retry_test.go`（改前两种原文都跑 3 次，改后 1 次、失败计数 1）；`errinfo_test.go` 补 `run_usage_limit` 覆盖、原文保留与截断、中文渲染；`TestBreakerClassWordsCoverClassify` 补样例。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **不是 UI 布局改动**（只加了错误 / 暂停原因文案），未截图；**不是性能改动**。

**心得**：tidebot 把结果文本和退出码拼在一起再分类，最末尾的 `exit status` 兜底会吞掉所有「没认出来」的服务商报错，而且兜底类别是可重试的。新增服务商说法时要从真实二进制里取原文（`strings` 查 Claude Code 可执行文件），而不是凭印象。

**后续想法**：
- 用量用完时熔断仍会在连续三次触发后暂停任务；更贴合「先不设限」的做法可能是不计入熔断、等到原文里的重置时间后自动恢复（需解析各种重置时间格式，先观察）。
- `Prompt is too long`（对话超出上下文）目前仍归 `process_exit` 并重试，可考虑单独类别（与技能说明过长的 `context_too_large` 文案不同）。
- Kimi Coding Plan 等其它服务商的额度用完说法可收集后补进 `usageLimit`。

## 2026-12-07 21:54 Pacific/Honolulu (HST)：对话超出模型上下文（Prompt is too long）的定时运行不再当成「进程异常退出」重试（BUG，资源浪费 / 暂停原因误导）

接上一轮的后续想法「`Prompt is too long` 仍归 `process_exit` 并重试」。从本机 Claude Code 可执行文件里取原文（`strings` 可见 `Prompt is too long`、`Prompt is too long · automatic compaction failed`、API 的 `prompt is too long: N tokens > M maximum`）。

- **问题**：运行中对话超过模型上下文、Claude Code 自动压缩也失败时，结果文本是 `Prompt is too long`，tidebot 拼上退出码成 `Prompt is too long: exit status 1`，被 `policy.Classify` 兜底归为 `process_exit`（可重试）。定时任务于是在 1 分钟 / 5 分钟后从同样的提示词再跑两遍，几乎必然再次撑满上下文；而这类运行恰恰是最贵的（每次都接近整窗输入 token）。连续三次后熔断暂停，原因写「进程异常退出」，运行页说明也只有「进程异常退出。」。API 原样报错（`invalid_request_error … prompt is too long`）虽不重试，但说明是笼统的「请求无效」。
- **改法**（只改分类与文案，不加任何限制）：新增 `prompt_too_long` 类别（不重试），只认服务商说法：`prompt is too long`、Bedrock 的 `input is too long for requested model`、OpenAI 兼容的 `context_length_exceeded`、Moonshot 的 `exceeded model token limit`；排在 `invalid_request` 之前。tidebot 自己的技能说明超限仍是 `context_too_large`。文案 `notify.cls.*` / `pz.cls.*`「对话超出模型上下文上限」；`wfe.run_prompt_too_long` 说明不会自动重试、建议分步处理 / 少读大文件 / 换大上下文模型，并附「服务商原文」（API JSON 报错只取 `prompt is too long: N tokens > M maximum` 一段）。
- **前后对比**（`TestScheduledPromptTooLongNotRetried`：mock Claude 以 `Prompt is too long` exit 1，定时路径，默认 RetryMax=2）：

| 指标 | 改前 | 改后 |
|---|---|---|
| 一次定时触发启动的运行 | 3 | 1 |
| 暂停原因 / 错误说明 | 进程异常退出 | 对话超出模型上下文上限 + 原文 |
| API `invalid_request_error … prompt is too long` 的说明 | 请求无效。 | 同上（附 token 数） |

- **测试**：`internal/policy/classify_prompt_test.go`（6 条原文；`context budget`、`max_tokens: … > …`、普通 exit 不受影响）；`internal/app/prompt_too_long_retry_test.go`（改前 3 次运行，改后 1 次、失败计数 1）；`errinfo_test.go` 补覆盖表、`TestErrInfoPromptTooLongDetail`、中文渲染；`TestBreakerClassWordsCoverClassify` 补样例。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **不是 UI 布局改动**（只加错误 / 暂停原因文案），未截图；**不是性能改动**。

**心得**：`exit status` 兜底是可重试的，所以每一种「同样输入必然再失败」的服务商报错都要有自己的不重试类别；取原文要从真实二进制里查，各家服务商对「上下文超限」的说法差别很大。

**后续想法**：
- 会话（草稿调优）里遇到 `prompt_too_long` 时可直接提示「开新会话」或缩短输入，而不是只显示原文。
- `connection`、`signal` 仍是子串匹配，可继续收紧为整词（上一轮的想法仍未做）。
- 熔断对 `prompt_too_long` / `time_limit` 这类「每次都会一样」的失败，可考虑第一次就提示而不是等三次。

## 2026-12-08 01:58 Pacific/Honolulu (HST)：铃铛里的「连续失败已暂停」「技能缺失暂停」能点开任务页去恢复；暂停通知归入「失败」（BUG，通知让人去点「恢复」却没有入口）

接 2026-12-07 熔断通知一轮的后续想法「铃铛点开直接到那次运行」。实际看下来更缺的是任务页：暂停通知的正文写「修好后在任务页点『恢复』」，可铃铛里这一行是死的，不能点。

- **问题**：`renderNotifCenter` 只给 `run_*`（带 run id）、磁盘、渠道、更新这几种通知加链接。`breaker_tripped` / `skill_paused` / `budget_breached` / `approval_needed` 虽然 `notifications.ref` 里存着任务 id，`/api/notifications/center` 没有返回它，行只是 `<div>`，要自己去任务列表里找。暂停通知还被分在「其他」，和成功通知混在一起，网页图标上的失败数也不算它，可任务其实已经不会再按时运行了。
- **改法**（不加任何限制）：
  - 接口：带 msg_key 的任务通知（`breaker_tripped`、`skill_paused`、`budget_breached`、`approval_needed`、`run_*`）返回 `task_id`（即 ref，notify.Service 写入）。任务已删除（archived / 行不在）或 ref 不是正常 id 时不返回；每个任务只查一次。预算日志自己写的无 key 行（ref 为 `scope:id`）不变。`breaker_tripped` 事件归入 `failed` 组。
  - WebUI：抽出 `notifHref(n)`：运行通知仍开运行页，`agent_config_changed` 也开它的运行；有 `task_id` 的暂停 / 预算通知开 `#/tasks/<id>`（恢复按钮和暂停原因就在那），需求待确认开 `#/tasks/<id>/thread`；没有可用 id 就保持不可点。id 用 `^[\w-]{1,64}$` 校验再 `encodeURIComponent`。

| 场景 | 改前 | 改后 |
|---|---|---|
| 铃铛里点「连续失败已暂停：Sync Issues」 | 无反应（不是链接） | 打开任务页，「恢复」按钮和暂停原因在首屏 |
| 「需要确认：…有 3 条新需求」 | 无反应 | 打开任务的需求补充页 |
| 暂停通知所在分组 / 网页图标失败数 | 「其他」/ 不计 | 「失败」/ 计入 |
| 任务已删除的暂停通知 | 不可点 | 仍不可点（不链到打不开的页） |

- **测试**：新增 `internal/webui/notif_task_link_test.go`：`TestNotifCenterTaskLink`（活任务 / 已删除任务 / 注入式 ref / 不存在的 id / 无 key 的预算日志行 / 磁盘通知；暂停通知归 failed；改前 5 项失败）；`TestNotifHrefUI`（node 下跑真实 `notifHref`，14 种情况，含带引号尖括号的 id、`../x` 运行 id）。`TestNotifClearUI`、`TestNotifyAnswerUI`、`TestChannelDownUI` 的源码断言改成新写法。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check`、`node --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，石墨，1024×655，无横向滚动）：铃铛 `2026-12-08-bell-breaker-link-graphite-{zh-CN,en}-1024x655.png`，点开后的任务页 `2026-12-08-bell-breaker-task-page-graphite-{zh-CN,en}-1024x655.png`（在本机 `/workspace/tidebot-screenshots-out/`，不进仓库）。
- **不是性能改动**（每次打开铃铛最多多查 50 次主键，实际按任务去重）。

**心得**：通知文案里叫人「去某处做某事」，就该让这一条能直接带人过去；数据（ref）早就在表里，只是接口没吐出来。分组也要按「需不需要我处理」而不是事件来源分。

**后续想法**：
- 熔断通知仍可带最近一次失败的运行 id，任务页的暂停提示条里「失败的运行」已经能去，但通知里还没有。
- 渠道（邮件 / 聊天机器人）里的暂停通知可附上任务页的 WebUI 地址（需要知道对外地址，服务器模式才有）。
- 检查托盘 / 桌面系统通知点击后能否同样跳到任务页。

## 2026-12-08 05:51 Pacific/Honolulu (HST)：桌面应用在任务「连续失败已暂停」「技能缺失暂停」时弹系统通知；运行中断不再显示成「运行失败」加内部标记（BUG，定时任务静默停止）

接上一轮的后续想法「检查托盘 / 桌面系统通知」。读 `cmd/tidebot-desktop/main.go` 的 `watchEvents` 发现：它自己写了一份事件 → 通知的 switch，只认运行完成 / 失败、需求待确认、预算超限、渠道断开 / 恢复，**没有 `breaker_tripped`**。

- **问题**：桌面版用户（多数人不配邮件 / 机器人渠道）在任务被熔断或因技能缺失暂停时收不到任何系统通知，定时任务从此不再运行，只有打开窗口看铃铛才知道。另外 tidebot 退出导致的中断运行在桌面通知里是「运行失败：X」+ `interrupted: tidebot stopped before this run finished`，而铃铛 / 渠道早已是「运行中断」+「重跑一次」的说法。
- **改法**（不加任何限制，不改通知规则）：把桌面的事件 → 标题 / 正文搬进 `internal/app/desktop_notice.go` 的 `App.DesktopNotice`（主模块测试在三平台 CI 都跑，桌面模块只在 full-matrix 的 desktop 任务里编译），桌面 `watchEvents` 只调用它。新增 `breaker_tripped`：直接用 `EventToMessage` 的标题 / 正文，与铃铛、渠道同一套中英文案（「连续失败已暂停：X / 最近一次错误：请求过于频繁…点『恢复』」，技能缺失为「技能已不存在，已暂停」），不截断（自家文案）；中断运行用 `desktop.n.interrupted*`；先按设置同步语言（以前非熔断类事件依赖托盘轮询改语言）；失败原文按字符截 160（CJK 不截半个字）。预算预警、磁盘不足、插件通知仍不弹（与改前一致，磁盘在托盘「问题」里）。

| 事件（桌面应用） | 改前 | 改后 |
|---|---|---|
| 连续失败熔断暂停 | 无系统通知 | 「连续失败已暂停：X」+ 原因与恢复方法 |
| 技能缺失暂停 | 无系统通知 | 「技能已不存在，已暂停：X」+ 说明 |
| tidebot 退出造成的中断运行 | 「运行失败：X」/ `interrupted: tidebot stopped…` | 「运行中断：X」/ 中断说明 |

- **测试**：`internal/app/desktop_notice_test.go`：`TestDesktopNoticePaused`（中英两种语言，熔断正文是类别文案不是 `rate_limit`，技能缺失正文完整不截断；改前桌面对这两种事件 0 条通知）；`TestDesktopNoticeKinds`（完成 / 答案摘录、答案未变不弹、失败、中断、300 个汉字按字符截断、预算里 `task/<id>` 换成任务名、需求待确认、预算预警 / 磁盘 / 插件 / 未知事件不弹）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、桌面模块 `go vet` / `go test` / `go build -tags gtk3` 及 GOOS=windows `go vet` 通过。
- **不是 UI 布局改动**（系统通知由操作系统绘制），未截图；**不是性能改动**。

**心得**：同一个事件有几条出口（铃铛、渠道、桌面）时，各自维护一份 switch 很容易漏掉新事件；桌面这份是 2026-10 初版后就没跟上的。把渲染收到一处并在主模块里测，新事件只需加一处。

**后续想法**：
- 点系统通知打开对应的任务 / 运行页（Wails v3 `NotificationService.OnNotificationResponse` + `Data` 带路径；Windows toast 激活需验证）。
- 桌面通知尚不遵守渠道的静默时段 / 每任务「成功也通知」设置（桌面一律弹成功通知），可考虑统一。
- 预算预警（`budget_warning`）是否也该在桌面弹，待观察。

## 2026-12-08 09:56 Pacific/Honolulu (HST)：桌面应用不再为每次定时运行成功弹「运行完成」，跟随任务的「成功时也通知」（BUG，设置与行为矛盾 / 打扰）

接上一轮的后续想法「桌面通知尚不遵守每任务『成功也通知』设置」。任务表单「成功时也通知」的提示写着「默认只在失败、需要确认和超预算时通知」，铃铛和渠道也确实如此（`EventToMessage` 看 `NotifySuccess`），可桌面 `App.DesktopNotice` 对 `run_finished` 只看「回答未变」，于是每 5 分钟跑一次的定时任务每 5 分钟弹一次横幅。

- **改法**（不加任何限制，不改默认策略）：`Event` 新增 `Trigger`（运行的触发方式），`RunPromptEx` 发事件时带上 `opts.TriggerKind`。桌面对成功运行：
  - 你自己发起、多半在等结果的运行照常弹：`manual`（立即运行 / 再跑一次 / 绑定任务的按钮 / `agentctl tasks run`）、`button`、`quick`、长会话轮次 `session`（短的本来就不发事件）、`dry_run`；没有任务的运行（没有设置可依）也照常弹。
  - 其余（`cron`、`retry`、`catchup`、`webhook`、扩展触发器、`dependency`、优化器等后台运行）跟随任务的「成功时也通知」，和铃铛 / 渠道一致。
  - 失败、中断、熔断暂停、预算超限、需求待确认不受影响，照常弹。
  - 「成功时也通知」提示补一句：铃铛、渠道和桌面一样；自己点「立即运行」或按钮的运行桌面照常提醒（中英）。

| 场景（桌面应用，任务未勾「成功时也通知」） | 改前 | 改后 |
|---|---|---|
| 每 5 分钟的定时任务跑 1 小时（全部成功） | 12 条「运行完成」横幅 | 0 条 |
| 同上，勾上「成功时也通知」 | 12 条 | 12 条（与铃铛 / 渠道一致） |
| 自己点「立即运行」成功 | 1 条 | 1 条 |
| 定时运行失败 | 1 条 | 1 条 |

- **测试**：`internal/app/desktop_notice_test.go`：`TestDesktopNoticeSuccessFollowsTask`（9 种自动触发默认不弹、失败照弹；6 种手动触发照弹；无任务照弹；勾上后自动触发弹且与 `EventToMessage` 一致）；`TestRunEventCarriesTrigger`（mock claude 真跑一次 `cron` 和一次 `manual`，事件带触发方式，前者桌面不弹、后者弹）。`go test ./...`、`go vet ./...`（含 GOOS=windows/darwin 的 `internal/app`）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，石墨，1024×655，无横向滚动）：编辑任务 › 失败与补跑 › 「成功时也通知」提示，`/workspace/tidebot-shots/2026-12-08-task-notify-success-tip-graphite-{zh-CN,en}-1024x655.png`（不进仓库）。
- **不是性能改动**（每次成功运行桌面多一次按主键读策略，仅限自动触发）。

**心得**：同一个设置有几条出口时，「默认」要在每条出口都成立；桌面这条出口当初按「运行完成都提醒」写，后来加的每任务开关只接到了铃铛和渠道。事件里带上触发方式，出口就能区分「我在等」和「后台在跑」。

**后续想法**：
- 桌面通知仍不遵守渠道的静默时段（`notify.quiet`）；可让非紧急的桌面通知在静默时段内不弹（系统自带的勿扰也能挡，但 Linux 上不一定有）。
- 运行记录可显示由哪个触发器 / 任务触发（工作流运行仍不记录触发任务，见已知候选）。
- 点系统通知打开对应运行页（上一轮想法仍未做）。

## 2026-12-08 13:55 Pacific/Honolulu (HST)：免打扰时段攒下的通知在时段结束时发出，不再等到每日摘要；每日摘要不再显示「关闭」却照发（BUG，设置说明与行为矛盾）

接上一轮的后续想法「桌面通知仍不遵守静默时段」。先读渠道这边的 `notify.Dispatch` / `runNotifier`，发现渠道本身的免打扰就和说明不一致。

- **问题**：
  - 设置 › 通知 ›「免打扰时段」写着「这段时间里的通知先攒着，结束后再发」。实际被攒下的通知和「运行成功」一起标成 `queued`，只在**每日摘要的整点**（默认 20:00）才发。22:00-08:00 免打扰时 23:00 的失败通知要到第二天 20:00 才到手机（晚 21 小时），08:00 窗口结束时什么也不发。
  - 「每日摘要」下拉第一项是「关闭」：没设过时显示「关闭」，后台照样每天 20:00 发摘要；选「关闭」时 change 处理直接 `return`，根本存不下。
- **改法**（不加任何限制，不改哪些通知算紧急、不改摘要默认时间）：
  - `Dispatch`：低优先级（无单独规则的 `run_finished`）照旧 `queued` 进每日摘要；非紧急通知落在免打扰时段里改记 `held`。紧急的（超预算、连续失败 / 技能缺失暂停、Agent 配置变更）照旧立即发。
  - 新增 `Service.FlushHeld(ctx, quiet, title)`：不在时段内且有 `held` 就按渠道合成一条发出（标题中英：「Tidebot 免打扰时段攒下的 N 条通知」），标为 `digested`。`runNotifier` 每分钟调一次，所以 tidebot 在窗口结束时没开着、或用户中途清空了免打扰，下一分钟也会补发。`FlushDigest` 与它共用 `flush`，摘要只发 `queued`。
  - 每分钟的检查不该每次扫通知表（表里没有 status 索引）：`Service.noneHeld`（atomic）在查到没有攒下的通知后置位，`Dispatch` 写入 `held` 行之后清掉；置位放在查询之前，并发写入的新行不会被跳过。
  - 行清理（`rowprune`）同样保留还没发出的 `held` 行。
  - 摘要时间：`App.digestHour` 统一读设置（没设过 = `DefaultDigestHour` 20），`notify.overview` / `notify.settings` 返回实际生效的整点，下拉选中 20:00；去掉存不下的「关闭」项。两条说明改为实际行为：免打扰「时段内的通知先攒着，结束时汇总发出；超预算、连续失败暂停等紧急通知照常立即发送」，摘要「没有单独设规则的『运行成功』通知，每天这个时间汇总发一次」（中英）。

| 场景（免打扰 22:00-08:00，摘要默认） | 改前 | 改后 |
|---|---|---|
| 23:00 定时任务失败，通知送达 | 次日 20:00（+21 h，混在摘要里） | 次日 08:00 单独一条「免打扰时段攒下的 1 条通知」 |
| 08:00 窗口结束时发出的消息 | 0 条 | 1 条（每渠道） |
| 窗口中清空免打扰设置后攒着的通知 | 等到 20:00 | 下一分钟发出 |
| 设置页「每日摘要」没设过时显示 | 「关闭」（实际 20:00 照发） | 20:00 |
| 选「关闭」 | 不保存，刷新后仍显示「关闭」 | 不再提供（没有这个模式） |
| 每分钟检查耗时（2 万条通知、无 `held`） | — | 首次 2.0 ms，之后平均 28 µs/次（`noneHeld` 跳过查询，200 次基准） |

- **测试**：`internal/notify/held_test.go` `TestQuietHeldSentWhenWindowEnds`（时段内两条非紧急 → held、紧急立即发、成功通知仍进摘要；07:59 不发、08:00 合成一条且不含成功通知、只发一次；摘要只剩成功通知；窗口中清空设置后补发——也覆盖 `noneHeld` 置位后新写入仍会发；改前 `held` 状态不存在，用例失败）；`internal/app/notify_held_test.go`：`TestNotifyDigestHourShown`（没设过返回 "20"，设 0 返回 "0"）、`TestNotifyHeldFlushedAfterQuiet`（走 `EventToMessage` → `Dispatch` → `flushHeld`，中文标题，行标为 digested）；`internal/webui/notify_digest_ui_test.go`（下拉无空选项、change 不再丢弃、中英说明写明「结束时 / 紧急」）；`TestDispatchRulesDigestQuiet`、`TestPruneRows`、`TestPruneQueriesUseIndexes` 按新状态更新。`go test ./...`、`go test -race ./internal/notify`、`go vet ./...`（`internal/app`、`internal/notify` 另跑 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check`、`node --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，石墨，1024×655，无横向滚动）：`/workspace/tidebot-shots/2026-12-08-notify-quiet-digest-graphite-{zh-CN,en}-1024x655.png`（不进仓库）。

**心得**：「先攒着、之后再发」有两种不同的「之后」（窗口结束 / 每日固定时刻），共用一个 `queued` 状态就把前者悄悄变成了后者。下拉里的「关闭」也是同类问题：界面上的默认值要从后端拿「实际生效」的值，而不是「存了什么」。

**后续想法**：
- 桌面系统通知仍不看免打扰时段（本轮只修了渠道）；可让非紧急桌面通知在时段内不弹，结束时弹一条汇总。
- 若确实需要「不要每日摘要」，应做成真正的模式（成功通知只进铃铛），而不是一个存不下的选项。
- 设置页免打扰的格式校验只在前端；`notify.settings` 可在后端也校验 `HH:MM-HH:MM`，不合法的值现在会被 `inQuiet` 当成「不在时段内」静默忽略。
- 通知设置卡第一行与卡头间距偏紧（改前就如此），可顺手看 `.set-row:first-child` 的上内边距。

## 2026-12-08 17:59 Pacific/Honolulu (HST)：免打扰时段（通知）在后端校验并规范化，填错不再「已保存」却从不生效（BUG，设置静默失效）

接上一轮的后续想法「`notify.settings` 可在后端也校验 `HH:MM-HH:MM`」。

- **问题**：设置 › 通知 › 免打扰时段只在前端用 `^\d{2}:\d{2}-\d{2}:\d{2}$` 检查。`24:00-08:00`、`22:60-08:00`、`22:00-22:00` 都能通过，后端原样存下并显示「已保存 ✓」，但 `inQuiet` 用 `time.Parse` 解析失败（或得到空窗口）就当「不在时段内」——每天 0 分钟免打扰，用户却以为设好了。反过来，合法的 `9:00-17:00`、中文输入法打出的 `22：00～08：00` 被前端拒绝（后者即使存下也同样 0 分钟生效）。另外 `notify.settings` 忽略了参数解码错误和 `digest_hour` 的存储错误；同时传合法时段与非法小时会先存时段再报错（半生效）。
- **改法**（不加任何限制，只是让设置说到做到）：`notify.NormalizeQuiet` 与 `inQuiet` 共用一个解析器：两边各 `H:MM` / `HH:MM`（00:00–23:59），开始≠结束；接受 `–` `—` `~` `～` `－` ` to ` 作分隔、全角冒号，统一存为 `HH:MM-HH:MM`；留空=关闭。`notify.settings` 先全部校验再保存，错误回带 code 的 400（`quiet_format` / `quiet_same` / `digest_hour_range`），解码与存储错误不再吞掉。WebUI 去掉重复的正则，交给后端：保存后把输入框改为规范化后的值；被拒时中英提示（`set.quiet_format` / `set.quiet_same`，替换旧 `set.quiet_bad`），输入框标红（`aria-invalid`），并移除上一次留下的「已保存 ✓」。
- **前后对比**：

| 输入 | 改前 | 改后 |
|---|---|---|
| `24:00-08:00` / `22:60-08:00` / `22:00-22:00` | 存下、显示已保存，每天生效 0 分钟 | 拒绝（400 + 中英说明），原设置不变 |
| `22：00～08：00`（全角） | 前端拒绝；经接口存下则 0 分钟 | 存为 `22:00-08:00`，每天 600 分钟 |
| `9:00-17:00` | 前端拒绝（后端其实能用） | 存为 `09:00-17:00` |
| 合法时段 + `digest_hour: 24` | 时段已存、调用报错 | 两者都不存 |

- **测试**：`internal/notify/quiet_test.go`（8 条合法 / 9 条非法输入，`inQuiet` 与校验同一解析）；`internal/app/notify_settings_test.go`（错误码、被拒不覆盖、半生效、清空、非字符串参数；在改前代码上失败）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-08-quiet-hours-check-{graphite-zh-CN,graphite-en,tide-zh-CN,midnight-zh-CN}-1024x655.png`（不进仓库）。

**心得**：前后端各有一份格式规则时，最容易出现「前端放行、后端静默忽略」的缝隙；校验应只在后端做一份，并让「存下的值」就是「生效的值」（规范化后回显）。

**后续想法**：
- 改前存下的非法值仍原样显示（仍不生效）；可在 `notify.overview` 返回 `quiet_valid`，在行下提示「该时段无效，未生效」。
- 通知免打扰与调度免打扰（`scheduler.Quiet`，带星期）是两套设置、两套解析；可考虑通知也用 from/to 两个时间选择器，与调度一致。
- 桌面系统通知仍不看免打扰时段（上一轮遗留）。

## 2026-12-08 22:30 Pacific/Honolulu (HST)：桌面系统通知遵守免打扰时段，结束时弹一条汇总（BUG，设置说明与行为矛盾）

接前两轮遗留的后续想法「桌面系统通知仍不看免打扰时段」。

- **问题**：设置 › 通知 ›「免打扰时段」写着「时段内的通知先攒着，结束时汇总发出」，但只对渠道（邮件 / 飞书 / 钉钉…）生效。桌面应用的 `watchEvents` 直接调用 `DesktopNotice`，22:00-08:00 免打扰时夜里每次定时运行失败、待确认、渠道掉线仍弹系统横幅（带系统提示音）；Linux 上系统自带勿扰不一定有。
- **改法**（不加任何限制，只让设置在桌面这条出口也成立）：
  - `app.DesktopDeliver`：在 `DesktopNotice` 之后，若免打扰时段生效（`notify.InQuiet`，与渠道同一个解析器）且通知可攒（`desktopHoldable`）就记下不弹。紧急事件（`urgentEvents`：超预算、连续失败 / 技能缺失暂停、Agent 配置变更）照常立即弹；自己点的运行（`handTriggers`：立即运行、按钮、快速运行、会话、试运行）的成功 / 失败也照常弹——人就在电脑前等着。
  - `app.DesktopHeldDue`：时段结束（或中途清空设置）后返回一条汇总：标题复用渠道的「Tidebot 免打扰时段攒下的 N 条通知」，正文列前 3 条标题，多出的写「另有 N 条，在通知铃铛里查看」（中英，`desktop.n.held_more`）。只弹一次；铃铛里每条都完整保留。
  - `app.WatchDesktop(ctx, ch, tick, show)`：桌面壳原来的事件循环移入主模块（三个 OS 的 CI 都能测），加每分钟一次的检查；`cmd/tidebot-desktop` 的 `watchEvents` 改为一行调用。没有攒着的通知时检查不读设置。
  - 设置说明补「（含桌面系统通知）」/「(desktop notifications too)」。

| 场景（桌面应用，免打扰 22:00-08:00） | 改前 | 改后 |
|---|---|---|
| 23:00–07:00 定时任务失败 5 次 | 5 条横幅（夜里亮屏 + 提示音） | 0 条，08:00 弹 1 条汇总（列 3 条 + 「另有 2 条」） |
| 夜里连续失败熔断暂停 / 超预算 | 立即弹 | 立即弹（不变） |
| 23:00 自己点「立即运行」 | 弹 | 弹（不变） |
| 时段中清空免打扰 | — | 下一分钟弹汇总 |
| 没设免打扰 | 照常弹 | 照常弹（不变） |

- **测试**：`internal/app/desktop_quiet_test.go`：`TestDesktopQuietHeld`（5 种非紧急被攒、5 种紧急 / 手动照弹；07:59 不汇总、08:00 汇总标题与正文、只一次、时段外不攒、清空设置后补发且英文单条无「另有」）；`TestDesktopQuietOff`；`TestWatchDesktop`（真跑循环：紧急的立即出、时段内若干 tick 无输出、结束后出汇总、无多余通知）。`go test ./...`、`go test -race`（上述用例）、`go vet ./...`（`internal/app`、`internal/notify` 另跑 GOOS=windows/darwin；`cmd/tidebot-desktop` 跑 GOOS=windows vet）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-08-desktop-quiet-sub-{graphite-zh-CN,graphite-en,tide-zh-CN,midnight-zh-CN}-1024x655.png`（不进仓库）。
- **不是性能改动**。

**心得**：同一个设置有几条出口时，规则（时段解析、哪些算紧急、哪些是自己点的）要从一处取；这次桌面直接复用 `notify.InQuiet`、`urgentEvents`、`handTriggers`，没有再写一份。把桌面壳里的循环挪进主模块后，原本只有 full-matrix 才编译的代码也有了单元测试。

**后续想法**：
- 桌面攒着的计数只在内存里：时段内退出桌面应用会丢掉汇总（铃铛仍有每条）；可改为启动时从通知表查时段内未读的条数。
- 点系统通知打开对应运行 / 铃铛（多轮遗留）。
- 改前存下的非法免打扰值仍原样显示（仍不生效），可在 `notify.overview` 返回 `quiet_valid` 提示。

## 2026-12-09 02:10 Pacific/Honolulu (HST)：会话超出模型上下文后可「开新上下文」继续，不再每条消息都失败、只能连草稿一起删会话（BUG，不可用）

接 12-07 那轮的后续想法「会话（草稿调优）里遇到 `prompt_too_long` 时可提示开新会话」。读 `SendChatTurn` 时发现比「提示」更严重：会话每一轮都 `--resume` 同一个 Claude Code 会话，一旦对话撑满上下文、自动压缩也失败（`Prompt is too long`），之后每条消息都恢复同一段对话，必然再次失败。

- **问题**：会话是「上传技能 → 在会话草稿里调优 → 采用 → 存为任务」主路径的中间一步。对话一溢出，会话就永久不可用：再发什么都失败（每次还要启动一次 Claude Code、带上整窗历史）。唯一出路是删掉会话——而技能草稿、绑定都挂在会话上，删会话等于丢掉还没采用的草稿；新建会话又没有这些草稿。界面只显示错误原文，没说继续发也没用。
- **改法**（不加任何限制，只给出路）：
  - 后端 `App.ResetChatContext`：会话空闲时把 `claude_session_id` 清空（带旧值做条件更新，运行中回 409 `busy`，不存在 404），删除旧的对话记录文件；轮次、运行记录、草稿、绑定、花费都不动。`POST /api/chat-sessions/{id}/fresh-context`（登录 + CSRF，可选接口，没有实现时 404）。
  - 下一轮因为没有 Claude Code 会话，按已有的「对话记录丢失」路径开新会话；`chatSeed` 新增 `later`（turn > 1）：在来源运行记录之后说明「之前的轮次已不在这段对话里，文件里的工作（草稿文件夹）还在」，附上本会话最后一条成功回答（截断 24 KiB，作为数据，`</` 转义）。空白会话只有这段说明。
  - `ChatSession.context_reset`（有过轮次但当前没有 Claude Code 会话），进会话指纹，轮询能看到。
  - WebUI（运行页续聊和会话页共用 `bindChat`）：最后一轮失败且错误码是 `run_prompt_too_long` 时，在输入框上方显示警示条「对话已超出模型上下文，继续发送会再次失败。」+「开新上下文」按钮（说明放 tooltip：草稿、绑定、记录、花费保留；如果是这条消息太长也可缩短重发）。点完 toast「已开新上下文，下一条消息生效」，条变成「下一条消息会从新的上下文开始。」；条高度固定 46px，按钮消失不跳动。下一轮成功后条消失。用应用内按钮，无原生对话框；只在 HTML 变化时重画，无闪烁。中英文案。
- **前后对比**（`TestChatSessionFreshContext`，mock Claude 以 `Prompt is too long` 失败）：

| 指标 | 改前 | 改后 |
|---|---|---|
| 溢出后的下一轮 | `--resume` 同一会话，必然再失败 | 点「开新上下文」后 `--session-id` 新会话，成功 |
| 保住草稿继续调优的办法 | 无（只能删会话，草稿随之删除） | 1 次点击，草稿 / 绑定 / 记录 / 花费保留 |
| 界面说明 | 只有错误原文 | 警示条 + 按钮 + tooltip |
| 旧对话记录文件 | — | 开新上下文时删除（不留孤儿） |

- **测试**：`internal/app/chat_fresh_context_test.go`（溢出后两轮都 `--resume` 同一 id 且失败、不自动重置；重置后 `context_reset`、旧记录删除、可重复重置；下一轮新 `--session-id`，提示词含来源运行、说明、`<last_answer>`；再下一轮恢复新会话；不存在 / 运行中拒绝且不改库；空白会话的种子）；`internal/webui/chat_fresh_context_test.go`（API：200、无 CSRF 403、busy 409、not_found 404、无实现 404；UI：node 下 `rcCtxHtml` 只在最后一轮 `run_prompt_too_long` 时出现、重置后无按钮、运行中 / 其它错误 / 较早溢出不出现、接线、CSS、中英文案）；三个只截取 `bindChat` 的 node 测试补 `rcCtxHtml` 桩。`go test ./...`、`go vet ./...`（`internal/app`、`internal/webui` 另跑 GOOS=windows/darwin）、`gofmt -l`、`node --check`、`check-i18n.py`、`build-webui.py --check` 通过。另用演示实例实测：溢出 → 条出现 → 点按钮 → 下一条消息成功、条消失。
- **截图**（Playwright + 系统 Chrome，演示数据，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-09-chat-fresh-context-full-{graphite-zh-CN,graphite-en,tide-zh-CN,midnight-zh-CN}-1024x655.png`（悬停按钮显示 tooltip）、`…-reset-graphite-{zh-CN,en}-1024x655.png`（不进仓库）。
- **不是性能改动**。

**参考**：openai/codex `codex-rs/protocol/src/error.rs` 的 `ContextWindowExceeded`（不重试，文案让用户「开新线程或清掉较早的历史再试」）。只借思路：tidebot 不能直接开新会话（草稿挂在会话上），所以改为在同一会话里换一段新的模型对话。

**心得**：持久化的「恢复上一段对话」一旦遇到确定性失败，就会让整条会话永久坏掉；凡是 `--resume` 的地方都要有一个不丢用户数据的「换新对话」出口。删除会话不是出口——这里会话还承载着草稿。

**后续想法**：
- 也可在溢出前提示：会话长度提示目前按轮数（50 轮），可改用最近一轮的输入 token 接近模型上限时提示。
- 开新上下文时可让模型先读一遍草稿文件夹里的 `SKILL.md`（现在只在系统提示里点名文件夹）。

## 2026-12-09 06:40 Pacific/Honolulu (HST)：改前存下的无效免打扰时段在设置页标红并说明「一直没有生效」，不再看起来已设好（BUG，设置静默失效）

接 12-08 17:59 那轮的后续想法「改前存下的非法免打扰值仍原样显示（仍不生效）」。

- **问题**：后端校验（1b363d1）之前，前端只查 `\d{2}:\d{2}-\d{2}:\d{2}`，`24:00-08:00`、`22:60-08:00`、`22:00-22:00` 都能存下。升级后这些值仍在库里：设置 › 通知 › 免打扰时段原样显示、不标红，`InQuiet` 解析失败当「不在时段内」——每天 0 分钟免打扰（渠道和桌面通知都照发），用户却以为设好了。另外存下的 `9:00-17:00`、`22：00～08：00` 实际生效，但页面显示的是原样，不是规范写法。
- **改法**（只改显示，不改哪些值生效，不加任何限制）：`notify.overview` 经 `notifyQuietShown` 用 `notify.NormalizeQuiet` 读一遍存下的值：能生效就返回规范写法；不能生效就原样返回并带 `quiet_error`（`quiet_format` / `quiet_same`，与保存时被拒的 code 相同）。设置页据此把输入框标红（`aria-invalid`），说明行下面加一行红字「存下的时段无效，一直没有生效。」，tooltip 写具体原因（中英）；改成合法值保存后三者都清掉；保存被拒时输入框 tooltip 也写原因。
- **前后对比**（`TestNotifyOverviewFlagsBadQuiet`，8 种存下的值）：

| 存下的值 | 每天实际生效 | 改前页面 | 改后页面 |
|---|---|---|---|
| `24:00-08:00` / `22:60-08:00` / `later` | 0 分钟 | 原样、不标红 | 原样、标红 + 「一直没有生效」+ 原因 |
| `22:00-22:00` | 0 分钟 | 原样、不标红 | 同上（原因：开始和结束不能相同） |
| `9:00-17:00` | 8 小时 | `9:00-17:00` | `09:00-17:00` |
| `22：00～08：00` | 10 小时 | 全角原样 | `22:00-08:00` |

- **测试**：`internal/app/notify_quiet_shown_test.go`（上表 8 种；并逐分钟核对「标了无效的一天 0 分钟生效、没标的确实生效」，标记与行为一致；改前 5 个子场景失败）；`internal/webui/notify_quiet_bad_ui_test.go`（标红 / tooltip / 红字的接线、保存成功清掉、CSS、中英文案含 `{why}`）。`go test ./...`、`go vet ./...`（`internal/app`、`internal/webui` 另跑 GOOS=windows/darwin）、`gofmt -l`、`node --check`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，库里直接写入 `24:00-08:00`，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-09-notify-quiet-stored-bad-marked-graphite-{zh-CN,en}-1024x655.png`（悬停显示原因）、`…-fixed-graphite-zh-CN-1024x655.png`（改为 23:00-07:00 保存后标记清掉）（不进仓库）。
- **不是性能改动**。

**心得**：收紧校验只管得住以后的输入；之前存下的坏值要在读出来的地方也过一遍同一个解析，否则「显示」和「生效」继续各说各的。

**后续想法**：
- 首页或铃铛可在免打扰时段无效时给一次提示（现在只有进设置页才看得到）。
- 通知设置卡第一行与卡头间距偏紧（截图里仍可见），可看 `.set-row:first-child` 的上内边距。
- 截图脚本切主题用的 `PUT /api/settings/appearance` 在演示实例里看起来没有换成午夜主题，下次截图前先核对接口参数。

## 2026-12-09 09:48 Pacific/Honolulu (HST)：工作流节点的技能已不存在时，定时工作流任务第一次触发就暂停并说清原因；手动运行回 404 skill_missing（BUG，静默失败 / 暂停原因误导）

接 12-07 02:30 那轮的后续想法「工作流节点的技能缺失目前在节点上报错，工作流（或触发它的任务）是否也该同样提前暂停，待查」。查下来不是「节点上报错」：`prepareWorkflow` 在建 `workflow_runs` 行之前就 `ResolveBindings` 失败，所以连工作流运行记录都没有。

- **问题**：工作流里某个技能步骤用的技能随扩展卸载被删（或固定的版本不存在）后：
  - 定时的工作流任务每次触发都静默失败、0 条运行记录、0 条工作流运行记录；错误文本被 `Classify` 归为 `skill_missing`（不重试），但不走技能任务那条「第一次就暂停」的路径，而是每次记一次熔断失败，第 3 次触发才以「连续失败已暂停 · 技能已不存在」暂停——提示条让人去看「失败的运行」（空列表），按钮是「查看失败运行」而不是去改技能。
  - 任务「立即运行」回 500 英文原文；工作流页「运行」对话框显示英文 `node a: skill … or its selected version is unavailable: skill version not found`（400）。
- **改法**（不加任何限制）：
  - `prepareWorkflow` 解析节点技能失败时经过已有的 `unknownSkill` 包一层（`webui.ErrUnknownSkill`），工作流任务于是和技能任务同一套：定时运行 `pauseSkillMissing`（第一次触发即暂停为「技能缺失暂停」、发通知），任务「立即运行」经 `writeStartErr` 回 404 `skill_missing`（中英 toast）。
  - `POST /api/workflows/{id}/run` 遇到 `ErrUnknownSkill` 回 404 `code=skill_missing`（保留 `error_info`）；保存工作流仍回 400（编辑器显示节点错误，不变）。运行对话框显示「有节点使用的技能（或固定的版本）已不存在，不能运行……」。
  - 任务页暂停提示条：工作流任务的「技能缺失暂停」改说「工作流里有节点使用的技能已不存在」，链接「编辑工作流」直达 `#/workflows/{id}`（技能在工作流节点里选，任务表单里没有可改的技能）；技能任务仍是「编辑任务」。中英文案。
- **前后对比**（`TestWorkflowMissingSkillPausesTask`；改前用同样场景另跑计数）：

| 场景（工作流节点的技能已删） | 改前 | 改后 |
|---|---|---|
| 定时触发到暂停 | 3 次静默触发后，以「连续失败已暂停」暂停 | 第 1 次触发即「技能缺失暂停」 |
| 暂停提示条的入口 | 「查看失败运行」（列表为空） | 「编辑工作流」→ 该工作流 |
| 任务「立即运行」 | 500，英文原文 | 404 `skill_missing`，中英文案 |
| 工作流页「运行」 | 400，英文原文 | 404 `skill_missing`，中英文案 |
| 运行记录 / 工作流运行记录 | 0 / 0 | 0 / 0（不变） |

- **测试**：`internal/app/workflow_skill_missing_test.go`（工作流 Start、任务手动运行都是 `ErrUnknownSkill`；定时一次即 `PauseSkill`、事件 `skill_missing`、0 运行；未知工作流不算技能缺失；改前第一条断言即失败）；`internal/webui/workflow_skill_missing_test.go`（API：404 `skill_missing`、保存仍 400、技能恢复后 202、未知工作流不是 `skill_missing`；UI：node 下 `pauseNotice` 工作流任务链到工作流（id 编码）、技能任务仍「编辑任务」、无 id 时退回、熔断提示不变；运行对话框接线、中英文案）。`go test ./...`、`go vet ./...`（`internal/app`、`internal/webui` 另跑 GOOS=windows/darwin）、`gofmt -l`、`node --check`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，库里删技能并置为技能缺失暂停，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-09-wf-skill-missing-task-graphite-{zh-CN,en}-1024x655.png`、`…-run-graphite-{zh-CN,en}-1024x655.png`（运行对话框）、`…-task-{tide,midnight}-zh-CN-…`（不进仓库）。
- **不是性能改动**。

**心得**：同一个哨兵错误（`ErrUnknownSkill`）要在每个「解析技能」的入口翻译；工作流的入口在 `Prepare` 钩子里，比任务入口藏得深，但一处改动就同时修好了定时、任务手动、工作流页三条路径。

**后续想法**：
- 暂停原因可带上是哪个节点（`pause_detail` 存节点 id），提示条点名「步骤 collect」。
- 工作流列表 / 编辑器可提前标出技能已不存在的节点（像按钮页的 `skill_missing`）。
- 截图脚本切主题（`PUT /api/settings/appearance`）在演示实例里仍未生效（午夜 / 潮汐截图看起来仍是石墨），需查接口参数或改用 localStorage。

## 2026-12-09 13:55 Pacific/Honolulu (HST)：工作流的技能步骤用的技能已不存在时，工作流卡片、画布、运行对话框提前标出（BUG，必败控件没有提示）

接 09:48 那轮的后续想法「工作流列表 / 编辑器可提前标出技能已不存在的节点（像按钮页的 `skill_missing`）」。

- **问题**：技能随扩展卸载被删（或固定的版本不存在）后，用到它的工作流在工作流页看起来一切正常：卡片没有标记，画布上的步骤和其他步骤一样，「运行」对话框照常可填。第一次知道出问题，是点「运行」被拒（404 `skill_missing`），或定时任务第一次触发就「技能缺失暂停」。只有点开那个步骤的设置才看得到「技能已缺失」。
- **改法**（只加提示，不加任何限制，运行按钮照常可点）：
  - `GET /api/workflows` 与 `GET /api/workflows/{id}` 每项新增 `skill_missing`：当前定义里技能 / 固定版本已不存在的技能步骤 id（与运行时 `ResolveBindings` 同一判断：跟随＝当前版本，固定＝该版本）；每次读取时算，不入库；条件步骤、绑定本身不合法的不算（交给运行报错）。查询抽成 `skillGone`，与按钮页的 `skill_missing` 共用，一次请求内按「技能@版本」缓存。
  - 工作流卡片：红色小标签「技能已不存在」（多个步骤时「N 个步骤技能已不存在」），tooltip 列出步骤名并说明后果与修法，点开进编辑器。
  - 编辑器画布：该步骤红色虚线边框，第三行红字「技能已不存在」，tooltip 说明，`aria-label` 带上状态。在步骤设置里移除 / 换掉技能后立即消失（绑定变化时重画画布）；判断＝绑定的技能不在技能库里，或服务端标了且该步骤的绑定仍与保存时相同（固定版本缺失）。运行记录页的流程图不受影响（运行状态优先）。
  - 运行对话框：打开时就显示红色说明（复用 `wf.run_skill_missing`），不必等提交被拒。
  - 中英文案；8px 网格不变；石墨 / 潮汐 / 午夜都用 `--danger`。
- **前后对比**（`TestWorkflowListSkillMissing`：7 个步骤，其中 4 个的技能 / 固定版本不存在）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 接口标出的失效步骤 | 0 / 4（无字段） | 4 / 4，正常步骤与条件步骤 0 误报 |
| 工作流卡片 | 无提示 | 红标签 + tooltip 列步骤 + 进编辑器 |
| 画布 | 与正常步骤相同 | 红色虚线框 + 「技能已不存在」，改掉后立即消失 |
| 运行对话框 | 提交后才报错 | 打开即提示 |

- **测试**：`internal/webui/workflow_skill_gone_test.go`（API：跟随已删技能、辅助技能已删、固定版本不存在、不存在的 id 都标出，跟随 / 固定正常版本和条件步骤不标，全部正常的工作流不带字段，列表与单个 GET 一致，定义不被改写；UI：node 下 `wfSkillPill` 空时不出、转义、链接编码、计数文案，`wfScene` 只标传入的步骤、运行状态优先、长名称 tooltip 合并；接线、CSS、中英文案）；`workflow_canvas_test.go`、`workflow_ws_problem_test.go` 跟随新签名 / 卡片顺序；`TestButtonOfMissingSkill` 覆盖抽出的 `skillGone`。`go test ./...`、`go vet ./...`（`internal/webui` 另跑 GOOS=windows/darwin）、`gofmt -l`、`node --check`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，库里删掉一个技能，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-09-wf-skill-gone-library-graphite-{zh-CN,en}-1024x655.png`（悬停标签）、`…-editor-graphite-{zh-CN,en}-1024x655.png`（悬停步骤）、`…-run-graphite-zh-CN-1024x655.png`、`…-library-{tide,midnight}-zh-CN-…`、`…-editor-midnight-zh-CN-…`（不进仓库）。主题用直接设 `<html data-theme>` 切换，绕开上轮记下的接口问题。
- **不是性能改动**：列表每个不同的「技能@版本」多一条按主键的查询（一次请求内缓存）。

**心得**：截图时发现第一版把「失效步骤」集合传到了 `wfScene` 的第三个参数（运行状态），画布上出现了 `class="wf-node true"`；单元测试只验了函数本身，没验调用处的参数位置。可选参数一多，调用处的接线也要测。

**后续想法**：
- 任务页里目标是工作流的任务，也可在列表上带出同一个标记（现在要等暂停后才看到）。
- 编辑器里固定版本缺失的判断依赖「绑定与保存时相同」，换了别的辅助技能后标记会提前消失；可改为前端按 `skillVersions` 判断。

## 2026-12-09 17:57 Pacific/Honolulu (HST)：任务列表与任务页提前标出「技能已不存在」（技能任务 + 工作流任务），不再等到被拒或定时暂停才知道（BUG，必败控件没有提示）

接 13:55 那轮的后续想法「任务页里目标是工作流的任务，也可在列表上带出同一个标记（现在要等暂停后才看到）」。查下来普通技能任务也一样：按钮页、工作流页都会标「技能已不存在」，任务列表和任务页却没有。

- **问题**：技能随扩展卸载被删（或固定的版本不存在）后，绑定它的任务、以及运行含该技能步骤的工作流的任务，在任务列表和任务页上仍显示「已启用」、一切正常。第一次知道出问题，是点「立即运行」被拒（404 `skill_missing`），或定时任务第一次触发即「技能缺失暂停」（若是每周任务，要等一周）。
- **改法**（只加提示，不加任何限制，「立即运行」照常可点）：
  - `GET /api/tasks` 与 `GET /api/tasks/{id}` 每项新增 `skill_missing`（名字列表）：技能任务＝绑定里技能 / 固定版本已不存在的技能名（存下的名字为空时退回 id）；工作流任务＝它运行的工作流版本（固定的或当前）里失效的技能步骤名（无名退回步骤 id）。与运行时 `ResolveBindings` 同一判断，复用 `skillGone` / `workflowSkillMissing`，一次请求内按「技能@版本」「工作流@版本」缓存；每次读取时算，不入库。已是「技能缺失暂停」的任务不重复标（暂停提示条已说明）；绑定本身不合法、工作流或版本已删的不算（交给运行报错 / 详情页已有说明）。
  - 任务列表：状态列「已启用」下面一行红色小标签「技能已不存在」，tooltip 列出技能名（或工作流步骤名）、后果和修法（中英两套：技能任务说「打开任务编辑」，工作流任务说「在工作流里改」）。第一版放在名称旁边，1024×655 截图里任务名被挤成「Repo …」，改到状态列下方，名称宽度不变。
  - 任务页概览：「技能」一行技能名后面、或「工作流」一行版本标签后面同一个标签；工作流任务的标签是链接，直达 `#/workflows/{id}`。
  - 8px 网格；石墨 / 潮汐 / 午夜都用 `pill bad`（`--danger`）。
- **前后对比**（`TestTaskListSkillMissing`：10 个任务，其中 4 个的技能 / 工作流步骤技能已不存在）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 接口标出的失效任务 | 0 / 4（无字段） | 4 / 4；正常技能、固定正常版本、纯提示词、正常工作流、已技能缺失暂停的 6 个任务 0 误报 |
| 工作流任务固定 v1（v1 有失效步骤、v2 已修好） | 无提示 | 按 v1 标出 2 个步骤；跟随当前版本的任务不标 |
| 任务列表 | 「已启用」，无提示 | 「已启用」+ 红标签，tooltip 列名字 |
| 任务页 | 无提示 | 技能 / 工作流一行红标签；工作流任务可点进工作流 |

- **测试**：`internal/webui/task_skill_gone_test.go`（API：跟随已删技能、辅助技能已删、固定版本不存在、工作流固定旧版本的失效步骤（含无名步骤退回 id）都标出，其余 6 种不标，列表与单个 GET 一致；UI：node 下 `taskSkillPill` 空时不出、转义、技能 / 工作流两种 tooltip、任务页工作流链接编码、列表行不出链接；接线、CSS、中英文案）。改前接口断言 8 处失败。`TestTaskRowWorkspacePill` 跟随行模板。`go test ./...`、`go vet`（`internal/webui` 另跑 GOOS=windows/darwin）、`gofmt -l`、`node --check`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据，库里删掉一个技能，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-09-task-skill-gone-list-graphite-{zh-CN,en}-1024x655.png`（悬停标签）、`…-task-graphite-zh-CN-…`、`…-task-wf-graphite-{zh-CN,en}-…`、`…-list-tide-light-zh-CN-…`、`…-list-midnight-dark-zh-CN-…`（不进仓库）。
- **不是性能改动**：列表每个不同的「技能@版本」「工作流@版本」多一条按主键的查询（一次请求内缓存）。

**心得**：午夜主题有浅色和深色两种 `data-mode`，之前的截图只设 `data-theme` 拍到的是午夜浅色；要看深色得同时设 `data-mode="dark"`。另外通过接口建任务时不带 `skill_name`，详情页「技能」一行会是空的（表单会带，所以平时看不到）；`skill_missing` 退回 id 兜底。

**后续想法**：
- 任务详情「技能」一行在 `skill_name` 为空时（接口 / 命令行建的任务）显示为空，可在读取时按 id 补名字。
- 首页「最近任务」卡片也可带同一个标记。

## 2026-12-09 21:54 Pacific/Honolulu (HST)：命令行 / 接口建的任务，任务页「技能」一行不再空白，任务列表技能筛选不再多一个空白选项（BUG，信息缺失 / 筛选不可用）

接 17:57 那轮的后续想法「任务详情『技能』一行在 `skill_name` 为空时显示为空」。

- **问题**：`agentctl tasks create --skill <id>`、IPC、`POST /api/tasks` 只带 `skill_id` 时，任务规格里的绑定只有 id 没有 `skill_name`（网页表单的绑定编辑器会带名字，所以平时看不到）。`toTaskDTO` 直接把 `skill_name` 抄进 `skills`，于是：任务页概览「技能」一行是空的；任务列表的技能筛选下拉多出一个空白选项，选它等于「全部技能」，这些任务永远筛不出来；创建 / 保存接口的应答同样是空名字。技能库里的名字不会改（没有改名入口），所以按 id 读当前名字就是对的。
- **改法**：新增 `nameTaskSkills`（`internal/webui/task_skill_names.go`）：对 `skills` 里为空的项按绑定的 id 从技能库读名字（一次请求内缓存，列表里多个任务共用一个技能只查一次）；技能已删又没存名字时显示 id，与 `skill_missing` 的兜底一致；存了名字的照旧。任务列表、任务详情（也嵌在运行页里）、创建 / 保存 / 从会话存为任务 / 技能组合升级这 6 处应答都经过它。不改存下的规格，不加任何限制。
- **前后对比**（box 上无头启动 agentd + WebUI，`agentctl` 导入 2 个技能、用 `--skill` 建 2 个任务；改前用 HEAD 的 agentd 跑同一份数据的副本）：

| 位置 | 改前 | 改后 |
|---|---|---|
| 任务页「技能」 | 空白 | `daily-report` |
| 任务列表技能筛选的选项 | `全部技能`、``（空白） | `全部技能`、`daily-report`、`repo-summary` |
| `POST/PUT /api/tasks` 应答 `skills` | `[""]` | `["notes"]` |

- **测试**：`internal/webui/task_skill_names_test.go`（只带 id 的、存了名字的、主 + 辅混合的、技能已删的、无技能的、经 `POST /api/tasks` 只带 `skill_id` 的 6 种；核对列表、单个 GET、创建应答、`PUT` 保存应答）。改前 10 处断言失败。`go test ./...`、`go vet ./internal/webui`（另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **截图**（Playwright + 系统 Chrome，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-shots/2026-12-09-task-skill-names-{before,after}-task-graphite-{zh-CN,en}-1024x655.png`、`…-{before,after}-list-graphite-zh-CN-…`、`…-after-task-tide-zh-CN-…`、`…-after-task-midnight-dark-zh-CN-…`（不进仓库）。
- **不是性能改动**：只有名字为空的绑定多一条按主键的查询（每个技能每次请求最多一次）。

**心得**：同一份数据有「表单写入」和「脚本写入」两条路，表单会顺手补齐展示用的冗余字段，脚本不会；展示层不能假设冗余字段一定在，读的时候按 id 兜底最稳，也顺带修好了旧数据。

**后续想法**：
- `agentctl tasks list/show` 的输出也可以带技能名（现在是原样的规格 JSON）。
- 首页「最近任务」卡片可带「技能已不存在」标记（17:57 那轮的想法，仍未做）。

## 2026-12-10 02:00 Pacific/Honolulu (HST)：Kimi Code / DeepSeek / 智谱 GLM 的额度用完、余额不足、套餐不含该模型不再当成「请求过于频繁」或「进程异常退出」重试（BUG，资源浪费 / 暂停原因误导）

接 12-07 11:56 那轮的后续想法「Kimi Coding Plan 等其它服务商的额度用完说法可收集后补进 `usageLimit`」。

- **问题**：内置预设里的 Anthropic 兼容服务商（Kimi Code、DeepSeek、智谱 GLM / Z.ai）把额度、余额、套餐问题都用 429 / 402 / 403 / 404 返回，Claude Code 报成 `API Error: 429 {"type":"error","error":{"type":"rate_limit_error","message":"You've reached your 5-hour usage limit…"}}`。`policy.Classify` 只认 Claude 自己的说法，于是：Kimi 5 小时 / 每周额度用完、余额不足、组织 Extra Usage 用完，GLM 每周 / 每月额度用完（1310）、套餐过期（1309）、余额不足（1113，含中文「余额不足」）都按 `rate_limit` 重试；Kimi 套餐不含该模型 / 1M 上下文（403）、模型不存在（404）、DeepSeek `402 Insufficient Balance` 按 `process_exit` 重试。一次定时触发跑 3 次（每次 Claude Code 自己还会对 429 退避重试几分钟），熔断暂停原因写「请求过于频繁」「进程异常退出」，叫人等一会儿再试，其实要等几小时 / 下个月或充值、换模型。另外 Kimi 每月额度原文里有 "billing cycle"，被当成计费问题；DeepSeek 的 JSON 402 因含 `invalid_request_error` 被当成「请求无效」。
- **改法**（只改分类，不加任何限制）：
  - `usageLimit` 认 Kimi 的 "You've reached your … usage limit"（5 小时 / 每周 / 每月；同一句里才算，不含 "Extra Usage limit … by your organization" 和 "concurrent request limit"）与 GLM 的 "Weekly/Monthly Limit Exhausted"；挪到 `billing` 子串判断之前。
  - `providerBilling` 补 Kimi "credit balance is insufficient"、组织 Extra Usage 余额 / 上限，DeepSeek / GLM "insufficient balance"，GLM 套餐过期，BigModel 中文「余额不足」「欠费」。
  - 新类别 `model_unavailable`（不重试）：Claude Code 自己的 "There's an issue with the selected model"、Kimi "subscription does not have access to" / "your current plan supports only" / "Not found the model"。中英文案（运行页 / 工作流节点 `wfe.run_model_unavailable`、暂停原因 `pz.cls.*`、通知 `notify.cls.*`）带服务商原文，说明换模型或升级套餐。
  - 运行页说明里的「服务商原文」：一行是 API 错误 JSON 时只取其中的 `message`（`json.Unmarshal` 解码，坏 JSON 退回整行），不再用 76 个字符显示 `API Error: 429 {"type":"error",…` 外壳、把后半句挤出 200 字的截断。`usage_limit` 文案补「每月」。
  - 真正短暂的照旧重试：Kimi "We're receiving too many requests"、"concurrent request limit"、"engine is currently overloaded"，以及 Anthropic 的 429 / 529。
- **前后对比**（`TestClassifyProviderQuotaAndPlan`：16 条官方文档原文按 Claude Code 的包装方式 + 1 条 Kimi 原生格式 + 1 条 Claude Code 模型错误；`TestScheduledProviderQuotaNotRetried`：mock Claude 跑定时任务）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 分类正确且不重试 | 1 / 16（只有 GLM 1308） | 16 / 16 |
| 一次定时触发启动 Claude Code（4 种：Kimi 5 小时额度、Kimi 余额不足、Kimi 403 套餐不含模型、DeepSeek 402） | 各 3 次 | 各 1 次 |
| 运行页「服务商原文」里的外壳 | 76 字（`API Error: 429 {"type":…`） | 0 |
| 短暂限流（3 条 Kimi + Anthropic 529） | 重试 | 照旧重试 |

- **参考**：Kimi Code 文档 Error Reference（kimi.com/code/docs/en/kimi-code/error-reference，原文与「重试无用 / 稍后重试」的分组）、Z.ai 文档 Errors Overview（docs.z.ai/api-reference/api-code：1113 / 1308 / 1309 / 1310）、DeepSeek API 文档 Error Codes（402 Insufficient Balance）。只用了文档里的报错原文做匹配，没有抄代码。
- **测试**：`internal/policy/classify_provider_test.go`（上表 16 + 2 条不重试，6 条照旧重试：Kimi 3 条短暂限流、529、含 "you've reached your goal" 与 "balance sheet" 的普通退出）；`internal/app/provider_quota_retry_test.go`（改前 4 种各 3 次运行，改后 1 次、熔断计 1 次）；`internal/webui/errinfo_test.go`（`run_model_unavailable` 在类别清单里、文案有 `{detail}`；JSON 的 `message` 取出并解码 `\u0022`，坏 JSON 退回整行；`usage_limit` 中文文案）。`go test ./...`、`go vet`（`internal/policy`、`internal/webui` 另跑 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **不是界面布局改动**：只是运行页 / 暂停提示条 / 通知里的说明文字换成对的类别，没有截图。

**心得**：用状态码判断是否重试，对第三方服务商不可靠：Kimi 和智谱把「额度几小时后才恢复」「没钱了」「套餐不含这个模型」都塞进 429 / 403，官方文档自己也说要看原文而不是状态码。测试用的 mock Claude 把 `TIDEBOT_MOCK_FAIL_MSG` 原样拼进 JSON，带引号的报错会让 mock 输出坏 JSON（结果按「进程退出」重试），端到端测试只能用不带引号的原文，带 JSON 的形式放在分类单元测试里。

**后续想法**：
- 阿里云百炼 Coding Plan、MiniMax 的额度用完原文还没收集，可同样补进来。
- `usage_limit` 熔断后仍要手动恢复；Kimi / GLM 原文里带重置时间（GLM 有具体时刻），可考虑到点自动恢复（仍是「先观察」）。
- Kimi 400 "The request was rejected because it was considered high risk"（安全策略拦截）现在仍按进程退出重试，可单独归类。
- mock Claude 可改用 `jq -n --arg` 之类正确转义失败原文，端到端测试就能覆盖 JSON 形式。

## 2026-12-10 06:00 Pacific/Honolulu (HST)：服务商内容安全审查拒绝的运行不再当成「进程异常退出」重试；会话里被拒后可「开新上下文」（BUG，资源浪费 / 会话不可用）

接 02:00 那轮的后续想法「Kimi 400 "…considered high risk"（安全策略拦截）现在仍按进程退出重试，可单独归类」。查官方文档时发现 Claude Code 自己、DeepSeek、智谱 GLM 都有同类拒绝，而且 Claude Code 的 Usage Policy 检查看的是整段对话。

- **问题**：
  - 定时运行：内容安全拒绝对同样的提示词 / 技能 / 读到的内容是确定性的，但 `policy.Classify` 把 Claude Code / Kimi / GLM 的原文归为 `process_exit`（重试 2 次，一次触发跑 3 次），DeepSeek 的 "Content Exists Risk" 归为 `invalid_request`（运行页说「请求无效」）。
  - 会话：Claude Code 文档写明「检查看整段对话，在同一会话里再发消息通常还会被拒；`--resume` 也一样」。会话每一轮都 `--resume`，一被拒就和上下文溢出一样永久卡住，而「开新上下文」提示条只认 `run_prompt_too_long`。
- **改法**（只是分类与提示，不加任何限制）：
  - `policy.contentFilter`：Claude Code 的 "appears to violate our Usage Policy"、"flagged this message for a cybersecurity topic"（及 2.1.203 前的 "safeguards flagged this message"）、Kimi 的 "rejected because it was considered high risk" / `"content_filter"`、DeepSeek 的 "Content Exists Risk"、智谱 1301 中文原文与流式 `"finish_reason":"sensitive"`；新类别 `content_filter`，不重试，排在 `invalid_request` 之前。
  - 运行页 `wfe.run_content_filter`（中英），带服务商原文（`providerLine`，GLM 的 JSON 只取 message）；暂停提示条 `pz.cls.content_filter`、通知 `notify.cls.content_filter`。
  - 会话提示条 `rcCtxHtml` 改为按错误码查表：`run_content_filter` 显示「服务商的内容安全审查拒绝了这段对话，继续发送通常还会被拒。」+「开新上下文」，tooltip 说明审查看整段对话、草稿和记录保留；开新上下文后的说明与溢出共用。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| 9 条官方原文的分类（`TestClassifyContentFilter`） | 8 条 `process_exit`（重试）、1 条 `invalid_request` | 9 / 9 `content_filter`，不重试 |
| 一次定时触发遇到拒绝（`TestScheduledContentFilterNotRetried`，3 种原文） | 每种 3 次运行 | 每种 1 次，熔断计 1 次 |
| 会话最后一轮被拒 | 无出口，之后每条都被拒 | 提示条 + 1 次点击开新上下文 |

- **测试**：`internal/policy/classify_filter_test.go`（9 条原文 + 4 条近似但不是拒绝的不变：「usage policy doc」「high risk items」、普通 invalid_request、GLM 用量上限）；`internal/app/content_filter_retry_test.go`；`errinfo_test.go`（类别清单、`{detail}` 占位、GLM JSON 取 message、多行只取首行）；`chat_fresh_context_test.go`（过滤时提示条与按钮、重置后说明、原型属性名不误中）。`go test ./...`、`go vet ./...`（`internal/{policy,webui,app}` 另跑 GOOS=windows/darwin）、`gofmt -l`、`node --check`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，演示数据 + mock 失败原文，1024×655，无横向滚动、无页面错误，悬停提示条文字）：`/workspace/tidebot-screens/2026-12-10-chat-content-filter-{graphite-light-zh-CN,graphite-light-en,tide-light-zh-CN,midnight-dark-zh-CN}-1024x655.png`（不进仓库）。英文原句较长时提示条折成两行（58px），已缩短为一行（46px，与溢出一致）。

**参考**：Claude Code 官方错误说明（code.claude.com/docs errors：Usage Policy refusal，非交互模式建议换说法开新会话、不要 `--resume`）；Kimi 开放平台错误码（`content_filter`）；智谱内容安全文档（1301、`finish_reason: sensitive`）。只借说法与判断，不涉及代码。

**心得**：「同一个输入下次还会一样」的失败都不该重试，而它们往往藏在 400 / 进程退出里，只能靠原文识别；会话类的「恢复上一段对话」对这种失败尤其脆弱，判断「要不要给开新上下文」应按错误码查表，而不是写死一个码。演示实例里失败的第一轮不会留下 Claude 会话 id（显示的是「已重置」），截图要先成功一轮再失败。

**后续想法**：
- 智谱 1301 的 `contentFilter.role` 能区分是输入还是模型输出触发，可在说明里点明（输出触发时换说法未必有用）。
- 阿里云百炼、MiniMax 的内容审查原文（如 `data_inspection_failed`）还没收集。
- 演示截图脚本的主题切换：`mode: system` 下要配合 `color_scheme` 才能看到午夜深色；可写进截图脚本模板。

## 2026-12-10 09:57 Pacific/Honolulu (HST)：卸载插件时一并删除 AI 生成 / 迭代对话；同 id 的新插件不再显示旧对话；保留数据卸载不再留下版本文件夹（BUG，数据残留 / 缺少清理）

前几轮都在失败分类上，这轮换到清理。按表查「谁在删」：`plugin_ai_messages`（AI 生成插件时写下的需求和摘要）在整个代码里只有 INSERT 和 SELECT，没有 DELETE，也没有外键。

- **问题**：
  - 卸载插件（WebUI 的卸载总是不保留数据）删了版本、kv、文件夹，却留下 AI 对话行。之后再装同 id 的插件（再让 AI 生成同一个想法、从目录或压缩包安装），「AI 迭代」抽屉的对话区就列出上一个插件的需求原文，版本号为空（版本行已删，LEFT JOIN 落空）。卸载后用户写的需求原文也一直留在库里。
  - `Uninstall(keepData=true)`（RPC 可传 `keep_data`）删了版本行，却把 `<plugins>/<id>/<hash16>` 版本文件夹全留在磁盘上，再无任何入口能回收。
- **改法**（不加任何限制）：
  - `plugin.Store.Uninstall` 删除该插件的 `plugin_ai_messages`；`keepData` 时只留 `data/`，其余（版本文件夹）删掉。
  - `plugins.ai.messages` 改为 JOIN 本插件现存的版本，旧对话即使还在库里也不再显示。
  - `rowprune` 新增 `plugin_ai_messages_orphan`：插件行已不存在、超过 1 天的对话行在每 6 小时清理 / 设置 › 数据里删除（旧版本留下的行），预览计数同步。插件行在写对话之前就已存在，1 天宽限不会和正在进行的安装冲突。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| 卸载后库里该插件的 AI 对话行（`TestPluginUninstallDropsAIConversation`） | 2 / 2 留下 | 0 |
| 同 id 新插件的「AI 迭代」对话区 | 列出旧插件 2 条（无版本号） | 0 条 |
| 指向已不存在版本的对话行（`TestPluginAIOrphanMessagesPruned`） | 显示 | 不显示 |
| 旧版本留下的孤儿行（超过 1 天） | 永久 | 下一次清理删除 |
| `keepData` 卸载后的版本文件夹（`TestUninstallKeepDataDropsVersionFolders`） | 2 / 2 留下 | 0，`data/` 保留 |

- **测试**：`internal/app/plugin_ai_messages_cleanup_test.go`、`internal/plugin/uninstall_cleanup_test.go`（改前 3 条均失败）。`go test ./...`、`go vet`（`internal/app`、`internal/plugin` 另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动，不是界面改动**（抽屉只是少显示了不该显示的行）。

**心得**：按「每张表有没有 DELETE」扫一遍比按功能找更快发现残留；没有外键的子表（`plugin_ai_messages`、`plugin_kv`）在父行删除时最容易漏。

**后续想法**：
- 其余只有 INSERT 没有 DELETE 的表还有 `capability_events`（每个扩展只读最新 200 条）、`pending_confirmations`、`amendment_messages`、`canary_runs`、`run_flags`，待逐个确认是否随父行删除或需要保留期。
- 待审阅（从未批准）的插件版本被放弃时，版本文件夹是否回收，待查。

## 2026-12-10 13:59 Pacific/Honolulu (HST)：Qwen / 阿里云百炼（按量付费与两个 Coding Plan 预设）的额度用完、欠费、模型不可用、内容审查拒绝不再当成「请求过于频繁」「进程异常退出」重试（BUG，资源浪费 / 暂停原因误导）

接 02:00、06:00 两轮的后续想法「阿里云百炼 Coding Plan 的额度用完原文、内容审查原文（`data_inspection_failed`）还没收集」。内置预设里有 3 个百炼（`qwen`、`qwen-coding`、`qwen-coding-intl`），MiniMax 不是预设，这轮不做。

- **问题**：`policy.Classify` 不认百炼的说法：
  - Coding Plan 每 5 小时 / 每周 / 每月额度用完（`hour/week/month allocated quota exceeded`，429）按 `rate_limit` 重试，要等几小时到下个月才恢复；
  - 欠费（`Arrearage`「Access denied, please make sure your account is in good standing.」、`isv.OUT_OF_SERVICE`）、免费额度用完即停（`AllocationQuota.FreeTierOnly`）、业务空间账单逾期 / 未订购按 `process_exit` 或 `rate_limit` 重试；
  - 阿里云「预算管理」达预算即停（`BudgetLimitExceeded`，原文含 budget）被当成 tidebot 自己的预算（`budget`），运行页叫人去看 tidebot 的花费设置；
  - 模型无权限 / 不存在（`Model.AccessDenied`、`Model not exist.`、`ModelNotFound`）、`DataInspectionFailed`（绿网拦截输入或输出）按 `process_exit` 重试，OpenAI 兼容形式的拦截被说成「请求无效」。
  一次定时触发跑 3 次，熔断暂停原因写错。
- **改法**（只改分类，不加任何限制）：
  - `usageLimit` 认 Coding Plan 的 `hour/week/month allocated quota exceeded` 与 `usage allocated quota exceeded`（短时资源消耗限流，官方说通常一小时后恢复，1 / 5 分钟后重试无用）；`concurrency allocated quota exceeded` 与按量付费的 TPM 限流「Allocated quota exceeded, please increase your quota limit.」照旧重试。
  - `providerBilling` 补欠费、`isv.out_of_service`、免费额度用完即停、阿里云预算管理达预算、预付费 / 后付费账单逾期、`Commodity has not purchased yet`（排在 `moneyBudget` 之前，所以不再算 tidebot 预算）。
  - `modelUnavailable` 补 `Model access denied`、`Model not exist`、`Model can not be found`、`does not exist or you do not have access to it`、`Access to model denied`、`Free allocated quota exceeded`（该模型免费额度用完且不支持按量付费，文档建议换模型）。
  - `contentFilter` 补 `data_inspection_failed` / `DataInspectionFailed` / 「data may contain inappropriate content」；`throttling.data_inspection`（审查服务限流）仍是 `rate_limit`，`internal_error.data_inspection` 仍是 `server_error`。
  - `rate_limit` 认 Claude Code 多模型全被限流时的「All models are temporarily rate-limited」（之前也重试，但类别是 `process_exit`）。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| 19 条百炼官方原文的分类（`TestClassifyDashScope`） | 0 / 19 正确（9 条 `rate_limit`、8 条 `process_exit`、1 条 `budget`、1 条 `invalid_request`） | 19 / 19，不重试 |
| 一次定时触发（`TestScheduledDashScopeNotRetried`，额度 / 欠费 / 模型无权限 / 内容审查 4 种） | 每种 3 次运行 | 每种 1 次，熔断计 1 次 |
| 运行页（`TestErrInfoDashScope`） | `run_rate_limit` / `run_process_exit` / `run_budget` | `run_usage_limit` / `run_model_unavailable` / `run_content_filter`（带 JSON 里的 message）/ `run_billing_error` |
| 短暂限流 7 条（并发、TPM、RPM、审查限流、全部模型限流、审查 500） | 重试 | 照旧重试 |

- **参考**：阿里云百炼帮助中心「错误码」（help.aliyun.com/zh/model-studio/error-code：Arrearage、AllocationQuota.FreeTierOnly、BudgetLimitExceeded、Throttling.*、DataInspectionFailed、ModelNotFound、Model.AccessDenied、「Coding Plan」一节）。只用文档里的报错原文做匹配，没有抄代码。
- **测试**：`internal/policy/classify_dashscope_test.go`（19 条不重试 + 7 条照旧重试）、`internal/app/dashscope_retry_test.go`（改前 4 种各 3 次运行）、`internal/webui/errinfo_dashscope_test.go`（改前 5 / 6 条错）。`go test ./...`、`go vet`（`internal/{policy,webui}` 另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是界面改动**：只是运行页 / 暂停提示条 / 通知里的说明换成对的类别，文案沿用已有的中英文，没有截图。

**心得**：百炼把「TPM 限流」和「Coding Plan 额度用完」都叫 `Throttling.AllocationQuota`、都回 429，只能靠 message 里 `hour/week/month` 前缀区分；同一个 code 下有的该重试有的不该，按 code 分类不可靠。服务商的「预算」和 tidebot 的「预算」同名，`providerBilling` 必须排在 `moneyBudget` 之前。

**后续想法**：
- 百炼的「You exceeded your current quota, please check your plan and billing details.」在百炼是 TPM 限流（应重试），在 OpenAI 是额度用完；现在因含 billing 归为 `billing_error`，可按服务商区分（需要把运行的 provider 传进分类）。
- MiniMax 若加入预设，再收集它的额度 / 审查原文。
- Coding Plan 的周额度在每周一 00:00（UTC+8）重置、月额度在订阅日重置，可在 `usage_limit` 说明里给出预计恢复时间。

## 2026-12-10 18:14 Pacific/Honolulu (HST)：首页「接下来 24 小时」和「任务 · 最近 10 次」标出「技能已不存在」（BUG，必败控件没有提示）

接 12-09 21:54 那轮的后续想法「首页『最近任务』卡片可带『技能已不存在』标记」。任务列表、任务页、按钮页、工作流页都已标出，首页却还没有：首页「接下来 24 小时」把技能已不存在的任务照常列成即将运行，展开「任务 · 最近 10 次」也看不出异常，要进任务列表才知道。

- **改法**（只加提示，不加任何限制）：
  - `/api/dashboard`：`next` 里每条即将运行的记录、`tasks` 里每个未暂停的任务，新增 `skill_missing`（名字列表）和 `workflow`（工作流任务，决定 tooltip 措辞）。判断复用任务列表的 `taskSkillMissing`，同一请求内按「技能@版本」「工作流@版本」缓存；每个不同任务只读一次。`/api/schedule`、`/api/overview` 的 `schedule` 走同一个 `upcoming`，也带上。
  - 首页：「接下来 24 小时」每行的时间 / 计划说明后面、「任务 · 最近 10 次」任务名后面，画与任务列表同一个红色小标签「技能已不存在」（新增 `homeSkillPill` 转调 `taskSkillPill`，tooltip、转义、中英文案一致）；已暂停的任务照旧显示暂停标签。手动跳过一次后原地重画该行，标签保留。
  - 注意：数据库连接池只有 1 个连接（`SetMaxOpenConns(1)`）。最初把读任务放在遍历 `tasks` 查询结果的循环里，请求一直等自己占着的连接，`/api/dashboard` 挂住；改为结果读完、关闭后再逐个读任务。
- **前后对比**（演示数据：3 个任务绑定 `repo-summary`，删掉该技能；1024×655）：

| 位置 | 改前 | 改后 |
|---|---|---|
| 首页「接下来 24 小时」里技能已不存在的即将运行（9 条中 8 条） | 0 / 8 有提示 | 8 / 8 带红标签，tooltip 列技能名与后果 |
| 首页「任务 · 最近 10 次」（6 个任务中 3 个） | 0 / 3 | 3 / 3 |
| `/api/dashboard` 的 `next` / `tasks` 带 `skill_missing` | 无字段 | 有，正常任务不带 |

- **测试**：`internal/webui/home_skill_gone_test.go`（跟随已删技能的定时任务与手动任务、工作流任务的失效步骤标出并带 `workflow`；正常任务、已「技能缺失暂停」的任务不标，暂停任务不在 24 小时列表；node 下 `homeSkillPill` 空时不出、转义、技能 / 工作流两种 tooltip、不出链接；接线与 CSS）。`TestQuietUI`、`TestSkipNextUI` 在 node 里单独跑 `next24Row`，补上它现在调用的两个标签函数。`go test ./...`（48 个包通过）、`go vet ./...`（`internal/webui` 另跑 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py --check` 通过。
- **截图**（Playwright + 系统 Chrome，1024×655，无横向滚动，无页面错误）：`/workspace/tidebot-screens/2026-12-10-home-skill-gone-{before,after}-graphite-light-zh-CN-1024x655.png`、`…-after-graphite-light-en-…`、`…-after-tide-light-zh-CN-…`、`…-after-midnight-dark-zh-CN-…`、`…-{before,after}-health-graphite-light-{zh-CN,en}-…`（不进仓库）。
- **不是性能改动**：首页每次刷新多读一次涉及的任务（去重后），只读。

**心得**：SQLite 连接池设为 1 时，在 `rows.Next()` 循环里再发查询会直接死锁，而且测试表现为整个包超时，不像普通断言失败。以后在遍历结果时要补数据，先把行收进切片、关掉 `rows`，再查。

**后续想法**：
- 12-10 09:57 那轮列出的只有 INSERT 没有 DELETE 的表（`capability_events`、`amendment_messages`、`canary_runs`、`run_flags`）仍待逐个确认。
- 待审阅（从未批准）的插件版本被放弃时，版本文件夹是否回收，待查。
- `.cap-test-*`（扩展连接测试的临时目录）在 `DataDir` 下，崩溃留下的不在启动清理的模式里。

## 2026-12-10 21:56 Pacific/Honolulu (HST)：启动时清掉扩展连接测试崩溃留下的 `.cap-test-*` 临时目录（缺少清理）

接上一轮的后续想法「`.cap-test-*`（扩展连接测试的临时目录）在 `DataDir` 下，崩溃留下的不在启动清理的模式里」。

- **问题**：扩展 › 连接测试遇到 stdio MCP 组件时，在 `<data>/.cap-test-*` 建临时目录，并把它当作被测服务的 `HOME` / `TMPDIR`（`capability_testservice.go`），正常返回时 `os.RemoveAll`。测试最长 10 秒，期间崩溃、强制退出或断电，这个目录就留在数据目录里；被测服务若往 HOME 写状态或缓存（如 npm / uv 缓存），残留可能不小。启动清理 `purgeSkillStages` 已清 `.cap-skill-*`、`dependency-check/analysis-*`、`button-*`，唯独漏了 `.cap-test-*`，之后没有任何入口能回收。
- **改法**（只加清理，不加任何限制）：`purgeSkillStages` 的模式列表加上 `.cap-test-*`，仍只删 `Lstat` 为目录的项（符号链接不跟随）。启动时没有任何连接测试在跑，不会误删正在用的目录。
- **前后对比**：模拟崩溃留下 `.cap-test-456/cache/state.json`，启动清理后（`TestPurgeSkillStages`）：改前留下，改后删除；原有的 `.cap-skill-*` 等照旧删除，`dependency-check` 目录本身保留。
- **测试**：`TestPurgeSkillStages` 扩展（改前失败：`.cap-test-456 left`）。`go test ./...`（48 个包通过）、`go vet ./...`（`internal/app` 另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动，不是界面改动**，没有截图。

**顺带核实（不改代码）**：上一轮列出的只有 INSERT 没有 DELETE 的表：
- `capability_events`：有 `capability_events_no_delete` 触发器，是有意只追加的审计记录，每个扩展只读最新 200 条；不清理。
- `run_flags`：产品代码从不删除 `runs` 行（运行保留策略只删日志 / 产物文件），所以不会成为孤儿，每条运行至多一行。
- `amendment_messages`：删除任务只是归档（`status='archived'`），任务行一直在，且修改记录属于任务历史；不清理。
- `canary_runs`：金丝雀历史；有金丝雀记录的技能在卸载扩展时会被保留（「retained by canary history」），不会留下指向已删技能的行。

**后续想法**：
- 待审阅（从未批准）的插件版本被放弃时，版本文件夹是否回收，仍待查（待审阅的插件在列表里有「待审阅」卡片，可继续审阅或卸载；卸载已会删版本文件夹）。
- 系统临时目录里的 `tidebot-*`（备份、AI 生成插件、插件上传暂存等）崩溃后留下，是否需要启动时按年龄清理，待查（Windows 不会自动清 `%TEMP%`）。
- 恢复备份中途崩溃会在 home 下留下 `.tidebot-restore-*` 日志目录（回滚失败时有意保留供手动恢复），启动时是否提示或清理，待查。

## 2026-12-11 01:51 Pacific/Honolulu (HST)：AI 生成 / 迭代插件的工作区不再残留在系统临时目录；重新生成、安装后、重启后都会回收（缺少清理 / 磁盘浪费）

接上一轮后续想法「系统临时目录里的 `tidebot-*` 崩溃后留下，是否需要启动时按年龄清理」。查下来 AI 插件生成器的 `tidebot-ai-plugin-*` 不只是崩溃才留：正常使用也会留。

- **问题**：
  - 生成的插件工作区放在系统临时目录，要等用户审阅、安装，所以不能用完即删。只有「新建 AI 任务时顺带丢掉超过 1 天的旧任务」才会删它；任务只在内存里，退出或崩溃后这些文件夹永远没人删（Windows 也不会自动清 `%TEMP%`）。
  - 审阅页点「重新生成」、失败 / 取消后点「重试」，会新建工作区并覆盖任务里记的路径，上一个工作区从此无人引用。
  - 安装成功后工作区也不删（已复制进插件库）。
  - 复制已安装版本失败（迭代）时，新建的空工作区没记下来，也删不掉。
- **改法**（不加任何限制）：
  - 工作区（草稿用的 `tidebot-ai-draft-*` 也一样）改放到 `<data>/ai-plugin-work/`。同一数据目录只有一个核心在跑（IPC 单实例），不会误删另一个核心正在用的工作区。
  - 重建时删掉被替换的旧工作区；安装成功后删掉工作区；准备阶段失败时删掉新建的工作区。
  - 启动时（`purgeAIWork`，在 `purgeSkillStages` 之后）清空 `<data>/ai-plugin-work/`：任务只在内存里，重启后这些工作区已经无法审阅或安装。
- **前后对比**（生成 1 次 + 重新生成 2 次 + 安装）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 系统临时目录里新增的 `tidebot-ai-plugin-*`（改前基线测试） | 3 | 0 |
| 安装后仍在的工作区 | 3 | 0 |
| 模拟崩溃留下的 `<data>/ai-plugin-work/` 内容（`TestPurgeAIWork`） | 启动不清理 | 启动清空 |

- **测试**：`internal/app/plugin_ai_work_cleanup_test.go`（`TestAIPluginWorkspacesCleaned`、`TestPurgeAIWork`）。`go test ./...`、`go vet`（`internal/app` 另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是界面改动**，没有截图。

**后续想法**：
- 旧版本留在系统临时目录里的 `tidebot-ai-plugin-*`（本机 `/tmp` 里有测试留下的）没有自动删：同一台机器上另一个数据目录的核心可能正在用系统临时目录，按名字删可能删掉它正在审阅的工作区。可以考虑只删超过很长时间（如 30 天）的，或在文件夹里写所属数据目录后再判断。
- 系统临时目录里其它用完即删的 `tidebot-set-*`、`tidebot-plugin-*`、`tidebot-official-*`、`tidebot-backup-*`、`tidebot-dryrun-*`（最多复制 200 MB）、`plugin-check-home-*`，崩溃时仍会留下，同样有「别的核心可能在用」的问题。
- 恢复备份中途崩溃会在 home 下留下 `.tidebot-restore-*` 日志目录（回滚失败时有意保留供手动恢复），启动时是否提示或清理，仍待查。
- 补记：74d6439 推上去后 CI 的 core（ubuntu 1.26、macos 1.26）失败：新测试在点「重新生成」后立刻等「review」，而 generate 的应答早于后台协程把状态改成「generating」，机器慢时读到的还是上一次的「review」和旧工作区。产品行为没问题；测试改为同时等任务换了工作区再等「review」。本地 `-count=20`、`-race -count=5` 通过。

## 2026-12-11 05:58 Pacific/Honolulu (HST)：备份快照、试运行副本等临时文件夹改放数据目录，崩溃留下的在启动时回收（缺少清理 / 磁盘浪费）

接上一轮后续想法「系统临时目录里其它用完即删的 `tidebot-set-*`、`tidebot-plugin-*`、`tidebot-official-*`、`tidebot-backup-*`、`tidebot-dryrun-*`（最多复制 200 MB）、`plugin-check-home-*`，崩溃时仍会留下，同样有『别的核心可能在用』的问题」。

- **问题**：这些文件夹都是用完即删，但放在系统临时目录：备份时 `VACUUM INTO` 的数据库快照、任务试运行复制的工作目录（最多 200 MB）、技能组合导入解压、官方插件解压、插件上传解压、AI 生成插件自检用的 HOME。操作中途崩溃、强制退出或断电，文件夹就留在系统临时目录，之后没有任何入口回收（Windows 不会自动清 `%TEMP%`）。直接在启动时按名字删系统临时目录不行：同一台机器上另一个数据目录的核心可能正在用。
- **改法**（只挪位置、加启动清理，不加任何限制；与上一轮 AI 插件工作区同一做法）：
  - 新增 `<data>/scratch/`（`internal/app/scratch.go`）。备份快照、试运行副本由 `a.mkdirScratch` 建在这里；技能组合导入经 `skillstore.Service.TempRoot`（app 设为 `scratchRoot`）；官方插件经 `official.StageIn(..., tempRoot)`；插件上传经 WebUI 的 `scratchTemp`；AI 自检经 `plugin.SelfCheckIn(..., tempRoot)`。数据目录放不下时退回系统临时目录，操作照常进行。
  - 启动时 `purgeScratch` 清空 `<data>/scratch/`。同一数据目录只有一个核心在跑，启动时这些操作都还没开始，不会误删正在用的。
  - 旧版本留在系统临时目录里的同类文件夹不自动删（原因同上）。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| 试运行进行中，副本所在位置（`TestScratchFoldersLiveInDataDir`） | 系统临时目录 | `<data>/scratch/tidebot-dryrun-*` |
| 模拟崩溃留下 `<data>/scratch/tidebot-dryrun-1`、`tidebot-backup-2`，启动清理后（`TestPurgeScratch`） | 启动不清理（没有这一步） | 删除；`skillstage` 不动 |
| 备份、试运行、组合导入、官方插件暂存、AI 生成结束后 `<data>/scratch` 与系统临时目录新增 | 0 / 0（正常结束本来就删） | 0 / 0 |

- **测试**：`internal/app/scratch_cleanup_test.go`（`TestScratchFoldersLiveInDataDir`、`TestPurgeScratch`，改前失败）、`internal/webui/scratch_temp_test.go`（上传解压放 `<data>/scratch`，没配数据目录时退回系统临时目录）。`go test ./...`（48 个包通过）、`go vet ./...`（改动的包另跑 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过。
- **不是界面改动**，没有截图。`<data>/scratch` 计入设置 › 数据用量里的「其他」。

**后续想法**：
- 上传超过 8 MB 时 Go 的 `ParseMultipartForm` 会把内容写到系统临时目录的 `multipart-*` 文件，崩溃时同样留下；可以用 `(*http.Request).MultipartReader` 自己读，或接受它（请求结束时 `RemoveAll` 会删）。
- 旧版本留在系统临时目录里的 `tidebot-*`、`plugin-check-home-*` 仍不自动删。
- 恢复备份中途崩溃会在 home 下留下 `.tidebot-restore-*` 日志目录（回滚失败时有意保留供手动恢复），启动时是否提示或清理，仍待查。里面可能有被换下的旧文件，包括密钥文件，不能盲目删。

## 2026-12-11 09:45 Pacific/Honolulu (HST)：`agentd restore` 中途按 Ctrl+C / 关终端不再留下半恢复的安装；设置页的恢复命令改成真实存在的 `agentd restore`（BUG，数据损坏风险 / 命令不可用）

接上一轮后续想法「恢复备份中途崩溃会在 home 下留下 `.tidebot-restore-*` 日志目录，启动时是否提示或清理」。查下来最常见的「崩溃」是用户自己按 Ctrl+C：

- **问题**：
  - `agentd restore` 没有处理信号。Ctrl+C、关掉终端（SIGHUP）、`kill`（SIGTERM）直接结束进程，`restoreBackup` 里负责回滚的 `defer` 不会执行。中断在「解压到日志目录」时：日志目录（含备份里的数据库副本，带口令时还有密钥文件）留在 home 下，之后没人删；中断在「换文件之后 / 打开数据库之后」：在用的数据库已被换成备份里的，原数据库只剩日志目录里一个编号文件 `old/000003`，没有任何记录说它原来是哪个文件，也没有生成 `tidebot.db.pre-restore`，等于丢了。打开恢复出的数据库要跑迁移、改路径，备份大时要好几秒，正好是最容易按 Ctrl+C 的时候。
  - 设置 › 数据与备份 › 恢复写的命令是 `agentctl backup restore <file>`，这个子命令不存在：agentd 停着（恢复要求的）时报「连不上 agentd」，开着时报「用法：agentctl backup ls|create|delete」，照着页面操作走不通。
- **改法**（不加任何限制）：
  - `RestoreBackup` 用 `signal.NotifyContext` 接住 Interrupt / SIGTERM / SIGHUP（Windows 上 Ctrl+C、关控制台窗口也走这里），恢复在下一个检查点（开始、每个文件解压前、换完文件后、数据库处理完后）停下，返回「restore interrupted; the existing installation was left as it was」，由原有的 `defer` 回滚。换文件本身是一串 rename，不会被打断到一半。
  - 日志目录里写 `journal.json`：建目录时 `phase: staging`；换文件前改成 `replacing` 并列出每个编号文件对应的原路径（先写临时文件再 rename）。回滚失败时报错里带上 `journal.json` 的位置，手动恢复有据可查。
  - 下次 `agentd restore` 开始前、以及核心启动时（`purgeRestoreJournals`，在 `purgeScratch` 之后），删掉 `phase` 为 `staging` 的日志目录（还没动过在用的文件）；`replacing`、旧版本留下的（没有 `journal.json`）、读不了的一律保留，启动时在日志里给出路径提示，绝不盲删（里面可能是被换下的唯一一份文件）。
  - 设置页恢复一行改为 `agentd restore <file.agentbak>`，「带密钥的备份要把口令放进 `TIDEBOT_BACKUP_PASSPHRASE`、原数据库保留为 `tidebot.db.pre-restore`、中途中断会回滚」放在 tooltip（WebUI 文案不写具体按键，`TestPlatformKeys`；命令行提示照写 Ctrl+C）（`row()` 新增可选 `tip`，转义、可 Tab 聚焦）。`agentctl backup restore [文件]` 在连 agentd 之前就给出同样的指引（中英），不再报「连不上」或用法错误。
- **前后对比**（`TestRestoreSurvivesSignal`：真 `RestoreBackup` 跑在子进程里，在不同检查点给自己发信号；已有 `tidebot.db`、`config.yaml`）：

| 场景（4 种：解压时 / 换文件后 / 数据库处理后 SIGINT，换文件后 SIGTERM） | 改前 | 改后 |
|---|---|---|
| 进程被信号直接杀死、不回滚 | 4 / 4 | 0 / 4（返回 interrupted） |
| 在用的数据库被换掉、原库只剩无名编号文件 | 3 / 4 | 0 / 4 |
| 留下 `.tidebot-restore-*` 日志目录 | 4 / 4 | 0 / 4 |
| `agentctl backup restore x.agentbak`（agentd 停着） | 「连不上 agentd」 | 指向 `agentd restore x.agentbak` |

- **测试**：`internal/app/backup_restore_signal_test.go`（unix，子进程 + 真信号，改前 4 个子测试全失败）、`internal/app/backup_restore_journal_test.go`（三个检查点取消都回滚且不留目录、换文件时 `journal.json` 列出数据库的原路径；`purgeRestoreJournals` 只删 staging，保留 replacing / 旧版无 journal / 坏 json / 不相干目录 / 同名文件）、`cmd/agentctl/backup_restore_test.go`（中英、带不带文件、不连 agentd）、`internal/webui/settings_restore_cmd_test.go`（源码与打包后的 app.js 不再出现 `agentctl backup restore`，tip 转义，中英文案）。`go test ./...`、`go vet`（`internal/app`、`cmd/...` 另跑 GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py`、`build-webui.py` 通过。
- **截图**（Playwright + 系统 Chrome，1024×655，悬停显示 tooltip，无横向滚动、无页面错误）：`/workspace/tidebot-shots/2026-12-11-settings-restore-cmd-{graphite-light-zh-CN,graphite-light-en,tide-light-zh-CN,midnight-dark-zh-CN}-1024x655.png`（不进仓库）。
- **不是性能改动**。

**参考**：SQLite 的回滚日志（sqlite/sqlite `src/pager.c` 的 hot journal：日志里记下原页面，下次打开时据此判断要不要回滚）——这里借「日志自带阶段和映射，下次启动按阶段决定删还是留」的思路；只借思路，不抄代码。

**心得**：Go 程序默认收到 SIGINT 就直接退出，`defer` 不会跑。凡是靠 `defer` 回滚的离线命令，都要先把信号接住变成 context 取消，否则「事务性」只在不按 Ctrl+C 时成立。这类问题用「子进程里给自己发真信号」的测试最直接，进程内的取消测试证明不了。

**后续想法**：
- `SIGKILL` / 断电发生在换文件之后，现在能留下带映射的 `journal.json` 并在启动时提示，但仍要手动恢复；可以考虑 `agentd restore --resume` 按 `journal.json` 自动回滚。
- 两个 `agentd restore` 同时对同一 home 跑时，后一个会删掉前一个还在 staging 的日志目录（本来就会互相覆盖，恢复要求 agentd 停着；可以加一个 home 级的文件锁）。
- 启动时的「有恢复日志待处理」目前只写日志；可以在设置 › 数据与备份里显示一条提示。

## 2026-12-11 13:58 Pacific/Honolulu (HST)：免打扰时段里退出 / 重启桌面应用，结束时的汇总通知不再丢失（BUG，设置说明与行为矛盾）

接 12-08 22:30 那轮的后续想法「桌面攒着的计数只在内存里：时段内退出桌面应用会丢掉汇总」。这几轮一直在做临时目录 / 恢复，这轮换到通知。

- **问题**：桌面应用在免打扰时段里把非紧急通知攒在内存（`app.desktopHeld`），时段结束时弹一条「免打扰时段攒下的 N 条通知」。夜里退出桌面应用、系统更新重启、崩溃，攒下的计数和标题就没了：重开后如果时段已过，什么都不弹；如果还在时段里，结束时只汇总重开之后的条数。设置说明写的是「时段内的通知先攒着，结束时汇总发出（含桌面系统通知）」，铃铛里每条还在，但早上的那条提醒没了。
- **改法**（不加任何限制）：
  - 攒下的条数和前 3 个标题同时写进 settings 表的 `desktop.quiet_held`（`{"n":…,"titles":[…]}`，每攒一条写一次，本地小行）；每个进程第一次用到时读回来，与内存里的合并。汇总弹出后写成 `null`，下次启动不会再弹。
  - `WatchDesktop` 启动时先检查一次：退出时还欠着汇总、重开时时段已过，立即弹出，不用再等一分钟的 tick。
  - 存的值损坏（非 JSON、负数）时忽略，不弹；标题超过 3 个只取前 3 个。读失败时下次再读，不当作「没有」。
- **前后对比**（免打扰 22:00-08:00，桌面应用）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 23:00 起攒 4 条，夜里重启，07:00 再攒 1 条，08:00 汇总（`TestDesktopQuietHeldSurvivesRestart`） | 「1 条通知」，前 4 条不提 | 「5 条通知」，列前 3 条 + 「另有 2 条」 |
| 攒 2 条后退出，09:30 打开桌面应用（`TestWatchDesktopOwedAtStart`） | 0 条汇总 | 启动时 1 条「2 条通知」 |
| 汇总弹过之后再重启 | — | 不重复弹 |

- **测试**：`internal/app/desktop_quiet_restart_test.go`（改前前两条失败：`summary after restart: true "…1 条通知"`、`owed summary not shown at start`；另测损坏的存储值被忽略、标题截到 3 个）。原有 `TestDesktopQuietHeld`、`TestDesktopQuietOff`、`TestWatchDesktop` 不变通过；`-race -count=3` 通过。`go test ./...`、`go vet ./internal/app`（另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动，不是界面改动**（只是系统通知），没有截图。

**心得**：「攒着、到点再发」这类延迟动作，只要跨越的时间比进程的寿命长（一夜），状态就不能只放内存；渠道那边攒的通知本来就在通知表里（`queued` / `held`），桌面这条出口当初漏了同样的落盘。

**后续想法**：
- 桌面应用没开着的那段时间里核心也没跑，不会有新通知；但服务器模式下核心在跑、桌面只是另开的窗口时，桌面不会补弹这段时间的通知（铃铛有），是否需要待观察。
- 点系统通知打开对应运行 / 铃铛（多轮遗留）。

## 2026-12-11 18:00 Pacific/Honolulu (HST)：百炼的 TPM 限流「You exceeded your current quota…」不再当成「服务商余额不足」，定时运行和工作流节点照常重试（BUG，误报暂停原因 / 不该失败的运行失败）

接 12-10 13:59 那轮的后续想法「百炼的『You exceeded your current quota, please check your plan and billing details.』在百炼是 TPM 限流（应重试），在 OpenAI 是额度用完；可按服务商区分（需要把运行的 provider 传进分类）」。

- **问题**：百炼官方错误码里，`Throttling.AllocationQuota` / `insufficient_quota`（429）有两种说法：「Allocated quota exceeded, please increase your quota limit.」和 OpenAI 原句「You exceeded your current quota, please check your plan and billing details.」，原因都是每秒 / 每分钟 Token 数（TPS/TPM）限流，一分钟内恢复。前一种照常按 `rate_limit` 重试；后一种因为含 `billing` 被 `policy.Classify` 归为 `billing_error`：用 Qwen 预设的定时任务碰上 TPM 限流直接失败、不重试、计入熔断，运行页说「服务商账户余额不足」，叫人去充值一个有钱的账户。同一句话在 OpenAI（经代理接入时）确实是余额用完，不能一律改成限流。
- **改法**（只改分类，不加任何限制）：
  - `policy.ClassifyAt(msg, baseURL)`：`Classify(msg)` 等于 `ClassifyAt(msg, "")`。只有服务商的 base URL 是百炼（`*.aliyuncs.com` 下有 `dashscope` / `dashscope-*` 一级，覆盖 3 个 Qwen 预设和 dashscope-intl / -us 等自定义地址；`dashscope.aliyuncs.com.evil.x`、`notdashscope.aliyuncs.com` 不算）且消息含 `exceeded your current quota`、又不是欠费 / Coding Plan 额度用完时，才归为 `rate_limit`（可重试）。其它服务商、不知道服务商时行为不变。
  - 定时运行（`runWithPolicy`）：失败时按任务实际用的服务商（抽出 `taskProviderName`，与 `runTaskTriggerOn` 同一判断：任务规格 → 旧 provider_id 列 → 默认）取 base URL 再分类。
  - 工作流节点重试：`workflow.Service.ProviderBaseURL` 钩子（app 接 `providerBaseURL`），按本次运行的服务商分类。
  - 运行列表 / 运行详情的 `error_info`：只有当前页有含这句话的错误时，才在结果集关闭后（连接池只有 1 个连接）列一次服务商，按运行记录的 `provider_name` 重新解释；服务商已删的仍按余额不足显示。
- **前后对比**：

| 场景 | 改前 | 改后 |
|---|---|---|
| Qwen 预设的定时任务碰上「You exceeded your current quota…」（`TestScheduledDashScopeQuotaRetried`，RetryMax 默认 2） | 1 次运行、不重试、计熔断 1 次 | 3 次运行（照常重试） |
| 同一句话、非百炼服务商 | 1 次 | 1 次（不变） |
| 工作流节点 RetryMax=2，百炼服务商（`TestNodeRetryUsesProviderBaseURL`） | 调用 1 次 | 3 次；Anthropic / 未知仍 1 次 |
| 15 组「3 种原文 × 5 个百炼地址」分类（`TestClassifyAtDashScopeQuota`） | 0 / 15 为 `rate_limit` | 15 / 15 |
| 运行页 `error_info`（`TestRunErrorInfoDependsOnProvider`） | 百炼的运行 `run_billing_error` | `run_rate_limit`；代理 / 已删服务商仍 `run_billing_error`；一页只列一次服务商，没有这类错误时 0 次 |

- **参考**：阿里云百炼帮助中心「错误码」（help.aliyun.com/zh/model-studio/error-code，`Throttling.AllocationQuota/insufficient_quota` 一条的两种原文与「TPS/TPM 触发限流」的原因）。只用文档里的报错原文做匹配，没有抄代码。
- **测试**：`internal/policy/classify_provider_quota_test.go`、`internal/app/dashscope_quota_retry_test.go`、`internal/workflow/retry_provider_test.go`、`internal/webui/errinfo_provider_quota_test.go`（把 `ClassifyAt` 的新分支关掉时，前两个失败：15 条 want rate_limit、`qwen (DashScope): runs = 1, want 3`）。`go test ./...`（全部通过）、`go vet ./...`（`internal/{policy,app,webui,workflow}` 另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动，不是界面改动**（运行页说明换成已有的「请求过于频繁」文案），没有截图。

**心得**：服务商兼容 OpenAI / Anthropic 的报错格式时，会连原文一起照搬，但含义可以完全不同（同一句话：OpenAI 是没钱，百炼是一分钟的限流）。只看消息分类到这一步就不够了，得知道是谁回的；把 base URL 作为可选参数传进分类，旧调用不用改。

**后续想法**：
- 会话轮次（`chat_sessions.go` 的 `explainError`）、工作流运行页节点的 `error_info` 仍只按消息解释，百炼的这句话在那里还显示「余额不足」（重试已对）；可按会话 / 工作流运行的服务商同样处理。
- 运行记录只存服务商名字，服务商被删或改了地址后无法再判断；如果以后还有按服务商区分的分类，可考虑在运行行记下 base URL 的主机名。
- 百炼 Coding Plan 的周额度 / 月额度可在 `usage_limit` 说明里给出预计恢复时间（上轮遗留）。

## 2026-12-11 21:52 Pacific/Honolulu (HST)：会话轮次、工作流运行与步骤的报错也按服务商解释，百炼 TPM 限流不再在这里显示「余额不足」（BUG，说明与重试行为矛盾）

接 18:00 那轮的后续想法「会话轮次（`explainError`）、工作流运行页节点的 `error_info` 仍只按消息解释，百炼的这句话在那里还显示『余额不足』（重试已对）」。同一条运行，运行页说「请求过于频繁」，会话里和工作流执行页却说「服务商账户额度不足」，引导用户去充值一个有钱的账户；工作流引擎其实已经把这一步当限流重试了。

- **改法**（只改显示，不加任何限制）：
  - `internal/webui/api_dto.go`：抽出 `providerBaseLookup`（第一次用到才列服务商，一页 / 一个会话最多列一次）和 `explainAtProvider`（只在消息是按服务商区分的那几句、且服务商地址已知时才重算）。包装类代码（`wf_node`「node a: …」、`wf_child_run`「步骤运行失败：…」）保留自己，复制后只重算 `cause`，不改共享的 errInfo。运行页 `explainForProviders` 改用同一套。
  - 会话：`GET /api/chat-sessions/{id}` 与运行页内嵌的会话，每轮按该轮运行的 `provider` 解释（`chatSessionDetail` 改为 Server 方法）。
  - 工作流：`/api/workflow-runs`、`/api/workflow-runs/{id}`、任务页的工作流运行列表，运行和每个步骤都按运行的 `provider` 解释（步骤与运行同一服务商，与引擎判断重试一致）。
- **前后对比**（同一句百炼 TPM 限流原文）：

| 位置 | 改前 | 改后 |
|---|---|---|
| 会话轮次（服务商 qwen / 默认百炼） | `run_billing_error`「额度不足」 | `run_rate_limit`「请求过于频繁」 |
| 工作流步骤（qwen） | 步骤运行失败：额度不足 | 步骤运行失败：请求过于频繁 |
| 工作流运行（qwen） | node a > 步骤 > 额度不足 | node a > 步骤 > 请求过于频繁 |
| 非百炼服务商（proxy / kimi-coding） | 额度不足 | 不变 |
| 没有这类报错的会话 / 列表列服务商次数 | 0 | 0（有则每页 1 次） |

- **测试**：`internal/webui/errinfo_provider_quota_views_test.go`（会话 5 轮：百炼、代理、默认、普通限流、成功；工作流 qwen / kimi-coding 两次运行的三层 cause 与步骤两层；列表只列一次服务商；不改原 errInfo）。把 `explainAtProvider` 关掉时新测试与原运行页测试共 4 个失败。`go test ./...`、`go vet ./internal/webui`（另跑 GOOS=windows/darwin）、`gofmt -l` 通过。
- **不是性能改动；界面只换已有文案**，没有截图。

**心得**：同一条报错会出现在运行页、会话、工作流执行页三处，分类只在一处接上服务商就会自相矛盾。按服务商重算放在一个函数里，三处调用，包装层只重算 cause，以后新增的服务商相关分类也只改 `providerDependent` 一处。

**后续想法**：
- 铃铛 / 渠道里「运行失败」通知正文的原因说明是否也按消息分类（若是，同样需要服务商），待查。
- 运行记录只存服务商名字，服务商被删或改地址后无法再判断（上轮遗留）。
- 百炼 Coding Plan 的周额度 / 月额度可在 `usage_limit` 说明里给出预计恢复时间（上轮遗留）。

## 2026-12-12 01:58 Pacific/Honolulu (HST)：定时运行自动重试时不再每次都发「运行失败」通知，最终失败只发一条并注明重试次数、带上服务商原文（BUG，通知轰炸 / 误报 / 正文无用）

接 12-11 21:52 那轮的后续想法「铃铛 / 渠道里『运行失败』通知正文的原因说明是否也按消息分类」。查下来：通知正文不做分类（所以不需要服务商），但发现两个更实际的问题。

- **问题 1（重复 / 误报）**：`RunPromptEx` 每次运行结束都发 `run_failed`，不管 `runWithPolicy` 接下来会不会重试。默认重试 2 次的定时任务碰上可重试的错误（限流、过载、网络），一次触发在铃铛、聊天渠道 / 邮件、桌面各发 3 条「运行失败」；第一次失败、重试成功的，也先发 1 条「运行失败」（误报），之后什么都不说。
- **问题 2（正文无用）**：Claude Code 报 API 错误后以 1 退出，`err` 只是 `exit status 1`，服务商原文在 `res.ErrorMessage`（运行页显示的那句）。通知正文用的是 `err.Error()`，所以铃铛 / 渠道 / 桌面只写「exit status 1」。
- **改法**（不加任何限制，重试次数、熔断不变）：
  - `runWithPolicy` 改为 `runPolicyAttempt(…, held *Event)`：每次尝试在 ctx 里放一个 `failureSink`，`RunPromptEx` 发现有 sink 时把 `run_failed` 事件交给它（`holdFailure`），不直接发。决定重试时把这条交给下一次尝试（闭包传递，不用全局 map）；不再重试时发出，`Event.Retries` = 之前已重试的次数；重试成功则丢掉，只有成功那条照常（按任务设置）。
  - 重试没能跑起来（tidebot 正在退出、任务暂停、同任务已有等待中的运行、目录被拒）时把手上那条失败发出，不丢；`schedulePolicyRetry` 返回是否排上，没排上同样发出。重试的 ctx 换掉上一次的 sink。
  - 立即运行、按钮、快速运行、会话等不经 `runWithPolicy` 的运行没有 sink，行为不变。
  - 通知正文：`err` 不含 `res.ErrorMessage` 时前面加上它（已按 API key 打码，与运行页同一句）。`Retries > 0` 时，渠道 / 邮件正文开头加「已自动重试 N 次，仍然失败。」（`notify.retried`），桌面通知同样（160 字内），铃铛按 `params.retries` 用查看者的语言显示（`ntf.retried`，只认 1–3 位数字）。
- **参考**：louislam/uptime-kuma `server/model/monitor.js`：监控失败但还有重试次数时状态记为 PENDING，不发通知，重试用完转为 DOWN 才发（`isImportantForNotification`）。只借鉴「重试期间不通知」的思路，没有抄代码。
- **前后对比**（mock claude，`TIDEBOT_MOCK_FAIL_MSG="API Error: overloaded_error"`，RetryMax 默认 2）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 一次触发、3 次都失败 | 3 条「运行失败」 | 1 条，链到最后一次运行，「已自动重试 2 次，仍然失败。」 |
| 第一次失败、重试成功 | 1 条「运行失败」+ 成功通知（按任务设置） | 0 条失败 |
| 不可重试（authentication_failed） | 1 条 | 1 条（正文不变） |
| 通知正文 | `exit status 1` | `API Error: overloaded_error: exit status 1` |
| 带着失败的重试没能跑（正在退出） | — | 发出手上那条，不丢 |

- **测试**：`internal/app/retry_notice_test.go`（`TestScheduledRetryNotifiesOnce` 三种场景 + 渠道 / 桌面正文；`TestHeldFailureSentWhenRetryCannotRun`；`TestHoldFailureOnlyInScheduledAttempt`），在改前的代码上同样场景测得 3 条 / 1 条误报 / 正文 `exit status 1`。`internal/webui/notif_retried_test.go`（node 跑铃铛 `notifText`，中英两种语言；无 retries / 非法值 / 成功通知不变）。`go test ./...` 全部通过，新测试与 `TestRetryThenBreaker`、`TestRunEventCarriesTrigger` `-race -count=3` 通过；`go vet`（app 另跑 GOOS=windows/darwin）、`gofmt -l`、`scripts/check-i18n.py` 通过。
- **界面**：只在铃铛正文前加一句，截图 `/workspace/tidebot-shots/2026-12-12-retry-notice.png`（石墨、中文、1024×655）与 `-en.png`。

**心得**：「要不要通知」应该在「这件事结束了没有」的地方决定。运行层只知道一次尝试失败了，重试策略层才知道整次触发是否结束；把事件先交给策略层（ctx 里的 sink）比在运行层猜更干净，其它入口完全不受影响。

**后续想法**：
- 工作流任务（任务目标是工作流）整次运行结束时不发 `run_finished` / `run_failed`（节点运行被 `TriggerKind == "workflow"` 挡掉，`runTaskWorkflow` 自己也不发）：定时工作流失败只有熔断暂停时才有通知，与「工作流同样」的产品模型不符。下一轮可在 `runTaskWorkflow` 结束时按工作流运行发一条（同样经过 sink，带工作流运行链接）。
- tidebot 退出时已排上但还没跑的重试会丢掉（重启后不补跑），手上的失败通知也随之丢失；运行页有失败记录。可考虑在 `stopPolicyRuns` 时发出这些通知。
- 会话 / 运行对话框的失败通知正文同样受益于 `ErrorMessage`，但仍是英文原文；可考虑在正文前加分类说明（需要服务商，见 `ClassifyAt`）。

## 2026-12-12 06:00 Pacific/Honolulu (HST)：工作流任务的运行结束时发通知，步骤报错带上服务商原文（BUG，与「工作流同样」的产品模型不符 / 不该重试的重试）

接 12-12 上一轮的后续想法「工作流任务整次运行结束时不发 `run_finished` / `run_failed`」。

- **问题 1**：任务目标是工作流时，步骤（节点）的运行在 `RunPromptEx` 里因 `TriggerKind == "workflow"` 不发任务通知（正确：工作流拥有结果），但 `runTaskWorkflow` 自己也什么都不发。定时工作流失败，铃铛 / 渠道 / 桌面 0 条，只有连续失败熔断暂停时才有一条；「成功时也通知」对工作流任务完全无效。
- **问题 2**（写测试时发现）：`executeWorkflowNode` 在 claude 退出 1 时只返回 `exit status 1`，丢掉了 `res.ErrorMessage`（服务商原文）。于是：任务层 `policy.ClassifyAt` 把「认证失败」等不可重试的错误当成进程异常退出，定时工作流任务一次触发跑 3 次；节点层重试同样误判；执行页步骤报错只显示 `exit status 1`，按服务商解释（d636596）无从解释。
- **改法**（不加任何限制）：
  - `runTaskWorkflow` 拆出 `waitTaskWorkflow`，结束后 `notifyTaskWorkflow` 按工作流运行发一条：成功 `run_finished`（花费 = 各步骤运行之和，USD），失败 `run_failed`（正文带工作流的报错）；定时尝试照样经 `holdFailure` 交给重试策略，一次触发只在最终失败时发 1 条并注明重试次数。用户停止（`canceled`）、退出中断（`interrupted`）不发；跑满任务最长时长被停的算失败，与单技能任务一致。事件带 trigger，桌面「定时成功不弹」规则照旧适用。
  - 事件 RunID 是工作流运行 `wfr_…`；铃铛 `notifHref` 按前缀打开 `#/workflow-runs/…`（执行页），其余不变。
  - 节点出错时报错写成「服务商原文: exit status 1」，与单次运行的通知正文同一写法（原文已在 runner 里脱敏）。
- **前后对比**（mock claude，两步工作流任务）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 手动运行成功 | 0 条通知 | 1 条 `run_finished`（链接执行页、带花费） |
| 定时、认证失败（不可重试） | 跑 3 次工作流、0 条通知、步骤报错 `exit status 1` | 跑 1 次、1 条 `run_failed`，正文含 `authentication_failed` |
| 定时、overloaded（可重试） | 跑 3 次、0 条通知 | 跑 3 次、1 条（「已自动重试 2 次」，链最后一次） |
| 用户停止 | 0 条 | 0 条 |

- **测试**：`internal/app/workflow_task_notice_test.go`（`TestWorkflowTaskRunNotifies` 三种场景 + 渠道消息 params.run；`TestWorkflowTaskStoppedNoNotice`），改前第一条断言即失败（`events []`）。`internal/webui/notif_task_link_test.go` 加两条 `wfr_` 用例，`notify_answer_test.go` 同步。`go test ./...` 通过；新测试与 `TestScheduledRetryNotifiesOnce`、`TestTaskRunsWorkflow` `-race -count=3` 通过；`go vet`（app 另跑 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py` + `node --check`、`check-i18n.py` 通过。
- **界面**：只改了铃铛点击的跳转目标，没有截图。

**心得**：「静音子任务、由父级负责结果」的设计要检查父级真的负责了；这里两层都以为对方会发。另外 mock 的 `TIDEBOT_MOCK_STEP_SLEEP` 交给 bash `sleep`，写 `100ms` 会让 mock 直接失败（应写 `0.1`）。

**后续想法**：
- 手动在工作流页点「运行」（不经任务）仍不发通知；长工作流跑完时用户可能已离开，可参照会话「超过 chatNotifyAfter 才通知」的做法。
- 工作流任务的「答案没变就不通知」「通知里带回答」还不生效（`MarkAnswerSame` / `RunResult` 只看 runs 表）；可取末端步骤的输出作为工作流的「回答」。
- 用户停止工作流任务时 `runTaskWorkflow` 返回 `workflow run canceled` 错误，定时路径会不会把它算进熔断，值得核对。

## 2026-12-12 09:52 Pacific/Honolulu (HST)：用户停止定时工作流任务的运行不再计入熔断（BUG，停 3 次任务就被当成「连续失败」暂停）

接 12-12 06:00 那轮的后续想法「用户停止工作流任务时 `runTaskWorkflow` 返回 `workflow run canceled` 错误，定时路径会不会把它算进熔断」。核对结果：会。

- **问题**：单技能任务被停止时 runner 返回 `runner.ErrStoppedByUser`，`runPolicyAttempt` 直接返回（不重试、不计熔断）。工作流任务被停止时 `waitTaskWorkflow` 返回普通错误 `workflow run canceled: workflow stopped by user`，`policy.ClassifyAt` 归为 `unknown`（不重试），但照样 `RecordOutcome(false)`。定时工作流任务被用户停止 3 次（例如每次发现跑偏就停），任务以「连续失败已暂停」暂停，铃铛 / 渠道还会发一条熔断通知。tidebot 退出时被中断的（`interrupted`）同理，只是多数情况被 `policyRunsClosing` 提前挡住。
- **改法**：`waitTaskWorkflow` 的非成功结果经 `workflowRunError` 生成：`canceled` → 包装 `runner.ErrStoppedByUser`，`interrupted` → 包装 `runner.ErrShuttingDown`（`outsideStopError`，`Error()` 保留工作流原话，`Unwrap()` 给哨兵）。于是重试策略、通知、启动重试判断（`retryableStartErr`）都与单技能任务的停止一致。跑满任务最长时长被停的仍是 `taskTimeoutError`（time_limit，计失败），不变。
- **前后对比**（mock claude，两步工作流任务，定时触发后停止 3 次）：

| | 改前 | 改后 |
|---|---|---|
| 熔断计数 | 3 | 0 |
| 任务状态 | paused（连续失败） | active |
| 熔断通知 | 1 条 | 0 条 |
| `runTaskTriggerOn` 返回 | 普通错误 | `errors.Is(err, runner.ErrStoppedByUser)` |

- **测试**：`internal/app/workflow_task_stop_policy_test.go`（`TestScheduledWorkflowTaskStopNoStrike`、`TestWaitTaskWorkflowStopSentinel`），改前两条都失败（3 strikes / paused；非哨兵错误）。`go test ./...` 通过，新测试与 `TestWorkflowTask*` `-race -count=3` 通过；`go vet`（app 另跑 GOOS=windows/darwin）、`gofmt -l` 干净。
- **界面**：无改动，没有截图。

**心得**：「不是任务的错」的判断靠哨兵错误；任何新的运行路径（这里是工作流）返回停止 / 退出时都要包装成同一组哨兵，不然每个下游（重试、熔断、通知、技能指标）都得各自认字符串。

**后续想法**：
- 熔断计数没有「谁触发的」维度：手动「立即运行」失败是否也该计入定时任务的熔断，值得核对（目前手动运行不经 `runPolicyAttempt`，应不计，可加测试锁住）。
- 工作流页直接点「运行」（不经任务）被停止时，执行页状态是 canceled；运行列表里的筛选「失败」是否把 canceled 算进去，可检查一致性。

## 2026-12-12 13:55 Pacific/Honolulu (HST)：等待自动重试时退出 / 重启 tidebot，这次定时运行的失败通知不再丢失（BUG，静默失败）

接 12-12 01:58 那轮的后续想法「tidebot 退出时已排上但还没跑的重试会丢掉，手上的失败通知也随之丢失」。

- **问题**：定时运行失败、可重试时，「运行失败」通知交给下一次重试携带（见 01:58 那轮），重试排在 1–5 分钟后（`policy.Backoff`）。这期间退出桌面应用 / 停 agentd / 应用内更新重启，`stopPolicyRuns` 把计时器停掉，携带的通知跟着消失；而且 `Daemon.Stop` 先停后台循环（含 `runNotifier`）再停重试，退出过程中 `Events.Emit` 的通知也没人写进铃铛 / 渠道。结果这次触发只有运行页一条失败记录，铃铛、聊天渠道 / 邮件 0 条，重启后也不补跑。
- **改法**（不加任何限制，重试次数、熔断不变）：
  - `schedulePolicyRetry(ctx, delay, held, fn)`：计时器表改为 `map[*time.Timer]*Event`，记下每个重试携带的通知。`stopPolicyRuns` 停掉计时器时把这些通知收进 `dropped`（计时器已触发但还没拿到锁的回调看到自己不在表里就直接返回，不会重复发）。
  - `emitPolicyNotice`：最终失败通知照常发到总线；正在退出时同时收进 `dropped`（重试没排上、重试被 `enterPolicyRun` 拒绝等）。
  - `flushPolicyNotices`：`Daemon.Stop` / `App.Close` 在 `waitPolicyRuns` 之后、数据库关闭之前，用 `EventToMessage` + `Notify.Dispatch` 直接写铃铛并发到渠道（遵守免打扰，在时段内则存为 held，之后照常汇总），最多 `shutdownWriteWait`（3 秒）。第二次调用（桌面先 `d.Stop()` 再 `core.Close()`）什么都不发。
  - 交给重试的通知现在先填好 `Retries`（已经跑过的重试次数），重试没跑成时发出的那条也能写「已自动重试 N 次」。
- **前后对比**（mock claude，`overloaded_error`，RetryMax 默认 2；定时触发失败后、重试前 `Daemon.Stop`）：

| | 改前 | 改后 |
|---|---|---|
| 铃铛 `run_failed` 行 | 0 | 1（链到失败的那次运行） |
| 渠道 / 邮件 | 0 | 1（免打扰时段内为 held） |
| 再次 Close | — | 0 条新增（不重复） |

- **测试**：`internal/app/retry_quit_notice_test.go`（`TestRetryDroppedAtQuitStillNotifies` 走真实 `StartDaemon` + `Stop`（socket 放短路径，macOS 上测试临时目录太长会 bind 失败），改前测得 0 条；`TestDroppedRetryNoticeCountsRetries` 不带通知的重试不发、带的发 1 条且 `retries=1`）。`go test ./...` 通过；新测试与 `TestScheduledRetryNotifiesOnce`、`TestRetryThenBreaker`、`TestWorkflowTask*`、`TestPolicyShutdown*` `-race -count=3` 通过；`go vet`（app 另跑 GOOS=windows/darwin）、`gofmt -l` 干净。
- **界面**：无改动，没有截图。

**心得**：「退出时」的通知要看退出顺序：`Daemon.Stop` 先停后台循环，之后才收尾运行，所以退出路径上发到总线的事件全都没人收。凡是在收尾阶段产生、又必须送达的东西，要么同步写，要么在关库前专门冲一次。

**后续想法**：
- 被退出取消的重试本身仍不补跑（只补了通知）。可考虑把待重试记进 settings / 表，启动时按 catchup 规则决定是否补跑；但要避免与 `Realign` / catchup 重复触发。
- 退出时发出的这条通知与平常的最终失败没有区别；可在正文注明「tidebot 退出，未再重试」（需新 i18n 键，铃铛 / 渠道 / 桌面三处）。
- 退出时被中断（`interrupted`）的定时运行同样不发通知（不算失败，设计如此），但重启后用户只在运行页看得到；可考虑启动时在铃铛汇总「上次退出时中断了 N 个运行」。

## 2026-12-12 17:58 Pacific/Honolulu (HST)：工作流任务的「仅答案变化时通知」「通知附上回答」生效（BUG，设置项对工作流任务无效）

接 12-12 06:00 那轮的后续想法「工作流任务的『答案没变就不通知』『通知里带回答』还不生效」。

- **问题**：任务表单的「成功时也通知 → 附上回答 / 仅回答变化时通知」对工作流任务照样显示、照样能勾，但 `notifyTaskWorkflow` 发 `run_finished` 时既不比较答案也不带答案（`markAnswerSame` / `attachAnswer` 只看 `runs` 表，工作流运行在 `workflow_runs`）。于是每日摘要类的工作流任务答案没变也天天通知，通知里也永远看不到结果，只有「花费 $x」。
- **改法**（不加任何限制）：
  - 新增 `workflowAnswer(run)`：工作流的「回答」= 末端步骤（没有其它步骤依赖的技能步骤）中成功的输出，按定义顺序；没走的分支是 skipped，不算；条件节点不算；多个末端时各加「## 步骤名」标题。与单次运行一样统一换行并按 128 KB 截断。
  - `prevWorkflowAnswer`：同一任务上一次成功、且有回答的工作流运行（参数化 SQL，最多看 20 条）。
  - `markWorkflowAnswer`：比较规则复用 `db.AnswerKey`（忽略空白差异）；相同则 `AnswerSameAs` 指向上一次、任务开了「仅回答变化时通知」就 `Unchanged`；任务开了「附上回答」就带上回答。铃铛 / 渠道 / 邮件（完整回答）/ 桌面走现有的 `answerMessage` 和桌面规则，不需改动。
  - 灵感：n8n `packages/cli/src/webhooks/webhook-helpers.ts`（`responseMode: 'lastNode'`，以最后执行节点的数据作为整次执行的结果）。这里改用「末端步骤」而不是「最后执行的步骤」，并行步骤完成顺序不同时回答也一致。只借鉴思路。
- **前后对比**（mock claude，两步工作流任务，开「成功时也通知 + 仅回答变化时通知」，依次回答 A、A（换行 / 空行不同）、B）：

| | 改前 | 改后 |
|---|---|---|
| 发出的成功通知 | 3 条 | 2 条（第二次相同被省掉） |
| 通知正文带回答 | 0 条（只有「花费 $0.0000」） | 2 条（摘录 + 链到执行页；邮件为完整回答） |
| 关掉「附上回答」 | — | 照常通知、不带回答 |

- **测试**：`internal/app/workflow_answer_test.go`：`TestWorkflowAnswerEnds`（链、分支跳过、条件、多末端按定义顺序、失败末端、128 KB 截断与 CRLF）、`TestWorkflowTaskAnswerNotice`（真实 mock 工作流任务跑 4 次，改前第一条断言即失败：Answer 为空、正文只有花费）。`go test ./...` 通过；相关测试 `-race -count=3` 通过；`go vet`（app 另跑 GOOS=windows/darwin）、`gofmt -l` 干净。
- **界面**：无改动（设置项本来就有），没有截图。

**心得**：表单上对所有任务都显示的设置，要核对每一种任务目标（技能 / 工作流）都真的生效；「静音子运行、由父级负责结果」时，结果的每个属性（花费、回答、是否变化）都要在父级重新算一遍。

**后续想法**：
- 工作流执行页还不显示「与上次回答相同」（单次运行页有 `answer_same`）；`workflow_runs` 可加 `answer_same_as` 列并在执行页标出，「对比上次」也可复用 `answer_diff`。
- 工作流页手动点「运行」（不经任务）仍不发通知，长工作流可参照会话 `chatNotifyAfter`。
- 熔断计数是否只计定时尝试（手动立即运行失败不计），可加测试锁住。

## 2026-12-12 21:55 Pacific/Honolulu (HST)：工作流执行页标出「与上次相同」，点击打开上一次执行（与单次运行页一致）

接 12-12 17:58 那轮的后续想法「工作流执行页还不显示『与上次回答相同』」。

- **问题**：工作流任务的运行结束时 `markWorkflowAnswer` 已经算出「回答与这个任务上一次成功运行相同」，但只用于通知，算完就丢；执行页无从得知。单次运行页有 `answer_same` 小标签，同一任务换成工作流就没有，用户要逐步展开输出自己比对。
- **改法**（不加任何限制）：
  - 迁移 `055_workflow_answer_same.sql`：`workflow_runs` 加 `answer_same_as`（与 `runs.answer_same_as` 同义）。`markWorkflowAnswer` 比较后写入（参数化 SQL），与通知设置无关；之后才按任务的「仅回答变化时通知 / 附上回答」处理通知。
  - `GET /api/workflow-runs/{id}` 带 `answer_same: {run_id, at}`（那次执行已删则不带）；列表接口不带。
  - 执行页在版本 / 任务 / 时间后显示「✓ 与上次相同」标签（复用 `rd.ans_same`，样式同运行页 `pill plain sm`），tooltip 说明比较的是末端步骤的输出（新键 `wf.ans_same_tip`，中英），点击打开那次执行；只接受安全 id。
  - 比较在运行结束后才写入，页面看着运行结束时会差一拍：结束后若是任务运行、成功且还没有 `answer_same`，1.5 秒后再取一次（只一次，有选中文字时不重绘）；打开已结束的执行、非任务运行不多发请求。
- **前后对比**（demo + mock claude，两步工作流任务连续运行 2 次，回答相同）：

| | 改前 | 改后 |
|---|---|---|
| 第 2 次执行页 | 无标记 | 「与上次相同」，链到第 1 次 |
| `workflow_runs.answer_same_as`（未开任何通知设置） | 无此列 | 第 1 次 ''、第 2 次 = 第 1 次 id |
| 看着运行结束的额外请求 | — | 至多 1 次 |

- **测试**：`internal/app/workflow_answer_same_test.go`（`TestWorkflowRunAnswerSameStored`：相同 / 换行空行不同 / 变化三次，默认通知设置下也写入）；`internal/webui/workflow_answer_same_test.go`（`TestWorkflowRunAnswerSameAPI` 带 / 不带 / 对方已删；`TestWorkflowRunAnswerSamePage` node 跑标签渲染与不安全 id、看着结束补取一次并重绘、已结束 / 非任务运行不补取）；`workflow_run_live_test.go` 补桩。`go test ./...` 通过；`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **界面**：`/workspace/tidebot-shots/2026-12-13-1554-wf-answer-same-zh-CN.png`（石墨，1024×655，含 tooltip），英文 `…-graphite-en.png`；无横向滚动，无页面报错。

**心得**：为通知算出来的派生信息（这里是「回答相同」）往往页面也要，算完就存，比让页面再算一遍便宜；但「运行结束」与「派生信息写入」之间有先后，轮询停在结束那一刻就会错过，要么在结束前写，要么补取一次。

**后续想法**：
- 执行页还没有「对比上次」（运行页的 `answer_diff`）；可把 `workflowAnswer` 暴露为执行页的「回答」卡片并复用 diff 视图。
- 任务详情页的最近工作流执行列表、工作流页的历史列表也可加一个小 ✓ 图标（列表接口需带 `answer_same_as`，成本是一列）。
- 工作流页手动点「运行」（不经任务）仍不发通知，长工作流可参照会话 `chatNotifyAfter`。

## 2026-12-13 01:50 Pacific/Honolulu (HST)：工作流执行页显示「最终回答」并可「对比上次」（与单次运行页一致）

接 12-12 21:55 那轮的后续想法「执行页还没有『对比上次』」。

- **问题**：工作流任务的通知已带上回答（末端步骤的输出），执行页却只有逐步的输出折叠块：没有「最终回答」卡片，回答变了也只能自己打开上一次执行逐步比对。单次运行页早有「最终回答」卡片（预览 / 源码 / 对比上次）。
- **改法**（不加任何限制）：
  - `workflowAnswer` / `prevWorkflowAnswer` 从 `internal/app` 移到 `internal/workflow`（`workflow.Answer`、`(*Service).PrevAnswer`），app 的通知 / 「与上次相同」与 WebUI 共用同一套规则。
  - `GET /api/workflow-runs/{id}`：运行结束后带 `result` / `result_truncated`（= `workflow.Answer`）；任务运行且有更早的回答时带 `answer_prev {run_id, at}`。运行中不带，轮询时不多算。
  - 新增 `GET /api/workflow-runs/{id}/answer-diff`，与 `/api/runs/{id}/answer-diff` 同格式（共用新抽出的 `answerDiffOut`：逐行 + 改动字词标记、空白差异提示、超大改动粗粒度）。
  - 执行页在概要卡下方复用运行页的 `runAnswerHtml` / `bindRunAnswer`（`_wf` 标记切换接口与「上一次」链接到 `#/workflow-runs/`），视图选择与运行页共用 `tb_ans_view`；标题 tooltip 说明回答取哪些步骤（新键 `wf.answer_tip`，中英）。「与上次相同」仍是概要行的小标签，卡片不重复。卡片视图对象以不可枚举属性挂在运行上，实时轮询的 JSON 签名不变（不会每 2 秒重绘）。
  - 灵感：沿用 changedetection.io `changedetectionio/diff/__init__.py` 的嵌套行 diff（运行页已借鉴）；n8n 的 `lastNode` 结果语义（上一轮）。只借思路。
- **前后对比**（demo + mock claude，两步工作流任务运行 2 次，第 1 次回答 7 行、第 2 次 9 行，改了 2 行、加了 1 行）：

| | 改前 | 改后 |
|---|---|---|
| 执行页的「最终回答」 | 无（只有各步骤输出） | 卡片：预览 / 源码 / 对比上次，可复制、下载 .md |
| 对比上次 | 无 | +3 −2，改动字词标出，「上一次成功运行」链到第 1 次执行 |
| 运行中轮询的额外开销 | — | 0（结束后才算回答与上一次） |

- **测试**：`internal/webui/workflow_answer_diff_test.go`（`TestWorkflowRunAnswerDiffAPI`：任务运行带 result + answer_prev；首次 / 手动 / 运行中不带；diff 行与计数；不存在 404；POST 拒绝。`TestWorkflowRunAnswerCardPage`：node 跑 `wfAnswerView`，视图对象复用、不改变轮询签名、运行中无回答；源码断言执行页接线与 `_wf` 分支）；`answer_diff_test.go`、`workflow_answer_same_test.go`、`workflow_run_live_test.go` 随接口补桩。`go test ./...` 通过；`go vet`（GOOS=windows/darwin）、`gofmt -l`、`build-webui.py`、`node --check`、`check-i18n.py` 通过。
- **界面**：`/workspace/tidebot-shots/2026-12-13-0150-wf-answer-diff.png`（石墨，1024×655，「对比上次」tooltip），英文 `…-en.png`，另有潮汐 / 午夜；无横向滚动、无页面报错。截图脚本 `/workspace/tidebot-shots/2026-12-13-wf-answer-diff/shots.py`。

**心得**：同一个派生概念（「回答」）先只在 app 包里为通知实现，页面一要用就得搬到两边都能引用的包；早点放在领域包（workflow）里，后面的页面、接口都是复用。复用旧页面组件时，用一个小视图对象 + 标记切换端点，比复制一份卡片代码稳；但要留意别把附加字段写进被轮询比对的对象。

**后续想法**：
- 任务详情页的最近工作流执行列表、工作流页的历史列表加一个小 ✓ 图标（列表接口需带 `answer_same_as`）。
- 工作流页手动点「运行」（不经任务）仍不发通知，长工作流可参照会话 `chatNotifyAfter`。
- 截图脚本里切主题用的 `mode:'system'` 在无头浏览器里落到浅色，午夜主题截图并不暗；下次截图改用明确的 `mode`。

## 2026-12-13 06:10 Pacific/Honolulu (HST)：工作流页手动点「运行」的执行结束时发通知（失败总是、成功超过 1 分钟才发，与会话一致）

接 12-12 06:00 起连续几轮的后续想法「工作流页手动点『运行』（不经任务）仍不发通知」。

- **问题**：同一个工作流，经任务运行结束会发通知（12-12 06:00 那轮），在工作流页直接点「运行」却什么都不发：节点运行是静音的（`TriggerKind: "workflow"`，结果归工作流），工作流运行本身没有任何通知路径。长工作流点了运行、离开页面，失败了铃铛 / 渠道 / 桌面都是 0 条，只能回来翻执行页。单技能的手动运行、超过 1 分钟的会话轮次都会通知，工作流例外，与「工作流同样」不符。
- **改法**（不加任何限制）：
  - `workflow.Service` 新增 `Finished(rid, taskID)` 钩子：运行结束、状态与步骤已写入、文件夹已释放后调用，在 `WaitRun` 返回之前（等待方看到的一定是已通知的结果，测试无竞态）。
  - app 只对 `taskID == ""`（手动运行）调用新的 `notifyHandWorkflow`；任务运行仍由 `runTaskWorkflow` 发，不重复。规则照搬会话的 `chatNotifyAfter`：失败总是发（`run_failed`，正文为工作流的报错，含服务商原文，铃铛点开执行页）；成功从点击到结束 ≥ 60 秒才发 `run_finished`（无任务的成功本来就只走桌面通知，带回答首行）；用户停止、退出中断不发。名称用工作流名，不再是「快速任务」。
  - 灵感：n8n `packages/cli/src/workflow-runner.ts`，执行结束先跑 `workflowExecuteAfter` 生命周期钩子、再 `resolve` 等待方；这里同样把「结束后的副作用」挂在引擎的结束点，而不是让每个调用方各自等待。只借鉴思路。
- **前后对比**（mock claude，两步工作流，工作流页手动运行）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 失败（认证失败） | 0 条 | 1 条 `run_failed`（铃铛 / 渠道 / 桌面，带服务商原文，链到执行页） |
| 成功且超过 1 分钟 | 0 条 | 1 条桌面「运行完成」（工作流名 + 花费 + 回答首行） |
| 成功且不到 1 分钟 | 0 条 | 0 条（用户多半在看执行页） |
| 用户停止 | 0 条 | 0 条 |
| 经任务运行 | 1 条 | 1 条（不重复） |

- **测试**：`internal/app/workflow_hand_notice_test.go`：`TestHandWorkflowRunNotifies`（快的成功 0 条、超阈值成功 1 条且桌面文案含工作流名与回答、失败 1 条且铃铛消息带 run 与原文；去掉钩子后断言失败：`events []`）、`TestHandWorkflowStoppedNoNotice`、`TestTaskWorkflowNotNotifiedTwice`、`TestHandWorkflowNoticeWanted`（59 秒 / 60 秒边界、缺结束时间、各状态）。`go test ./...` 通过；相关测试 `-race -count=3` 通过（第一版把钩子放在 `close(finished)` 之后，race 检测出等待方与通知并发，改到之前）；`go vet`（GOOS=windows/darwin）、`gofmt -l` 干净。
- **界面**：无改动，没有截图。

**心得**：「谁负责通知」按启动路径分（任务 / 会话 / 手动）时，最容易漏掉的是没有调用方在等的那条路径（WebUI 点完就回 202）。把钩子放在引擎的结束点，所有路径都会经过，再按「有没有任务」分流，比在每个启动处补等待更不容易漏。钩子要在唤醒等待方之前跑完，否则测试和调用方都会读到「已结束但还没通知」的中间态。

**后续想法**：
- 成功的手动运行（单技能 / 工作流）在纯 WebUI / 服务器模式下没有桌面通知可收；可考虑「超过 1 分钟的手动运行成功也进铃铛」（需与任务的「成功时也通知」区分，先观察）。
- 任务详情页的最近工作流执行列表、工作流页的历史列表加一个小 ✓ 图标（列表接口需带 `answer_same_as`）。

## 2026-12-13 09:57 Pacific/Honolulu (HST)：任务页「工作流运行」与工作流页「运行历史」标出「与上次相同」（✓ 图标，与执行页一致）

接 12-12 21:55 / 12-13 01:50 两轮的后续想法「任务详情页的最近工作流执行列表、工作流页的历史列表加一个小 ✓ 图标」。

- **问题**：`workflow_runs.answer_same_as` 已在运行结束时写好，但只有打开某一次执行才看得到「与上次相同」。想知道定时工作流任务这几天有没有新结果，得一条条点开；列表接口（`/api/workflow-runs?workflow_id=`、`/api/tasks/{id}/workflow-runs`）根本不带这一列。
- **改法**（不加任何限制）：
  - `workflow.listRuns` 用一次 `LEFT JOIN workflow_runs p ON p.id = w.answer_same_as`（主键）带出上一次的 id 和结束时间，填进 `Run.AnswerSameAs / AnswerSameAt`（`json:"-"`，不改 `workflow.Run` 的 JSON 形状）；被删的上一次 JOIN 为 NULL，不标。执行页仍走原来的 `workflowAnswerSame`。
  - webui `workflowRunViews` 把它转成与执行页相同的 `answer_same {run_id, at}`。
  - 前端新增 `wfSameMark`：状态胶囊旁一个绿色 ✓（`--ok`），时间放 tooltip，`role="img"` + `aria-label`；行本身已能点开执行，所以 ✓ 不是链接（避免嵌套点击目标）。用于任务概览的迷你列表、任务的「工作流运行」表格、工作流页的运行历史三处。
  - 灵感：Gitea `models/actions/run_list.go` 的 `RunList.LoadTriggerUser` / `LoadRepos`——列表的关联数据整批取（一次 IN 查询），不逐行回查；这里关联的是同表主键，直接 JOIN。只借鉴思路。
- **前后对比**（mock claude，同一工作流任务连跑 3 次，回答相同）：

| | 改前 | 改后 |
|---|---|---|
| 列表接口带 `answer_same` | 0 / 3 | 2 / 3（第一次没有可比的） |
| 列表上看出「与上次相同」 | 需逐条打开执行页（2 次额外请求） | 一眼可见，0 次额外请求；列表仍是 1 条 SQL |

- **测试**：`internal/webui/workflow_run_list_same_test.go`：`TestWorkflowRunListAnswerSame`（工作流列表与按任务列表：相同的带 run_id + 结束时间，第一次 / 回答变了 / 上一次已删的不带；内部字段不进 JSON）、`TestWorkflowRunListSameMark`（node 跑真实 `wfSameMark` / `taskWfMini` / `taskWfTable`：只在相同行出现、在状态旁、tooltip 带时间、不是链接、不安全 id 不渲染，并检查工作流页历史接上）。旧代码上编译即失败（无 `AnswerSameAs`）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py`、`node --check` 通过。
- **界面**：`/workspace/tidebot-screenshots-out/2026-12-13-0956-wf-list-same-{task,workflow}{,-en,-tide,-midnight}.png`（1024×655，含 tooltip；午夜主题用明确的 `mode:'dark'`，确实是暗色）；无横向滚动、无页面报错。

**心得**：派生信息一旦存成列，就该顺手让列表也带上——用一次主键 JOIN 而不是在 webui 里逐行查；内部字段用 `json:"-"` 挂在领域结构体上，由 DTO 决定对外形状，避免详情页和列表出现两套字段名。

**后续想法**：
- 单技能任务的「最近运行」/ 运行页列表同样没有「与上次相同」标记（`runs.answer_same_as` 已有），可用同样的 JOIN 补上。
- 截图中无头浏览器时区为 UTC，「今天 3:57」与 tooltip 日期按浏览器时区显示，属预期；以后截图可给 context 设 `timezone_id` 与用户一致。

## 2026-12-13 14:00 Pacific/Honolulu (HST)：运行页、任务「运行」页签、首页最近运行与任务概览的最近运行标出「与上次相同」（与工作流列表同一个 ✓）

接 12-13 09:57 轮的后续想法「单技能任务的『最近运行』/ 运行页列表同样没有『与上次相同』标记（`runs.answer_same_as` 已有），可用同样的 JOIN 补上」。

- **问题**：单技能任务的 `runs.answer_same_as` 早在运行结束时写好，但只有打开某一次运行页才看得到「与上次相同」；运行列表接口（`/api/runs`、`/api/tasks/{id}/runs`、首页最近运行）不带这一列。工作流列表上一轮已有 ✓，单技能列表没有，两边不一致。
- **改法**（不加任何限制）：
  - `runSelect` 多一次 `LEFT JOIN runs p ON r.answer_same_as<>'' AND p.id = r.answer_same_as`（主键），带出上一次的 id 与 `COALESCE(finished_at, created_at)`；`runDTO.AnswerSame`（`answer_same {run_id, at}`，与运行页 / 工作流列表同形）。被删的上一次 JOIN 为 NULL，不标。运行列表的分页子查询不变，JOIN 只作用于这一页的行。
  - 运行详情页改用同一字段，去掉原来单独的一次回查（少 1 条 SQL）。
  - 前端：`runsTable` 的状态列改用 `runStatusCell`（有标记时才包一层 `wf-status-cell`，没有标记的行 HTML 不变）；任务概览「最近运行」在版本号后加 ✓。复用上一轮的 `wfSameMark`（tooltip 带上次时间，`role="img"`，不是链接，不安全 id 不渲染）与文案 `wf.ans_same_list_tip`（措辞本就不限工作流），无新增 i18n。
  - 灵感：同上一轮，Gitea `models/actions/run_list.go` 的 `RunList.LoadTriggerUser`——列表的关联数据整批取，不逐行回查。只借思路。
- **前后对比**（demo 数据，9 条运行，其中 3 条回答与上次相同）：

| | 改前 | 改后 |
|---|---|---|
| `/api/runs` 带 `answer_same` | 0 / 3 | 3 / 3 |
| 运行列表上看出「与上次相同」 | 需逐条打开运行页（3 次额外请求） | 一眼可见，0 次额外请求；列表仍 1 条 SQL |
| 运行详情页取 `answer_same` | 主查询 + 1 次回查 | 主查询内 JOIN，0 次回查 |

- **测试**：`internal/webui/run_list_same_test.go`：`TestRunListAnswerSame`（列表：相同的带 run_id + 结束时间，第一次 / 回答变了 / 上一次已删的不带；详情页同字段同值、上一次已删时不带）、`TestRunListSameMark`（node 跑真实 `runStatusCell` / `wfSameMark`：有标记时在状态旁、无标记行原样、不安全 id 不渲染；检查运行表格与任务概览接上）。旧代码上 `TestRunListAnswerSame` 失败。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过；`TestRunsPage*`（分页同结果 / 查询计划）照常通过。
- **界面**：`/workspace/tidebot-screenshots-out/2026-12-14-0805-run-list-same-{runs,task}{,-en,-tide,-midnight}.png`（1024×655，含 tooltip，浏览器时区设为与服务一致）；无横向滚动、无页面报错。

**心得**：上一轮把「派生列顺手进列表」做在工作流上，这一轮补单技能时发现详情页本来就为同一个值单独回查一次；把 JOIN 放进共用的 `runSelect` 后，列表、首页、导出、详情一次到位，详情反而少一条 SQL。共用 SELECT 的好处是改一处全对齐，代价是每个用它的地方都多一个 JOIN——主键查找、只作用于已分好的页，可以接受。

**后续想法**：
- 运行页筛选可加「回答有变化」（`answer_same_as=''` 且成功）一项，用来只看定时任务出新结果的那几次。
- 导出 CSV 目前不含「与上次相同」列，JSON 导出已随 `runDTO` 带上；需要时可在 CSV 加一列。

## 2026-12-13 21:56 Pacific/Honolulu (HST)：运行页新增「有变化」筛选，只看定时任务出了新结果的那几次；同一秒开始的两次运行不再把旧的标成「与上一次（更新的那次）相同」

接上一轮后续想法「运行页筛选可加『回答有变化』」。

- **问题**：定时监控类任务（每天查价格 / 公告 / 仓库动态）大多数运行的回答与上次相同，列表上已有 ✓，但想看「哪几次出了新结果」只能在全部成功运行里逐行找 ✓ 以外的行（50 000 条运行、2/3 重复时要翻 430+ 页）。另外 `prevAnswer` 用 `created_at<=?` 找「上一次」：同一秒开始的两次运行（定时触发 + 手动「立即运行」，或连点两次），先开始、后结束的那次会被比成「与上次（其实是更新的那次）相同」，执行页 / 运行页链向一次更晚的运行。
- **改法**（不加任何限制）：
  - 筛选条多一个「有变化 / Changed」：成功、属于任务、有回答、`answer_same_as=''` 的运行（任务的第一次回答也算），tooltip 说明与 ✓ 的关系；`/api/runs?status=changed`、`/api/runs/counts` 多一个 `changed` 计数，导出（CSV / JSONL）同样认这个筛选。其余筛选、计数不变。
  - 新迁移 `056_runs_changed_index.sql`：部分索引 `idx_runs_changed ON runs(created_at, id, task_id) WHERE status='succeeded' AND task_id<>'' AND answer_same_as='' AND result_text<>''`。实测 SQLite 在有 ANALYZE 统计时仍会选 `idx_runs_status_created` 再逐行读带回答（最大 128 KB）的行，所以列表内层查询和计数用 `INDEXED BY idx_runs_changed`（新 `runsFrom(q)` 统一生成 FROM，搜索时才 JOIN tasks）；导出改用与列表同一个内层查询 `runsPageWhere`，筛选也走同一索引。
  - `db.prevAnswer` / `workflow.PrevAnswer`：「上一次」按开始顺序 `(created_at<? OR (created_at=? AND id<?))`，与运行列表的排序一致（id 按毫秒时间有序）。
  - 1024×655 下英文六个筛选加搜索框太挤（搜索框只剩约 60 px 可见），运行页筛选按钮内边距 10→8 px（8px 网格），英文标签用 Changed；搜索框约 150 px。
  - 借鉴：dgtlmoon/changedetection.io `changedetectionio/blueprint/watchlist/__init__.py`（状态筛选 All / Unread …，Unread = 有变化且未看，计数与点开筛选用同一判断）与 `blueprint/watchlist/filters.py`（筛选函数是唯一来源，列表与批量操作共用，避免两边不一致）。tidebot 照此让列表、计数、导出共用 `runsFilter` + `runsPageWhere`。只借思路，未抄代码。
- **前后对比**（`BenchmarkRunsChanged`，50 000 条运行、20 个任务、回答约 2 KB，`-benchtime 50x -count 3`，取中位）：

| | 改前 | 改后 |
|---|---|---|
| 只看出新结果的运行 | 无筛选，需在 43 000 条成功运行里人工找没有 ✓ 的 | 一键筛出 14 000 条，带计数，可导出 |
| `GET /api/runs?status=changed&limit=100` | — | 1.97 ms（与「成功」筛选 2.0 ms 相同） |
| 同上不用部分索引（SQLite 自选状态索引） | — | 计数 67 ms、列表约 10 ms |
| `GET /api/runs/counts` | 4.51 ms | 5.18 ms（+0.67 ms，多一个 changed 计数，只读部分索引） |
| `GET /api/runs/counts?task_id=…` | 4.84 ms | 6.34 ms |
| 同一秒开始的两次运行，旧的那次标「与上次相同」并链到更新的那次 | 会 | 不会（`TestAnswerSameStartedSameSecond`，改前失败） |

- **测试**：`internal/webui/runs_changed_test.go`：`TestRunsChangedFilter`（第一次 / 变化 / 相同 / 失败 / 停止 / 无回答 / 快速运行；按任务、今天、搜索任务名、时长排序、keyset 翻页；计数与列表一致、其余计数不变；JSONL 导出同筛选；内层查询与计数的计划走 `idx_runs_changed` 且无 TEMP B-TREE）、`TestRunsChangedChip`（芯片位置、中英文案）；`internal/app/answersame_tie_test.go`；基准 `runs_changed_bench_test.go`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。
- **界面**：`/workspace/tidebot-shots/2026-12-14-runs-changed{,-en,-tide,-midnight}.png`（1024×655，「有变化」选中并显示 tooltip）；无横向滚动、无页面报错。

**心得**：部分索引在 SQLite 里不一定被选中——有 ANALYZE 统计时，planner 对「status=succeeded」的估算比部分索引更乐观，结果去读每一行的大字段。凡是靠部分索引撑住的查询，测试要直接断言计划，必要时 `INDEXED BY`（索引由迁移保证存在）。另：「上一次」这类按时间找前驱的查询，要和列表用同一个全序（时间 + 有序 id），否则同一秒内会出现前驱比自己还新。

**后续想法**：
- 任务详情页「运行」页签也可以加同样的「有变化」切换（接口已支持 `task_id` + `status=changed`）。
- 工作流运行历史可同样加「有变化」筛选（`workflow_runs.answer_same_as` 已有）。
- 导出 CSV 仍不含「与上次相同」列。

## 2026-12-14 01:50 Pacific/Honolulu (HST)：运行导出（CSV / JSONL）带上「回答」对比上次：与上次相同 / 有变化

接上一轮的后续想法「导出 CSV 仍不含『与上次相同』列」。

- **问题**：运行页列表在状态旁标 ✓（与上次相同），也能用「有变化」筛选；但「导出」出来的 CSV / JSONL 没有这一信息。想在表格里统计「这个月定时检查有几次出了新结果」，只能整页导出「有变化」再和全部导出对照，或逐条点开运行。列表能看到、导出看不到，与「导出即列表所见」的约定不一致。
- **改法**（不加任何限制）：
  - CSV 在「状态」后新增一列「回答」/ Answer：`与上次相同` / `有变化`（Same as last / Changed），快速运行、失败 / 停止、没有回答文本的运行留空。JSONL 新增 `answer`（`same` / `changed`，不适用时省略）与 `answer_same_as`（被重复的上一次运行 id）。
  - 「与上次相同」直接来自列表同一条查询已 JOIN 出的上一次运行；「有变化」与「有变化」筛选同一个定义：在列表查询之前，用导出的其余筛选（时间、任务、搜索）对部分索引 `idx_runs_changed` 查一次 id 集合（`INDEXED BY`，不读带 128 KB 回答的行）。状态筛选为「有变化」时全部是、为失败 / 运行中 / 停止时都不是，这两种不查。
  - 坑：store 只有一个连接，这次 id 查询必须放在列表查询**之前**——放在 `rows` 打开期间会互相等待（第一版就这么写的，编译通过，跑起来才会卡住）。
  - 灵感：changedetection.io `changedetectionio/blueprint/watchlist/`（列表的 "Unread" 状态与导出 / 批量操作共用同一筛选定义）；只借鉴思路。
- **前后对比**：

| 项 | 改前 | 改后 |
|---|---|---|
| CSV 列 | 23 列，无「回答」 | 24 列，「状态」后为「回答」 |
| JSONL | 无 | `answer` / `answer_same_as` |
| 5 万条运行，全部导出 CSV | 671 ms | 690 ms（+3%，多一次只读部分索引的 id 查询） |
| 全部导出 JSONL | 714 ms | 750 ms |
| 单任务导出 CSV | 37.1 ms | 39.8 ms |
| 失败筛选导出 | 65.7 ms | 67.8 ms（不查 id 集合，噪声） |

（`go test ./internal/webui -run '^$' -bench RunsExportAnswer -benchtime 10x -count 3` 的均值，seed 同上一轮 `seedRunsBench`。）

- **测试**：`internal/webui/runs_export_answer_test.go`：`TestRunsExportAnswer`（首次 / 相同 / 失败 / 变化 / 无回答 / 快速运行 / 停止；全部、成功、有变化、失败、按任务、搜索任务名、按日期范围各筛选下的中英文 CSV 值；JSONL 的 `answer` 与 `answer_same_as`，不适用时字段省略；id 查询的计划走 `idx_runs_changed`）；`TestRunsExport`、`TestRunChangeSumList` 的列序号随新列后移；基准 `runs_export_bench_test.go`。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。
- **界面**：无改动（导出按钮不变，新列自动出现），没有截图。

**心得**：插入 CSV 列会让依赖列序号的测试一起变；表格是给人看的（本地化表头），脚本该用 JSONL 的稳定键，所以这次把列放在语义上最近的「状态」后，而不是为了序号兼容硬塞到末尾。单连接的 SQLite 池里，「先查辅助集合、再开主游标」要写成规矩。

**后续想法**：
- 任务详情页「运行」页签加「有变化」切换（`/api/runs?task_id=…&status=changed` 已支持）。
- 工作流运行历史加「有变化」筛选（`workflow_runs.answer_same_as` 已有），以及工作流运行的导出。
- 5 万条全部导出约 0.7 s，主要花在 `scanRun` 与 CSV 编码；如有需要可按需裁掉不导出的列（workspace、skill 等）。

## 2026-12-14 05:56 Pacific/Honolulu (HST)：工作流任务的节点运行不再算「有变化」，节点运行页不再拿别的节点的回答「对比上次」（BUG，筛选 / 计数 / 导出 / 对比错误）

接上一轮「有变化」筛选与导出。核对「哪些运行会被比较」时发现定义漏了一类：带任务 id 却不是任务回答的运行。

- **问题**：工作流任务的每个节点运行都写了 `task_id`（`app/workflow_run.go`，`TriggerKind: "workflow"`），但节点运行是静音的，从不调用 `MarkAnswerSame`（工作流的回答比较在 `workflow_runs.answer_same_as`），所以 `answer_same_as` 永远为空。结果：
  - 运行页「有变化」把每个成功的节点运行都列出来并计数；一个两步工作流任务定时跑 3 次、输出完全相同，「有变化」多出 6 条；导出的「回答」列这 6 条都写「有变化」。
  - 节点运行页的「对比上次」拿同一任务上一个节点运行（往往是另一个节点、甚至同一次执行的上一步）的回答来比，显示满屏改动。
  - 需求整理（`TIDEBOT_AMEND_AI=1` 时的 `amend_structure`，也带任务 id）会被比较并算「有变化」，而且下一次定时运行会拿它的 JSON 当「上一次回答」：明明与真正的上一次相同，却记成有变化（「仅回答变化时通知」因此多发一条）。
- **改法**（不加任何限制）：
  - `db.NotTaskAnswerKinds = 'workflow', 'amend_structure'`：这些运行既不被比较（`MarkAnswerSame`、`PrevAnswer` 直接返回空），也不作为别人的「上一次」（`prevAnswer` 跳过）。任务从工作流改成技能后，也只和自己的技能运行比。
  - 运行页「有变化」条件 `runChangedTerms` 加上 `r.trigger_kind NOT IN (…)`；迁移 057 重建部分索引 `idx_runs_changed`，WHERE 逐字相同，列表、计数、导出的 id 集合仍只读这个索引。
- **前后对比**（测试数据：技能任务 2 次运行 + 1 次需求整理，工作流任务两步 × 3 次执行）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 「有变化」列表 / 计数 | 8 条（6 个节点 + 1 次需求整理 + 1 次真正的首次回答） | 1 条 |
| 工作流任务的「有变化」计数 | 6 | 0（工作流任务的回答在工作流运行历史里） |
| 导出「回答」列 | 7 条误写「有变化」 | 只有技能运行有值 |
| 节点运行页 `answer_prev` / 对比 | 指向另一个节点，+1 −1 | 无（不显示「对比上次」） |
| 需求整理之后的定时运行 | 与 JSON 比 → 「有变化」 | 与上一次真正的运行比 → 「与上次相同」 |

- **性能**（`go test ./internal/webui -run '^$' -bench 'RunsChanged$' -benchtime 30x -count 3`，5 万条，三次均值）：`/counts` 6.27 → 5.97 ms，`/counts?task_id` 6.63 → 6.29 ms，`status=changed` 列表 2.24 → 2.51 ms，按任务 2.40 → 2.35 ms，均在噪声范围内（同一个部分索引，多一个条件）。
- **测试**：`internal/db/answer_node_runs_test.go`（`TestAnswerSameSkipsNodeRuns`：技能运行跳过节点 / 需求整理找到自己的上一次；节点与需求整理运行不比较、不被标记；不存在的运行不报错）；`internal/webui/runs_changed_nodes_test.go`（`TestRunsChangedSkipsNodeRuns`：列表、计数、导出、运行详情 `answer_prev`、`/answer-diff`、查询计划仍走 `idx_runs_changed`）。去掉改动后两个测试都失败（列表 8 条、计数 8 / 6、导出 7 条误标、`answer_prev` 指向另一节点、r2 未标相同）。`go test ./...`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。
- **界面**：无改动，没有截图。

**心得**：「有没有任务 id」不等于「是不是任务的回答」。一个派生标记（`answer_same_as` 为空 = 有变化）只有在写它的路径覆盖所有会被读到的行时才成立；静音路径（节点运行）不写，就会被读成「有变化」。下次加这类派生列，先列出所有写入 `task_id` 的触发类型，再决定读的一侧要排除哪些。

**后续想法**：
- `amend_structure` 运行成功 / 失败仍走任务通知（「运行完成」带 JSON、「运行失败」），可像节点运行一样静音（由需求对话框负责结果）。
- 工作流运行历史加「有变化」筛选（`workflow_runs.answer_same_as` 已有），作为工作流任务的「有变化」入口；任务详情页「运行」页签加「有变化」切换。

## 2026-12-14 09:50 Pacific/Honolulu (HST)：需求整理、AI 生成插件、依赖检查这些辅助运行不再发「运行完成 / 运行失败」通知（BUG，通知误报）

接上一轮后续想法「`amend_structure` 运行成功 / 失败仍走任务通知，可像节点运行一样静音」。核对 `RunPromptEx` 的所有调用方后发现同类问题还有两个。

- **问题**：`RunPromptEx` 结束时，除 `workflow`、`skill_set_eval` 外的每次运行都会发 `run_finished` / `run_failed` 事件。但有三类辅助运行的结果由发起它的界面自己展示：
  - 需求整理（`TIDEBOT_AMEND_AI=1` 时的 `amend_structure`，带任务 id）：任务开了「成功也通知」时，结构化 JSON 被当作任务的「运行完成」发到铃铛 / 渠道 / 桌面；调用失败时以任务名发「运行失败」（需求对话框本身已显示错误），定时失败的熔断语义与这条无关，却像任务失败了一样。
  - AI 生成 / 迭代插件（`plugin_ai`）、依赖检查（`dependency_check`）：没有任务 id，成功时桌面每次弹「快速任务 运行完成」，失败时铃铛和所有渠道收到「快速任务 运行失败」——而 AI 抽屉 / 依赖检查面板已经显示了结果和报错。
- **改法**（不加任何限制）：`app.outcomeOwnedTriggers`（workflow、skill_set_eval、amend_structure、plugin_ai、dependency_check）取代原来的两个硬编码判断；这些运行不再上总线。运行记录、花费入账、错误展示都不变。用户自己发起的运行（quick、button、session、dry_run、manual）和后台的优化器（optimization）照旧通知。
- **前后对比**（`TestAssistRunsSendNoNotice`，mock claude，任务开「成功也通知」）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 需求整理成功 / 失败 | 各 1 条（任务「运行完成」带 JSON / 任务「运行失败」） | 0 |
| AI 生成插件成功 / 失败 | 各 1 条（桌面「快速任务 运行完成」/ 全渠道「快速任务 运行失败」） | 0 |
| 依赖检查成功 / 失败 | 各 1 条 | 0 |
| 任务手动运行、快速运行、优化器 成功 / 失败 | 各 1 条 | 各 1 条（不变） |

- **测试**：`internal/app/assist_notice_test.go`（`TestAssistRunsSendNoNotice`，改前 6 处失败）。`go test ./...`、`go vet ./...`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。

**心得**：「谁展示结果，谁负责通知」。新增一种 `TriggerKind` 时要同时决定它是否进通知总线；把静音名单集中在一个 map 里，比在 `RunPromptEx` 末尾逐个加 `||` 更容易在评审时被看到。

**后续想法**：
- `amend_structure` / `dependency_check` / `plugin_ai` 仍带硬编码的 `--max-budget-usd`（0.03 / 1.00 / 由生成调用传入）与超时（2 / 3 / 15 分钟）；它们是 tidebot 自己的辅助调用而非用户运行，暂不算违反「默认不限」，但应在设置里可见或说明。
- 运行页可按触发类型把这些辅助运行默认折叠（目前与用户运行混在列表里）。

## 2026-12-14 13:53 Pacific/Honolulu (HST)：任务试运行按任务本身的设置跑，去掉隐藏的 $0.50 上限与 15 分钟超时（BUG，与「先不设限」矛盾 / 试运行不代表真实运行）

核对上一轮后续想法里「辅助调用的硬编码上限」时，顺着 `RunPromptEx` 的调用方发现试运行（`sandbox.run` RPC，`app.StartDryRun`）不是辅助调用，而是用户对任务本身的试跑，却带着两条隐藏限制，并且没按任务设置运行。

- **问题**：
  - `admitRun` 对 `dry_run` 成本桶固定收紧到 `DryRunBudgetUSD = 0.5`（`--max-budget-usd 0.5`），`StartDryRun` 固定 15 分钟超时：任务本身没设任何上限，试运行却会在 $0.50 / 15 分钟处被截断，与「默认无单次费用上限或超时」矛盾。
  - 服务商传的是空串（走默认服务商），不带任务的权限级别和推理强度：一个 Qwen、只读、推理强度 high 的任务，试运行用的是默认服务商、按旧的 edit 运行、强度交给 Claude Code；试出来的结果与真正运行不是一回事，运行记录里 `run_mode` / `effort` 也是空的。
  - 工作流任务没有单独的提示词，试运行会拿空提示词跑一次。
- **改法**（不加任何限制）：
  - 试运行与任务运行同源：`taskProviderName` 取服务商，spec 的 `run_mode` / `effort` 传给运行（只读追加同一份 `readOnlyDeny`），超时用任务自己的可选时长（新抽出的 `taskTimeout`，任务运行同用；0 = 不限）。提示词为空时回退到任务行的提示词，与任务运行一致。
  - 删除 `DryRunBudgetUSD` 及 `admitRun` 里对 `dry_run` 的收紧；任务自己的单次上限、全局每日预算照常生效（`CheckBeforeRunPolicy`）。
  - 工作流任务明确拒绝（`dry run: workflow tasks are not supported`），不再空跑。
  - 仍在复制出的临时目录里跑、记到 `dry_run` 成本桶、去掉有副作用的插件连接器，真实工作目录不动。
- **前后对比**（`TestDryRunRunsAsTheTask`：任务 deepseek + 只读 + high，先正常运行一次，再试运行，对比两次的命令行和运行记录）：

| 项 | 改前 | 改后 |
|---|---|---|
| 试运行的单次上限 | $0.50（隐藏） | 无（只受任务自己的上限 / 全局每日预算） |
| 试运行超时 | 15 分钟（隐藏） | 任务的可选时长，默认不限 |
| 服务商（运行记录） | 默认服务商（测试里 kimi-coding） | 任务的 deepseek |
| `--effort` / 运行记录 effort | 无 / 空 | high / high（与任务运行一致） |
| 只读任务的 `--disallowedTools` | 不含 Edit,Write… | 与任务运行完全相同 |
| 工作流任务试运行 | 空提示词跑一次 | 直接报错 |

- **测试**：`internal/app/dryrun_spec_test.go`（`TestDryRunRunsAsTheTask`、`TestTaskTimeout`）；去掉改动后 6 处失败（effort、只读规则、服务商 / run_mode / effort 记录、0.5 上限、工作流）。`go test ./...`、`go vet ./...`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动（试运行目前只有 RPC 入口），没有截图。

**心得**：「试运行」的价值全在于和真实运行一致；它和真实运行各自拼参数，就会在新增任务字段（服务商、权限级别、强度）时漏掉一边。这次把超时抽成 `taskTimeout` 共用，下一步应该把整个「任务 → runner.Options」也收成一个函数，两条路径只差工作目录与成本桶。

**后续想法**：
- 把 `runTaskTriggerOn` 与 `StartDryRun` 的选项拼装合并（技能版本选择、外部输入、Agent 配置检查等目前只在任务运行里）。
- 试运行带 `task_id`，结束时也参与「与上次相同」的比较，并会成为下一次定时运行的「上一次」；试运行在副本里、可能是未采用的改动，是否应加进 `db.NotTaskAnswerKinds`（需迁移重建 `idx_runs_changed`），待定。
- 试运行目前只有 RPC，WebUI / 桌面端没有入口；任务页可加「试运行」按钮（结果显示新增 / 修改 / 删除的文件）。

## 2026-12-14 17:53 Pacific/Honolulu (HST)：试运行不再参与「与上次相同」比较，也不再成为下一次定时运行的「上一次」（BUG，错误对比 / 错误静音通知）

接上一轮后续想法：试运行（`trigger_kind = 'dry_run'`）带着 `task_id`，结束时照常走 `MarkAnswerSame`。

- **问题**：试运行在复制出的工作目录里跑，常常是会话里还没「采用」的改动，它的回答不是任务的回答，却被当成任务的一次运行：
  - 下一次定时运行拿试运行的回答当「上一次」：真实回答从 10 变成 12、而试运行恰好也答 12 时，定时运行被标成「与上次相同」，开了「仅在有变化时通知」的任务**不发通知**，用户错过真正的变化。
  - 试运行本身被比较、被标「与上次相同 / 有变化」，运行页「有变化」筛选、计数和导出的「回答」列都把试运行算进去，详情页对比上次也拿真实运行比。
- **改法**：`db.NotTaskAnswerKinds` 加入 `'dry_run'`（与工作流节点运行、需求整理同一处定义），比较、上一次查找、「有变化」筛选 / 计数 / 导出一起生效；迁移 058 重建 `idx_runs_changed`（WHERE 与筛选逐字一致，查询计划测试仍走部分索引），并清掉历史试运行自身的 `answer_same_as`。不加任何限制，试运行照常运行、照常通知。
- **前后对比**（任务回答：定时 10 → 试运行 12 → 定时 12 → 试运行 12）：

| 项 | 改前 | 改后 |
|---|---|---|
| 第二次定时运行的「上一次」 | 试运行 d1 | 定时运行 r1 |
| 第二次定时运行 | 与上次相同（「仅变化时通知」被静音） | 有变化（通知照发） |
| 第二次试运行 | 与上次相同（对比 r2） | 不比较 |
| 「有变化」筛选 / 计数（测试数据） | 2 条（含试运行） | 1 条 |
| 试运行详情的对比上次 | 显示与 r02 的差异 | 无 |

- **测试**：`internal/db/answer_dry_runs_test.go`（`TestAnswerSameSkipsDryRuns`）；`TestRunsChangedSkipsNodeRuns` 加入一条试运行。去掉改动后共 6 处失败（比较、筛选列表、计数、导出、详情、answer-diff）。`go test ./...`、`go vet ./...`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。

**心得**：「哪些运行算任务的回答」只在 `NotTaskAnswerKinds` 一处定义，再加一种触发类型只改一行常量 + 一个重建索引的迁移；查询计划测试保证常量和部分索引不会悄悄脱节。

**后续想法**：
- 历史上「与上次相同」指向试运行的定时运行（`answer_same_as` 是某个 dry_run 的 id）没有重算：SQL 里做不了 `AnswerKey` 的空白折叠，需要时可在启动后用 Go 一次性重算。
- 新增 `TriggerKind` 时最好在一张表里同时决定：是否通知（`handTriggers` / 静音名单）、是否算任务回答（`NotTaskAnswerKinds`），避免再漏。
- 仍待做：把 `runTaskTriggerOn` 与 `StartDryRun` 的选项拼装合并；WebUI / 桌面端的「试运行」入口。

## 2026-12-14 21:56 Pacific/Honolulu (HST)：省电挂起的定时运行在退出 / 重启 tidebot 后不再丢失，接上电源后照常补跑一次（BUG，定时运行静默丢失）

换个方向（最近几轮都在「运行比较 / 有变化 / 试运行」），查了笔记本省电（`internal/app/powersave.go`）。

- **问题**：电池模式下被挂起的定时运行（普通任务电量 ≤ 20 % / 系统省电，后台任务一直在电池上）以 skipped 结束，等电源恢复后补跑一次。但「等着补跑」的任务只存在内存里（`powerWatch.deferred`），而这次 cron 时段已经用掉（`next_run_at` 已前移）。笔记本最常见的路径恰好是：电量低 → 合盖 / 退出 → 插上电重新打开：重启后等待集合为空，设置页「接上电源后运行」显示 0，任务直到下一个时段才跑（每天一次的任务整整少一天），没有任何提示。
- **改法**（不加任何限制）：等待集合写进 settings（`power.deferred`：任务 id → 第一次挂起时间，RFC 3339 UTC），挂起新任务和补跑放行时各写一次；写入在 `saveMu` 下取快照，保证最后一次写的是最新集合。启动时 `restorePowerDeferred` 读回并启动观察者（第一次检查在 1 分钟后，调度器已运行）；补跑仍走原规则：任务需仍为 active、错过策略不是 skip、补跑窗口从**第一次挂起**算（不是从重启算），超出窗口的直接丢弃。读不懂的条目忽略并清掉。思路同 30236ed（免打扰攒下的通知存 settings）。
- **前后对比**（`TestPowerHeldRunsSurviveRestart`：电量 15 %，普通 + 后台任务各被挂起 1 次，然后模拟重启）：

| 项 | 改前 | 改后 |
|---|---|---|
| 重启后等待补跑的任务（设置页「等待」） | 0 | 2 |
| 接上电源后补跑 | 0 次（等下一个 cron 时段） | 各 1 次 |
| 补跑后再重启 | — | 0（不会重复补跑） |
| 挂起 7 小时后才重启并接电（默认窗口 6 h） | — | 丢弃、不跑 |

- **测试**：`internal/app/powersave_restart_test.go`（`TestPowerHeldRunsSurviveRestart`、`TestPowerHeldRestoreRules`）；去掉恢复后 2 处失败（重启后等待 0 / 1）。`go test ./...`、`go vet ./...`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。

**心得**：任何「已经消耗掉调度时段、承诺稍后补做」的状态都必须落盘，否则重启就是静默丢失；这类内存集合可以用 `grep 'map\[string\]time.Time'` 一类的模式定期排查。

**后续想法**：
- 同类排查：重试等待（`policyRuns`）已在退出时补发通知，但重试本身在重启后不再进行，是否应同样落盘、启动时按剩余等待时间续上，待查。
- 设置页「接上电源后运行 N 个任务」可列出任务名，便于用户知道哪些在等。

## 2026-12-15 02:01 Pacific/Honolulu (HST)：等待自动重试时退出 / 重启 tidebot，重启后照常重试，不再要等下一个定时时段（BUG，定时运行静默丢失）

接上一轮后续想法：定时运行失败后的自动重试（1–5 分钟后，`policyRuns.timers`）只是内存里的定时器。

- **问题**：失败的这次 cron 时段已经用掉（`next_run_at` 已前移），重试又只在内存里：在等待重试的这几分钟里退出、重启（服务端升级、桌面端关掉再开、系统重启）之后，没有任何东西再跑这个任务，直到下一个时段（每天一次的任务少一天）。12-12 那轮只保证了退出时补发失败通知，重试本身仍然丢失。
- **改法**（不加任何限制）：
  - 待重试的项同时写进 settings（`policy.retries`：任务 id、第几次重试、成本桶、到期时间、失败时间，RFC 3339 UTC）：安排重试时写一次，定时器触发时删掉再写；退出（`closing`）后不再写，于是存下的正好是被退出打断的那几个。写入在 `saveMu` 下取快照，最后一次写的总是最新集合（同省电挂起）。
  - 启动时 `restorePolicyRetries` 读回并续上：等到原定到期时间，至少 1 分钟（调度器先起来）。规则与错过的定时运行一致：任务仍为 active、错过策略不是 skip、到期后未超出补跑窗口（默认 6 小时）；不满足的丢弃（失败通知退出时已发）。触发时若失败之后已有新的定时运行（下一个时段或启动补跑，`trigger_kind = 'cron'`），这次重试作废，不重复跑。读不懂的条目忽略并清掉。
  - 续上的重试不再携带退出时已发的失败通知；若再次失败按原规则只发一条（注明重试次数）。
  - 借鉴 Sidekiq 的 retry set（sidekiq/sidekiq `lib/sidekiq/job_retry.rb`：等待重试的任务带着到期时间放在存储里而不是进程里，重启后照常取出）；只借思路，续上的规则是 tidebot 自己的。
- **前后对比**（`TestPendingRetrySurvivesRestart`：第一次运行报 overloaded，等待重试时退出再启动）：

| 项 | 改前 | 改后 |
|---|---|---|
| 失败后存下的待重试 | 0 | 1（第 1 次重试，约 1 分钟后到期） |
| 退出后仍存着 | — | 1 |
| 重启后的重试运行 | 0 次（等下一个时段） | 1 次（trigger retry，成功） |
| 重试后再重启 | — | 0（不会重复） |
| 任务已暂停 / 错过策略 skip / 超出 6 h 窗口 / 之后已有定时运行 / 任务已删 | — | 都不续上，并从 settings 清掉 |

- **测试**：`internal/app/policy_retry_restart_test.go`（`TestPendingRetrySurvivesRestart`、`TestPendingRetryRestoreRules`）；去掉写入后 2 处失败（存下 0 条、读回后清理不对）。`schedulePolicyRetry` 多一个 `keep` 参数，老测试传 nil。`go test ./...`、`go test -race`（相关测试）、`go vet ./...`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。

**心得**：上一轮的心得（「已经消耗掉调度时段、承诺稍后补做」的状态必须落盘）这次直接套用；关键是让「退出时不再写」成为规则，这样退出过程中定时器被停掉不会把存下的集合清空，存下的正好是要续上的。

**后续想法**：
- 重试已经开始跑、却被退出打断的那次（运行记录为中断）仍不会在重启后再试；与被打断的普通定时运行一致，是否要统一补跑，待定。
- 任务页可显示「将在 HH:MM 自动重试」（目前只在日志里），重启后续上的也一样。
- 仍待做：合并 `runTaskTriggerOn` 与 `StartDryRun` 的选项拼装；WebUI / 桌面端的「试运行」入口。

## 2026-12-15 06:05 Pacific/Honolulu (HST)：任务列表、任务页侧栏与任务页标出「HH:MM 自动重试」「接电后补跑」，不再只显示失败 / 跳过的那次和明天的「下次」（BUG，界面与实际行为矛盾）

接上两轮后续想法（「任务页可显示将在 HH:MM 自动重试」「接上电源后运行的任务列出名字」）。

- **问题**：定时运行失败后的自动重试（`policyRuns.kept`）和省电挂起后接电补跑（`power.deferred`）都在 runs 表之外：任务页只看得到一次「失败」或「跳过」，旁边是「下次 明天 9:00」，看起来这个时段就丢了。用户于是手动再点一次运行，几分钟后自动重试又跑一次（重复花费）；或者以为省电把这次吞了。前两轮已让两者在重启后续上，界面却从来没说过。
- **改法**（不加任何限制，只是显示）：
  - `App.TaskHolds()` 从内存读出每个任务最早的待重试（到期时间、第几次）与省电挂起时间；退出过程中（`closing`）不再列出待重试。WebUI 新增可选依赖 `TaskHolds`，`/api/tasks` 与 `/api/tasks/{id}` 对启用中的任务带上 `retry_at` / `retry_attempt` / `power_held_since`（RFC 3339 UTC，没有时省略；暂停的任务重试 / 补跑不会跑，不显示）。
  - 这些是内存状态、没有数据库写入，所以并入 `policyWaitSig`：`/api/rev` 与变化推送在安排 / 触发重试、挂起 / 放行时都会变，页面无需轮询就更新。
  - 界面：状态列 / 侧栏 / 任务页标题旁新增胶囊「0:21 自动重试」（info）与「接电后补跑」（warn），说明放 tooltip（几点、第几次、重启也会续上、可以现在就运行；跳过 / 超出补跑期限的不补）。zh-CN / en 文案；全部经 `esc`，不用原生对话框。
- **前后对比**（演示数据：Sync Issues 待第 1 次重试、Clean Logs 省电挂起）：

| 项 | 改前 | 改后 |
|---|---|---|
| 任务接口里的待重试 / 省电挂起 | 无 | `retry_at`+`retry_attempt` / `power_held_since` |
| 列表 / 侧栏 / 任务页可见的提示 | 0 | 2 个胶囊 + tooltip |
| 安排或触发重试后页面更新 | 等下一次数据库变化 | `/api/rev` 立即变化 |
| 1024×655 横向滚动 | 无 | 无（石墨 / 潮汐 / 午夜、zh-CN / en） |

- **测试**：`internal/app/taskholds_test.go`（`TestTaskHolds`：失败后列出约 1 分钟后的第 1 次重试、省电挂起并存、退出后不再列出重试）；`internal/webui/task_holds_test.go`（`TestTaskHoldsAPI`：详情 / 列表字段、rev 变化、暂停后不显示；`TestTaskHoldsUI`：接线、i18n、node 跑胶囊渲染与转义）。去掉 `applyTaskHold` 后 `TestTaskHoldsAPI` 失败。旧 UI 接线测试的期望串同步更新。`go test ./...`、`go test -race`（相关）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **截图**：`/workspace/tidebot-shots/2026-12-15-0600-task-holds-{zh-CN,en,zh-CN-tide,zh-CN-midnight}.png`（1024×655，悬停显示重试 tooltip）。

**心得**：凡是「已承诺稍后再跑」的内存状态，除了落盘（前两轮）还要进界面和 rev 指纹，否则用户会凭看到的「失败 + 明天」去手动重跑，造成重复运行。`PolicyWaits` 这条「内存状态 → DTO → rev 指纹」的路径可以直接复用。

**后续想法**：
- 首页「接下来 24 小时」也可以列出待重试 / 接电补跑的那一次。
- 用户在等待重试期间手动「立即运行」并成功后，待重试仍会再跑一次；可考虑在手动运行成功后取消该任务的待重试（需要定好规则：手动运行算不算这次时段的结果）。
- 设置页「N 个任务在等电源」仍只有数字，可以复用 `TaskHolds` 列出任务名。

## 2026-12-15 09:56 Pacific/Honolulu (HST)：等待自动重试期间任务已成功（手动「立即运行」、按钮、Webhook 或下一个时段），不再多跑一次重试（资源浪费 / 界面与行为矛盾）

接上一轮后续想法：「用户在等待重试期间手动『立即运行』并成功后，待重试仍会再跑一次」。

- **问题**：定时运行失败后 1–5 分钟内等待自动重试。用户看到上一轮新加的「HH:MM 自动重试」或失败，常会直接点「立即运行」；成功后：
  - 重试照样跑一次完整运行（再花一次钱，写目录类任务还会再改一遍）；
  - 任务页 / 列表 / 侧栏的「HH:MM 自动重试」胶囊一直挂到重试真正跑完；
  - 若重试触发时用户的运行还在跑（目录忙 / 账本待写），重试等到它结束后照跑，不再看一眼结果；
  - 内存里的重试（非重启恢复的）连「已有新的定时运行」都不查，分钟级 cron 的下一个时段与重试会先后各跑一次。
- **规则**（「哪些成功算任务恢复」）：同一任务、成功、结束时间晚于失败放弃的时刻；触发类型不在 `notRescueKinds`（试运行 / 优化器变体 / 工作流节点 / 需求整理 / 插件生成 / 依赖检查 / 技能组合评估 / 会话轮次，这些跑的不是任务本身或尚未采用的副本）。工作流任务看 `workflow_runs`（`task_id`）。只「取消多余的重试」，不加任何限制、不改重试次数与熔断。
- **改法**：
  - `cancelPendingRetries`：任务的一次运行成功（`RunPromptEx` 与 `notifyTaskWorkflow` 的成功分支）时立即停掉该任务的待重试计时器、从 `policy.retries` 删掉；`TaskHolds` / rev 随之变化，胶囊立即消失。携带的失败通知一并丢弃（任务已恢复，与「重试成功不发失败」一致）。
  - `runRetry`：重试触发时（内存与重启恢复两条路径共用）再用 `retrySuperseded` 查库：已有成功 → 不跑、不发；已有更新的定时运行但还没成功 → 不跑，发出原先那条失败通知（新运行自己报结果）。
  - `runPolicyAttempt` 的等待循环里，重试每次重新尝试前也查一次（ctx 里带失败时刻 `retrySinceKey`）。
- **前后对比**（测试数据；一次定时失败后等待重试）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 等待期间手动运行成功：重试运行数 / 成功运行数 | 1 / 2 | 0 / 1 |
| 同上：「自动重试」胶囊与 `policy.retries` | 挂到重试跑完（约 1–5 分钟） | 手动运行结束即消失 / 清空 |
| 重试触发时在等用户的运行，之后用户的运行成功 | 等完照跑 1 次 | 0 次，无失败通知 |
| 内存重试触发时已有新的定时运行在跑 | 再跑 1 次 | 0 次，原失败通知照发 1 条 |
| 试运行 / 优化器变体成功 | — | 不算恢复，重试照常 |

- **测试**：`internal/app/retry_supersede_test.go`：`TestManualSuccessCancelsPendingRetry`（端到端：失败→待重试→手动成功→计时器 / 设置 / 胶囊清空、3 秒后 0 次重试、0 条失败通知）、`TestRetrySuperseded`（手动 / 按钮 / 工作流运行算，试运行 / 优化 / 失败 / 早于失败的不算，运行中的 cron 算「被接替」不算「恢复」）、`TestRunRetryMootNotice`（恢复丢通知、被接替发通知）、`TestWaitingRetryMootAfterSuccess`（等待账本期间用户运行成功）。逐个去掉改动后分别失败。`go test ./...`、`go test -race`（重试 / 重启 / 省电 / 等待相关）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无新控件（已有胶囊提前消失），没有截图。
- **灵感**：uptime-kuma（louislam/uptime-kuma `server/model/monitor.js`）：`beat()` 里 UP 心跳把 `retries = 0`，`isImportantBeat` 把 PENDING → UP 视为不需要通知——重试中途一次成功就结束重试、不补发失败。只借思路。

**心得**：「已承诺稍后再跑」的状态除了落盘、进界面，还要有「何时作废」：作废条件放在触发点查库（覆盖重启恢复和计时器已触发的竞态），再在成功时主动取消（让界面立即更新），两处共用同一条规则。

**后续想法**：
- 省电挂起（`power.deferred`）同理：挂起期间用户手动运行成功，接电后补跑也可作废（`powersave.go` 复用 `retrySuperseded`）。
- 手动运行失败时是否应把它当作「这次重试」并顺延，目前不改（重试仍按原计划跑）。
- 首页「接下来 24 小时」列出待重试 / 接电补跑，设置页「N 个任务在等电源」列出任务名，仍待做。

## 2026-12-15 13:53 Pacific/Honolulu (HST)：省电挂起的定时运行在等电源期间任务已成功（手动「立即运行」、按钮、Webhook、插着电的下一个时段），接电后不再多跑一次补跑（资源浪费 / 界面与行为矛盾）

接上一轮后续想法第一条：上一轮让「成功即作废待重试」，省电挂起（`power.deferred`）还没有同样的规则。

- **问题**：电池模式下定时运行被挂起（skipped），任务进入「接上电源后运行」集合。用户看到任务页的「接电后补跑」胶囊，手动点「立即运行」（手动运行不受省电限制）并成功后，任务仍留在集合里：胶囊不消失、设置页仍显示「1 个任务在等」，插上电源后再完整跑一次（同一次时段成功 2 次、花两份钱）。重启后从 settings 恢复的同样如此。
- **改法**（不加任何限制）：
  - 抽出 `taskSucceededSince`（原 `retrySuperseded` 里的两条查询：runs 里算任务本身的成功运行 + 工作流任务的 workflow_runs），两处共用同一条「算不算任务本身的运行」规则（`notRescueKinds`：试运行、优化器变体、节点运行、辅助运行、会话不算）。
  - 成功钩子由 `cancelPendingRetries` 改为 `taskRecovered`：取消待重试 + `dropPowerHold`（从等待集合删掉并写回 settings，rev 指纹随 TaskHolds 变化，胶囊即时消失；观察者在下一次检查时自行停止）。
  - `catchUpAfterPower` 放行前再查一次库：第一次挂起之后有成功运行就不补跑（覆盖重启前的成功、钩子没看到的竞态）。失败、早于挂起的成功、试运行成功都不算，照常补跑。
- **前后对比**（`TestManualSuccessDropsPowerHold`：电量 15 %，两个任务被挂起，其中一个手动运行成功后接电）：

| 项 | 改前 | 改后 |
|---|---|---|
| 手动成功后「等电源」任务数 / 胶囊 | 2 / 仍显示 | 1 / 立即消失 |
| 手动成功后重启再恢复 | 仍恢复该任务 | 不恢复 |
| 接电后该任务成功运行次数 | 2（手动 + 补跑） | 1（手动） |
| 重启前已成功（只在库里）后接电补跑（手动 / Webhook） | 各 1 次 | 0 次 |
| 试运行成功 / 手动失败 / 挂起前的成功 | 补跑 1 次 | 补跑 1 次（不变） |

- **测试**：新增 `internal/app/powersave_supersede_test.go`（`TestManualSuccessDropsPowerHold`、`TestPowerCatchUpSkipsAfterSuccess`）；`TestPowerSavingHoldsScheduledRuns` 原先断言「手动成功后接电仍补跑一次」，正是本 BUG，改为断言手动成功后不再等待、再挂起一次后照常补跑。去掉改动后 3 个测试分别失败。`go test ./...`、`go test -race`（省电 / 重试 / 重启相关）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无新控件（已有「接电后补跑」胶囊提前消失），没有截图。

**心得**：同一类「承诺稍后再跑」的状态（待重试、省电补跑）应共用一个「任务已恢复」入口（`taskRecovered`），以后再加新的等待状态时只需挂到这里，否则很容易像这次一样只修了一半。

**后续想法**：
- 首页「接下来 24 小时」列出待重试 / 接电补跑；设置页「N 个任务在等电源」列出任务名，仍待做。
- 免打扰时段挂起的定时运行（`Sched.QuietState`）是否也有同类「已成功仍补跑」问题，待查。

## 2026-12-15 18:11 Pacific/Honolulu (HST)：免打扰时段 / 暂停定时期间已手动运行成功的任务，结束时不再补跑同一个时段（资源浪费 / 重复运行）

接上一轮后续想法「免打扰时段挂起的定时运行是否也有同类『已成功仍补跑』问题」：有。

- **问题**：免打扰时段（或「暂停定时」）期间到点的定时运行先不启动，任务保持到期，结束时按错过运行规则补跑一次。手动运行、按钮、Webhook 不受免打扰影响，用户在时段里手动跑过并成功后，结束时仍再跑一次同一个时段：例如每天 23:00 的任务、免打扰 22:00–08:00，23:30 手动跑成功，08:00 又完整跑一遍（多花一份钱，写目录类任务再改一遍）。
- **规则**（与待重试 / 省电补跑同一份 `notRescueKinds`）：错过的时段 t 已被「t 之后**开始**、成功的任务本身运行」完成（runs 按 `started_at`，工作流任务看 `workflow_runs`）；只保留最近一次这类运行之后的时段。用开始时间而不是结束时间：`queue` 任务到点时还在跑的那次（开始于时段之前）不算，原有排队行为不变。失败、试运行、优化器变体、节点 / 辅助运行、会话轮次不算。不加任何限制。
- **改法**：
  - `scheduler.Settled` 钩子：`handleDue` 先拿真实的错过时段（免打扰折叠到结束时刻**之前**，否则时段里的手动运行永远早于折叠后的时刻），全部已完成 → 不跑、照常推进 `next_run_at`；剩下的再走 `deferQuiet` + `Catchup`。
  - `app.settledSlots` / `lastOwnSuccessStart`：两条 `ORDER BY julianday(started_at) DESC LIMIT 1` 查询。
  - 设置页免打扰说明（中 / 英）补一句「期间已手动运行成功的不再补跑」。
- **前后对比**（测试数据）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 每天 23:00，免打扰 22:00–08:00，23:30 手动成功：该时段成功运行数 | 2（手动 + 08:00 补跑） | 1 |
| 每小时任务，同上，23:30 手动成功 | 手动 + 08:00 补跑 1 次 | 不变（23:30 之后的时段仍欠 1 次） |
| 暂停定时期间手动成功后恢复 | 补跑 1 次 | 0 次 |
| 时段里试运行 / 优化器 / 会话成功、手动失败 | 补跑 1 次 | 补跑 1 次（不变） |
| `queue` 任务到点时手动运行还在跑、之后成功 | 跑完后排队运行 1 次 | 不变 |

- **测试**：`internal/app/settled_slots_test.go`（`TestSettledSlots`：手动 / Webhook / 工作流运行算，试运行 / 优化 / 会话 / 失败 / 开始于时段之前的不算，每小时时段只去掉手动运行之前的，调度器已接上钩子）；`internal/scheduler/settled_test.go`（`TestSettledSeesRealSlots`：钩子看到的是免打扰折叠前的真实时段；全部完成时不跑且推进 `next_run_at`；部分完成时剩余时段照常折叠交给 `Catchup`）。`go test ./...`、`go test -race`（scheduler 全部、app 中免打扰 / 补跑 / 省电 / 重试 / 重启相关）、`go vet`（GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：只改了设置页说明文字，没有截图。
- **灵感**：cronie 的 anacron（cronie-crond/cronie `anacron/lock.c` 的 `consider_job`）：按作业的上次运行时间戳判断，周期内已经跑过就不再跑——看「是否已有结果」而不是「是否错过了时刻」。只借思路。

**心得**：判断「欠不欠这次运行」要在折叠 / 改写时刻之前做：免打扰把时段挪到结束时刻后，时段里发生的一切都显得「更早」，规则就失效了。

**后续想法**：
- 首页「接下来 24 小时」列出待重试 / 接电补跑 / 免打扰结束补跑；设置页「N 个任务在等电源」列出任务名，仍待做。
- 计算机睡眠错过的时段在唤醒后立即补跑，用户来不及手动；但服务端多实例 / 外部 API 触发的运行也会被同一规则覆盖，目前没有反例。

## 2026-12-15 21:56 Pacific/Honolulu (HST)：首页「接下来 24 小时」列出待重试、接电补跑与免打扰结束补跑（BUG，界面与实际行为矛盾）

接前几轮后续想法（「首页『接下来 24 小时』列出待重试 / 接电补跑 / 免打扰结束补跑」）。

- **问题**：首页「接下来 24 小时」只从当前时刻往后算 cron 时段，tidebot 已经承诺的三类运行都不在里面：
  - 等待中的自动重试（几分钟后就跑）；
  - 省电挂起、接电后补跑的那一次；
  - 免打扰时段内已经到点的时段：22:00–08:00 免打扰、每天 23:00 的任务，23:30 打开首页只看到「明天 23:00（推迟到 08:00）」，今天 23:00 这次会在 08:00 跑却完全不显示。
  上一轮任务列表 / 任务页已有胶囊，但首页这张卡是用户最常看的「接下来会发生什么」，于是仍会手动再跑一次。对于免打扰这一类，首页甚至给出了错误的下一次时间。
- **改法**（只显示，不加任何限制）：
  - `scheduler.QuietHeld(ctx, now)`：处于免打扰且未暂停定时时，对已到点的启用任务按 poll 在窗口结束时的同一套规则（`Settled` → 折叠到窗口结束 → `Catchup`）判断这次是否还会补跑，返回「任务 → 第一个仍欠的时段」。只读：不认领、不推进 `next_run_at`。
  - WebUI 新增可选依赖 `QuietHeld`；`/api/dashboard` 的 `next` 经 `promisedRuns` 合入：`kind: "retry"`（`at` = 重试时间、`attempt`）、`kind: "power"`（`since` = 挂起时间，排在最前）、`kind: "catchup"`（`at` = `quiet_until` = 免打扰结束、`since` = 被压住的时段）。同一免打扰窗口内该任务后续的时段会折叠进这次补跑，故不再重复列出；暂停的任务、超过 24 小时的重试不列；之后仍按时间排序并截到 12 条。`/api/schedule`、`/api/overview` 不变。
  - 界面：`next24Row` 遇到 `kind` 改用 `next24Promised`：重试显示时间 + 「自动重试（第 N 次）」（info 色），接电补跑时间列显示闪电图标 + 「接电后补跑」（warn 色），免打扰补跑显示结束时间 + 月亮「补跑 23:00 的时段」。原因放 tooltip（复用 `td.hold_retry_tip` / `td.hold_power_tip`，新增 `home.row_catchup_tip`）。这些行没有「跳过这次」按钮（跳过只作用于 cron 时段），用占位保持栅格；暂停定时的「已暂停」标记与跳过后的就地刷新都只作用于普通时段（`:not([data-kind])`）。全部经 `esc`，不用原生对话框；zh-CN / en。
- **前后对比**（22:00–08:00 免打扰、每天 23:00 的任务，23:30 打开首页；另有一个任务 5 分钟后第 2 次重试、一个任务省电挂起）：

| 项 | 改前 | 改后 |
|---|---|---|
| 首页列出的待重试 / 接电补跑 | 0 / 0 | 1 / 1（带 tooltip） |
| 免打扰期间已到点、08:00 会跑的那次 | 不显示，首行是「明天 23:00」 | 「08:00 · 补跑 23:00 的时段」 |
| 同一免打扰窗口里会折叠成一次的多个时段 | 每个时段一行 | 一行 |
| 没有承诺运行时的接口 | — | 与改前相同（无 `kind` 字段） |
| 1024×655 横向滚动 | 无 | 无（石墨 / 潮汐 / 午夜、zh-CN / en） |

- **测试**：`internal/scheduler/quiet_held_test.go`（`TestQuietHeld`：只列已到点且会补跑的任务、`Settled` 掉的 / `Catchup` 为 0 的 / 未到点的不列，`Catchup` 在窗口结束时刻衡量，不运行、不改 `next_run_at`，免打扰关闭 / 暂停定时返回 nil）；`internal/webui/promised_runs_test.go`（`TestPromisedRunsHome`：顺序 power → retry、字段、免打扰补跑替代同窗口时段且保留窗口后时段、暂停任务与 30 小时后的重试不列、无承诺时无 `kind`；`TestPromisedRunsUI`：接线、i18n、node 渲染与转义、无跳过按钮）。去掉 `promisedRuns` 调用后 `TestPromisedRunsHome` 失败。`go test ./...`、`go test -race`（scheduler 全部、webui 相关）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l`、`build-webui.py --check`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-12-15-2200-next24-promised-{zh-CN,zh-CN-nohover,en,zh-CN-tide,zh-CN-midnight}.png`（1024×655，演示数据；三行承诺运行是在截图脚本里注入 `/api/dashboard` 响应的，悬停显示重试 tooltip）。
- **灵感**：systemd 的 `systemctl list-timers`（systemd/systemd `src/systemctl/systemctl-list-units.c` 的 `output_timers_list`）把每个计时器的 NEXT 与 LAST 并列，持久化计时器错过的触发也会作为「下一次」立即列出——「接下来要跑什么」应该包含所有已承诺的触发，而不只是日历表达式算出的。只借思路。

**心得**：「接下来」列表的数据源不能只是 cron 表达式；凡是调度器已经承诺、但还没有 run 行的东西（重试计时器、电源等待、免打扰压住的时段），都要用和调度器同一套规则只读地算一遍再合进来，否则首页给出的下一次时间本身就是错的。

**后续想法**：
- 设置页「N 个任务在等电源」列出任务名，仍待做。
- 免打扰期间的待重试是否也该等到免打扰结束？目前重试计时器不看免打扰，首页按实际行为显示重试时间；若要改需另定规则。
- 暂停全部定时期间同样有「已到点、恢复后补跑」的时段，首页目前只显示暂停横幅，可考虑同样列出。

## 2026-12-16 01:57 Pacific/Honolulu (HST)：插件页「运行状况」与 /metrics 的数据目录大小不再每次全盘遍历（性能）

- **问题**：`BuildDashboard`（插件页 `rpc("dashboard")` 与 Prometheus `/metrics` 共用）每次调用都 `filepath.Walk` 整个数据目录求 `disk_bytes`。运行日志、会话、托管工具环境（npm / Python 环境）、能力快照加起来很容易 10 万+ 文件：每次打开插件页、每次抓取 `/metrics` 都要全量遍历一遍，几个调用方同时来就各遍历一遍。macOS / Windows 的 stat 更慢，冷缓存时更久。
- **改法**（`internal/app/datasize.go`）：
  - 同一时刻只跑一次遍历，并发调用共享结果。
  - 1 分钟内直接复用；1–10 分钟先返回上次的值，同时后台刷新一次（抓取方永不等待）；超过 10 分钟或从未算过则先遍历再回答，界面上不会出现 10 分钟以上的旧值。
  - 清理（自动 / 手动）、压缩数据库、创建 / 删除备份后作废缓存；作废前已开始的遍历结果不算新鲜，等待方会再算一次。
  - 遍历改用 `filepath.WalkDir`，不跟随符号链接，只统计普通文件（与原口径一致）；Windows 上目录项自带大小，少一次 stat。
  - 不加任何限制，数值口径不变；无界面改动。
- **前后对比**（Linux，15 万个小文件的数据目录，页面缓存已热）：

| 项 | 改前 | 改后 |
|---|---|---|
| 每次 `dashboard` / `/metrics` | ~280 ms（每次全量遍历） | 首次 ~300 ms，之后 0.13 ms |
| 8 个并发冷调用 | 8 次遍历 | 1 次遍历 |
| 每 15 秒抓取一次 `/metrics`，1 小时内遍历次数 | 240 | ≤60（后台刷新，抓取不等待） |
| 显示值最大陈旧度 | 0 | ≤10 分钟；清理 / 备份后立即重算 |

- **测试**：`internal/app/datasize_test.go`：`TestDataDirBytesCache`（首次遍历且与 `walkSize` 一致；新鲜期内不遍历；过期先返回旧值、后台刷新一次后拿到新值；超过 10 分钟同步重算；`runCleanup`、`ShrinkDatabase` 后重新遍历）、`TestDataDirBytesSingleWalk`（16 个并发调用只遍历 1 次；作废前开始的遍历不算新鲜）、`TestWalkSize`（只算普通文件、不跟随目录 / 文件符号链接、目录不存在为 0）。`go test ./...`、`go test -race`（新测试 ×10）、`go vet`（GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。
- **灵感**：moby/moby `daemon/disk_usage.go`（`containerDiskUsage` / `imageDiskUsage`：「makes sure that only one calculation is performed at the same time」，并发的 `docker system df` 共享一次计算）。只借思路；在此之上加了短时复用与「先给旧值、后台刷新」。

**心得**：给「状态 / 指标」类接口算的东西要看调用频率而不是看页面打开频率：同一个函数同时服务人点开的页面和每 15 秒一次的抓取，全盘遍历就从「偶尔慢一下」变成持续的 IO 负载。

**后续想法**：
- 设置 › 数据（`StorageUsage`）同样每次打开都分段遍历（日志、会话、能力、其他），且清理预览又遍历一次；可共用一次遍历的分段结果。
- `BuildDashboard` 的 7 天耗时 p50 / p95 把 7 天内所有 `duration_ms` 读进内存排序，运行量大时可改为 SQL `ORDER BY … LIMIT 1 OFFSET n`（走索引）。

## 2026-12-16 05:53 Pacific/Honolulu (HST)：设置 › 数据打开时只遍历一次，打包日志的原始大小不再每次重读（性能）

接上一轮后续想法（「设置 › 数据（`StorageUsage`）每次打开都分段遍历，且清理预览又遍历一次」）。

- **问题**：`StorageUsage`（设置 › 数据的 `storage.get`，以及改保留设置、立即清理、压缩数据库后的刷新）先为占用条遍历一遍，再在 `planRetention` 里为「立即清理」预览把同样的东西再遍历一遍：每个运行日志、每个产物文件夹（逐个 `dirSize`）、每个 Claude Code 对话记录及其旁路文件夹、孤儿会话文件夹都量两次。另外每个已 gzip 的日志每次打开都要 open + seek + read 末尾 4 字节取原始大小，2 万条日志就是上万次打开。`dirSize` 还用 `filepath.Walk`，对每个目录也 lstat 一次。
- **改法**（`internal/app/storage_scan.go`）：
  - `scanStorage` 一次列出运行日志 / 产物、对话记录、会话文件夹；占用条与清理预览（新的 `planRetentionScan`）共用。`planRetention` 本身仍现场扫描，自动 / 手动清理行为不变。
  - 会话文件夹一次遍历同时得出整个文件夹与 `work/` 的大小（`sessionEntry.measure`，按需计算、只算一次）：占用条量过的，预览里的孤儿文件夹与闲置会话的 `work/` 直接复用；自动清理没量过就照旧只量孤儿与 `work/`，不会多遍历活跃会话。符号链接不跟随，`work/` 是链接时不算文件夹，与原口径一致。
  - `gzRawCache`：打包日志的原始大小按路径缓存，以大小 + 修改时间校验（`.log.gz` 写一次不再追加），每次只保留本次见到的日志，被删的自动忘掉。
  - `dirSize` 改用 `filepath.WalkDir`（只 stat 文件；Windows 目录项自带信息）。
  - 显示口径、清理计划不变；不加任何限制；无界面改动。
- **前后对比**（Linux，2 万条运行日志其中 1.6 万已 gzip、3000 个产物文件夹 × 5 文件、600 个会话文件夹 × 24 文件、540 个对话记录 × 6 文件；页面缓存已热；`TIDEBOT_PERF=1 go test ./internal/app -run TestStorageUsagePerf`，5 次平均，各测 3 轮）：

| 项 | 改前 | 改后 |
|---|---|---|
| 每次打开设置 › 数据（`StorageUsage`） | 479–529 ms | 227–253 ms |
| 运行日志 / 产物 / 对话记录遍历次数 | 2 | 1 |
| 每次打开读取 gzip 尾部的文件数 | 16000 | 首次 16000，之后 0（仅变化的重读） |
| 占用总量 / 预览文件数 | 24619896 B / 12090 | 相同 |

- **测试**：`internal/app/storage_scan_test.go`：`TestStorageUsageSharedScanMatchesFresh`（日志 / 产物 / 孤儿会话 / 闲置 `work/` 四类都有删除项；共用扫描的预览与现场 `planRetention` 文件数、字节逐项一致，量过与没量过的扫描计划相同；会话占用等于逐文件夹 `dirSize` + 对话记录）、`TestSessionEntryMeasure`（整体与 `work/` 大小、修改时间与 `dirSize` 一致，`workshop/` 不算 `work/`，不跟随符号链接，`work/` 为链接时不算，只量一次）、`TestStorageUsageReusesPackedLogSizes`（第二次 0 次读取、内容变化重读、删除后从缓存移除）。`internal/app/storage_scan_perf_test.go` 的 `TestStorageUsagePerf` 平时用小数据跑通，`TIDEBOT_PERF=1` 打印上表数字。`go test ./...`、`go test -race`（存储 / 清理 / 会话相关）、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。
- **灵感**：restic/restic `internal/archiver/archiver.go` 的 `fileChanged`：大小与修改时间（及 ctime / inode）都与父快照节点一致的文件不再重读内容。只借思路；这里用于 gzip 原始大小，外加「一次扫描多处读」。

**心得**：同一个接口里两个「各自正确」的统计函数（占用条、清理预览）各自去列目录，单看都没问题，合起来就是双倍 IO；扫描结果应该在请求内作为数据传下去，而不是每个函数自己去盘上取。

**后续想法**：
- `BuildDashboard` 的 7 天耗时 p50 / p95 仍把所有 `duration_ms` 读进内存排序，可改为 SQL 取第 n 行（走索引）。
- 设置 › 数据与插件页 `disk_bytes` 仍各自遍历数据目录；可考虑让 `dataSizeCache` 复用 `StorageUsage` 的总量（口径需对齐：后者含备份目录、按分段统计）。
- 设置页「N 个任务在等电源」列出任务名，仍待做。

## 2026-12-16 09:58 Pacific/Honolulu (HST)：插件页「运行状况」与 /metrics 的运行次数、7 天耗时 p50 / p95 只读索引（性能）

接上一轮后续想法（「`BuildDashboard` 的 7 天耗时 p50 / p95 把所有 `duration_ms` 读进内存排序，可改为 SQL 取第 n 行」）。

- **问题**：`BuildDashboard`（插件页 `rpc("dashboard")` 与 Prometheus `/metrics` 共用）里：
  - 7 天耗时：`SELECT duration_ms … WHERE created_at >= ?` 走 `idx_runs_created_id(created_at, id)`，但 `duration_ms` 不在索引里，每条运行都要回表读整行（含提示词、回答文本），一周 5 万条运行就是 5 万次回表。
  - 24 小时 / 7 天按状态计数：`GROUP BY status` 被规划为扫描整个 `idx_runs_status_created`，即全部历史运行（20 万条）各读一遍，且 24 小时、7 天各扫一次。
- **改法**：
  - 迁移 059：`idx_runs_created_id` 改为 `(created_at, id, duration_ms)`，耗时查询变为只读索引（COVERING INDEX）。运行列表仍按前缀 `(created_at, id)` 排序，没有新增索引。
  - 新的 `runCountsSQL`：用递归 CTE 逐个跳到下一个状态（松散索引扫描，每个状态一次 seek），每个状态的 24 小时 / 7 天计数是 `idx_runs_status_created` 上的两个区间；两个时间窗一条 SQL。结果与 `GROUP BY` 相同（没有运行的状态不出现在该时间窗的 map 里）。
  - `durationPercentiles`：取第 n 行的方案实测更慢（见下表，SQLite 对每个分位都要把整窗排序），所以仍在 Go 里排序，只是数据改从索引读；取值规则不变（`len/2`、`len*95/100`，越界取最后一个）。
  - 数值口径不变；不加任何限制；无界面改动。
- **前后对比**（Linux，7 天内 5 万条 + 更早 15 万条运行，每条带 ~1.8 KB 回答；页面缓存已热；`TIDEBOT_PERF=1 go test ./internal/app -run TestDashboardDurationPerf`，每次 10 次平均）：

| 项 | 改前 | 改后 |
|---|---|---|
| 每次 `BuildDashboard`（插件页 / `/metrics`） | 137–151 ms | 25–34 ms |
| 读 7 天 `duration_ms` | 92 ms（5 万次回表） | 17–20 ms（只读索引） |
| 两个时间窗按状态计数 | 21 + 30 ms（各扫全部 20 万条索引项） | 一条 SQL，按状态 seek |
| 方案对比：SQL `ORDER BY duration_ms LIMIT 1 OFFSET n` 取 p50 | 109 ms（无覆盖索引）/ 36–41 ms（有） | 未采用 |
| `idx_runs_created_id` 大小（20 万条） | 16.4 MB | 17.9 MB（+约 8 B/条；单独建 `(created_at, duration_ms)` 部分索引是 +12 MB，未采用） |
| p50 / p95 | 299974 / 569978 ms | 相同 |

- **测试**：`internal/app/dashboard_duration_test.go` `TestDashboardRunCountsAndDurations`（6 种状态、跨 8.6 天、部分无耗时的 400 条运行：24 小时 / 7 天计数与 `GROUP BY` 逐项一致；p50 / p95 与全量排序一致；空窗为空 map 与 0；单条运行两个分位都是它；耗时查询计划为 `COVERING INDEX idx_runs_created_id`，计数查询计划不含 `SCAN runs`、走 `idx_runs_status_created`）。`internal/app/dashboard_duration_perf_test.go`（`TIDEBOT_PERF=1` 才跑，输出耗时与索引大小）。原有运行列表计划测试（`runs_page_test` 期望 `idx_runs_created_id`）不变通过。`go test ./...`、`go test -race`（新测试与数据目录缓存测试 ×3）、`go vet ./...`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。
- **灵感**：PostgreSQL wiki「Loose indexscan」的递归 CTE 写法（每一步取「大于当前值的最小值」，用索引 seek 代替 DISTINCT / GROUP BY 全扫描）；SQLite 文档「覆盖索引」（queryplanner.html 1.7 Covering Indexes）。只借思路。

**心得**：「改成 SQL 取第 n 行」听起来更省，实测反而更慢：真正的成本是回表，不是 Go 里排序 5 万个整数。先量清楚时间花在哪一步，再决定改哪里；能在已有索引末尾加一列解决的，不必再建一个索引。

**后续想法**：
- `BuildDashboard` 今日 / 7 天花费两次 `SUM(AmountExpr…)` 也按 `idx_cost_created` 回表，运行多时可合并为一条 SQL 或加覆盖列（需先量 `cost_ledger` 的真实行宽）。
- 设置页「N 个任务在等电源」列出任务名，仍待做。
- 设置 › 数据与插件页 `disk_bytes` 仍各自遍历数据目录（`dataSizeCache` 复用 `StorageUsage` 总量，口径需对齐）。

## 2026-12-16 13:55 Pacific/Honolulu (HST)：设置 › 通用 › 电源的「N 个任务在等电源」列出是哪些任务（界面与行为对齐）

接连续多轮挂着的后续想法（「设置页『N 个任务在等电源』仍只有数字，可以列出任务名」）。

- **问题**：电池模式下挂起的定时运行在设置页只显示「3 个任务在等电源：接上电源后各补跑一次。」，不知道是哪几个；要逐个打开任务列表找「接电后补跑」胶囊。等电源期间被删除的任务也算在数字里，但接电后并不会运行。
- **改法**：
  - `power.get` / `power.settings` 的 `PowerView` 新增 `waiting_tasks`（`id`、`name`、`since` RFC 3339 UTC），按首次挂起时间、名称、id 排序（刷新时顺序不跳）。`waiting` 改为同一快照的长度，数字与列表不会不一致；在锁外查任务名，不阻塞电源监视。已删除的任务 `name` 为空。
  - 页面 `powerWaitList`：提示下方一行任务名，每个链接到任务页，tooltip「从 今天 6:32 起等电源」；已删除的显示「已删除的任务」（无链接，tooltip 说明不会运行）；超过 5 个折叠成「另 N 个」，其余名称在 tooltip。全部经 `esc` / `enc`；zh-CN / en；只用主题变量，三主题正常，1024×655 无横向滚动。
  - 不加任何限制；没有「现在就跑」按钮（手动运行本来就不受省电影响，可点名称进任务页运行）。
- **测试**：`internal/app/powersave_list_test.go` `TestPowerViewListsWaitingTasks`（空闲时无列表；三个等待中按首次挂起时间排序、重复挂起保留最早时间、已删除任务无名称；JSON 为 UTC、名称原样（页面负责转义）；同时间按名称再按 id；`power.settings` 返回同一列表）。`internal/webui/power_wait_list_test.go` `TestPowerWaitList`（node 跑真实 `powerWaitList`：空 / 缺省不输出；名称转义、id 编码进链接、since 进 tooltip；已删除无链接；8 个只显示 5 个链接，「另 3 个」tooltip 含其余名称；i18n 与 CSS 存在）。`go test ./...`、`go test -race`（新测试 ×5）、`go vet`（GOOS=windows/darwin）、`gofmt -l`、`check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-12-16-1400-power-waiting-list-{zh-CN,en,zh-CN-tide,zh-CN-midnight}.png`（1024×655，演示数据；等待列表是截图脚本注入 `power.get` 响应的，悬停第一个名称显示 tooltip）。

**心得**：只给数字的提示其实是把查找工作推给用户；同一份内存集合已经有 id，多带一个名称几乎零成本。数字和列表要出自同一个快照，否则在电源恢复的那一刻会出现「2 个任务」旁只有 1 个名字。

**后续想法**：
- 设置页打开时电源卡片不随等待集合变化刷新（接电后补跑完仍显示旧列表，直到重新打开）；可把等待集合纳入 `/api/rev` 指纹或在 rev 变化时重新 `power.get`。
- 删除任务时可顺手把它从 `power.deferred` / `policy.retries` 移除，而不是等补跑时才丢弃。
- `BuildDashboard` 今日 / 7 天花费两次 `SUM` 回表，仍待量。

## 2026-12-16 18:00 Pacific/Honolulu (HST)：删除 / 暂停任务后，等待中的自动重试不再照跑（BUG）

接上一轮后续想法「删除任务时可顺手把它从 `power.deferred` / `policy.retries` 移除，而不是等补跑时才丢弃」。查下来比「清理」严重：

- **问题**：定时运行失败、等自动重试（1–5 分钟）期间，用户删除或暂停了任务，重试到点后**照样运行**。运行器只对「排过队」的运行在拿到名额时检查任务状态（`runner` 里 `waited && BeforeStart`），名额空闲时直接开跑：已删除 / 已暂停的任务又跑一整次、照样花钱。重启后恢复的重试有 `retryMoot` 检查（不活跃就丢），在线时却没有，两边规则矛盾。省电挂起的任务删除后也留在 `power.deferred`，电源监视每分钟查一次、设置页一直列着「已删除的任务」直到接电。
- **改法**：
  - `tasksvc.Service.OnDeleted`：`SetStatusWhy` 把任务改成 archived（任何删除路径：任务页、批量、agentctl、卸载能力包、导入失败）提交后回调；archived→archived 不回调。
  - `App.taskDeleted`（`internal/app/task_deleted_holds.go`）：停掉该任务的重试计时器（连同它带着的失败通知）、更新 `policy.retries`，并从 `power.deferred` 移除。与「成功即取消」共用 `dropPendingRetries` / `forgetPowerHold`。
  - `runRetry` 到点先查 `taskStillRunnable`：已删除 → 静默结束；已暂停 → 不运行，发出之前那次失败的通知（失败仍是事实，与「这次尝试没跑成」的既有规则一致）。暂停后在重试到点前恢复的，重试照常，与重启恢复规则一致。
  - `runPolicyAttempt` 收尾时，已删除任务不再补发带着的失败通知（`taskGone`；读库出错不算删除，不丢通知）。
  - 不加任何限制；手动运行 / 立即运行不受影响；无界面改动。
- **前后对比**（`runRetry` 到点、名额空闲）：

| 场景 | 改前 | 改后 |
|---|---|---|
| 等重试时删除任务 | 重试照跑 1 次（成功 1 次），`policy.retries` 留到到点 | 删除时即取消，0 次运行，0 条通知 |
| 等重试时暂停任务 | 重试照跑 1 次 | 0 次运行，发 1 条之前失败的通知 |
| 省电挂起时删除任务 | 留在等待集合，监视每分钟轮询到接电，设置页列「已删除的任务」 | 立即移出，设置与重启后都不再出现 |

- **测试**：`internal/app/task_deleted_holds_test.go`：`TestDeleteTaskDropsPendingRetry`（两个任务失败等重试，删其中一个：`policy.retries`、计时器、任务胶囊只剩另一个；再删一次无副作用；另一个的重试照跑成功；被删任务 0 次重试运行、0 条失败通知）、`TestRetryOfPausedOrDeletedTask`（关掉回调直接让重试到点：已删除 0 运行 0 通知，已暂停 0 运行 1 通知；`taskGone` 对暂停 / 不存在的判断）、`TestDeleteTaskDropsPowerHold`（删除后等待数 2→1、设置列表只剩另一个、重启恢复不带回）。在 HEAD 上跑这三个测试全部失败。`go test ./...`、相关 `-race`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无改动，没有截图。
- **灵感**：sidekiq/sidekiq `lib/sidekiq/api.rb` 的 `RetrySet` / `SortedEntry#delete`：待重试的任务是存储里的一条记录，它指向的东西没了就删掉记录，而不是留给 worker 到点时撞上。只借思路。

**心得**：「到点再检查」的防线如果只在某条分支上（排过队才查），就等于没有；重启恢复路径有检查、在线路径没有，正是这种分支不对称。删除这类「终结」事件应该主动通知所有持有承诺的地方，而不是指望每个消费者到点都记得查。

**后续想法**：
- 设置页打开时电源卡片不随等待集合变化刷新（仍待做：纳入 `/api/rev` 指纹或 rev 变化时重新 `power.get`）。
- 暂停任务时是否也应立即取消重试并当场发失败通知（现在到点才发），需要权衡「暂停后马上恢复」的情况。
- 运行器只在排队后检查任务状态：其它非定时触发（工作流节点等）对已删除任务的行为可再排查一遍。

## 2026-12-16 21:55 Pacific/Honolulu (HST)：排队期间删除任务，排在后面的「立即运行」、按钮、Webhook / 文件 / 插件触发、试运行与优化器运行不再照跑（BUG）

接上一轮后续想法「运行器只在排队后检查任务状态：其它非定时触发对已删除任务的行为可再排查一遍」。

- **问题**：名额满时运行会排队，拿到名额时 `BeforeStart` 只对定时运行（`cron` / `retry`）查任务状态（`taskStillRunnable`）。用户点了「立即运行」、按钮、Webhook / 文件变化 / 插件触发、试运行或优化器变体排在后面，这时删除任务，轮到它时**照样完整运行一次并花钱**，结果挂在一个已删除的任务下。定时运行虽然会跳过，但运行页写的是「排队期间任务已暂停」，与实际（已删除）不符。
- **改法**：
  - `taskStartRefusal`（`internal/app/app.go`）：任务已删除（archived 或不存在）时，带任务 id 的任何触发都不启动，返回 `errTaskDeleted`（消息「task deleted」）；仅暂停时仍只拦定时运行（手动运行暂停中的任务本来就允许，规则不变）。工作流节点运行交给所属工作流运行处理，不在此拦。读库出错不拦。`taskStillRunnable` 改为它的包装，重试 / 等目录路径同样受益。
  - `errTaskDeleted` 通过 `Is` 视为 `errTaskInactive`：不重试、不计熔断、不发失败通知，既有判断无需改。
  - 运行页：`skipped: task deleted` → `rd.err_skip_deleted`「未启动：排队期间任务已删除，这次运行没有执行，也没有花费。」；错误码 `run_skip_deleted` 与 `wfe.run_skip_deleted`；zh-CN / en。
  - 不加任何限制：未排队的运行、快速运行、会话不受影响；另一任务排在同一队列中照常运行。
- **前后对比**（1 个名额，长运行占着，被删任务排着 定时 + 立即运行 + Webhook 共 3 次）：

| 项 | 改前 | 改后 |
|---|---|---|
| 被删任务真正启动的运行 | 2 次（立即运行、Webhook 照跑） | 0 次 |
| 定时运行的跳过原因 | 「排队期间任务已暂停」 | 「排队期间任务已删除」 |
| 失败通知 / 熔断计数 / 重试 | 0 / 0 / 0 | 0 / 0 / 0 |

- **测试**：`internal/app/queued_deleted_test.go`：`TestQueuedRunsOfDeletedTaskSkipped`（上表场景：3 次都是 `skipped: task deleted`、未开始；熔断 0；无该任务的完成 / 失败通知；同一队列里另一任务的立即运行照常开始）——在 HEAD 上失败（Webhook 运行照跑）；`TestTaskStartRefusal`（活跃 / 暂停 / 删除 / 不存在 × cron、retry、manual、webhook、button、dry_run、optimization、workflow 的判定表；`errTaskDeleted` 是 `errTaskInactive` 且不可重试）。`errinfo_test`、`skiprun_test` 补新码与新文案。`go test ./...`、新测试 `-race`、`go vet`（含 GOOS=windows / darwin）、`scripts/check-i18n.py` 通过。
- **界面**：只多一条跳过原因文案（tooltip / 运行页错误行），无布局改动，没有截图。
- **灵感**：Celery `celery/worker/request.py` 的 `Request.revoked()`：任务在真正执行前再查一次是否已被撤销，撤销是对队列里所有待执行项生效，而不是只对某种来源。只借思路。

**心得**：上一轮把「删除」接到了重试与省电挂起，但排队中的运行还是只看触发类型；「谁触发的」决定暂停时能不能跑，「任务还在不在」与触发类型无关，两件事应该分开判断。

**后续想法**：
- 删除任务时可直接取消该任务仍在排队的运行（现在要等轮到时才跳过，运行页这段时间仍显示「排队中」）。
- 工作流任务运行中被删除，后续节点仍会运行；可在工作流引擎调度下一节点前查一次任务状态。
- 外部触发（Webhook / 文件 / 插件）在触发时拒绝暂停中的任务，但排队期间被暂停的仍会运行，规则可再对齐。
- 设置页电源卡片不随等待集合刷新，仍待做。

## 2026-12-17 02:00 Pacific/Honolulu (HST)：工作流任务运行中被删除，后面的步骤不再开始；排队等名额的步骤跳过（BUG，资源浪费）

接上一轮后续想法（「工作流任务运行中被删除，后续节点仍会运行」）。

- **问题**：删除任务的确认框写着「它将不再运行」，但工作流任务的一次运行正在进行时删除任务，引擎照样按 DAG 启动后面的每个步骤，每步一次完整运行、照样花钱，执行页最后还是「成功」，定时触发的还会照常发「运行完成」。上一轮给排队中的运行加了「任务已删除就跳过」，但工作流的节点运行被明确排除在外（`trigger == "workflow"` 直接放行），所以排在名额后面的节点运行也照跑。
- **改法**（不加任何新限制；只有「任务已删除」才停，暂停的任务照旧）：
  - `workflow.Service` 新增可选 `TaskGone(ctx, taskID)`；由任务启动的运行（`RunInfo.TaskID` 非空）在每个步骤真正开始前问一次（`taskGoneFor`，一旦为真就不再查库）。任务已删除：不再开始任何步骤，已经在跑的步骤跑完、结果保留，其余记为 canceled「task deleted before this node started」，运行以 canceled + `workflow.ErrTaskDeleted`（「workflow stopped: task deleted」）结束。工作流页手动运行（无任务）从不询问。
  - 步骤结果是 failed 且此时任务已删除（典型：排队等名额时被跳过），记为 canceled 而不是失败；步骤自动重试前也查一次，删除后不再重试。
  - `taskStartRefusal`：节点运行（trigger=workflow）排队拿到名额时，任务已删除 → `skipped: task deleted`；任务只是暂停仍放行（与其他手动运行一致）。
  - app 接线 `a.Workflows.TaskGone = a.taskGone`（已有：不存在或 archived 为真，读库出错为假，绝不因数据库忙丢运行）。
  - 结果沿用已有路径：canceled → `workflowRunError` 映射为 `ErrStoppedByUser`，不重试、不计熔断、不发通知。
  - 界面：errinfo 新增 `wf_task_deleted`、`wf_not_started_deleted` 两个码，zh-CN / en 文案（执行页状态与步骤报错按界面语言显示）。无布局改动。
- **前后对比**（两步 a → b 的工作流任务，定时触发，a 运行中删除任务；另测 1 名额下 a 排在别的运行后面时删除）：

| 项 | 改前（HEAD `b2ce7e3`） | 改后 |
|---|---|---|
| 删除后开始的步骤 / 节点运行条数 | 1（b 照跑）/ 2 | 0 / 1（a 跑完） |
| 执行结果 | succeeded | canceled「任务运行中被删除，后面的步骤不再开始。」 |
| 排队中的节点运行 | 拿到名额后完整运行（mock 40 步 × 0.25 s，测试 10 s 超时） | `skipped: task deleted`，0 次开始、0 次重试 |
| 通知 / 熔断计数 / 任务重试 | 1 条 run_finished 事件 / 0 / 0 | 0 / 0 / 0 |
| 每个步骤开始前的额外开销 | — | 仅任务运行：1 次按主键读 tasks，删除后不再读 |

- **测试**：`internal/workflow/task_gone_test.go`（删除后不开新步骤、运行中的保留、失败步骤因删除记 canceled 且不重试、手动运行从不询问）；`internal/app/workflow_task_deleted_test.go` 两个端到端测试（上表两种场景，HEAD 上均失败：运行 succeeded / 排队节点照跑）；`TestTaskStartRefusal` 补 workflow × 删除 / 暂停 / 活跃；`errinfo_test` 补两个新码。`go test ./...`、`go vet`（含 GOOS=windows / darwin）、`scripts/check-i18n.py` 通过。
- **界面**：只多两条报错文案，无布局改动，没有截图。
- **灵感**：Celery `celery/worker/request.py` 的 `Request.revoked()` 与 `celery/app/control.py` 的 `revoke(terminate=False)`：撤销只阻止尚未开始的执行，已经在跑的默认不强杀。工作流的每个步骤对应一次「执行前复查」，已在跑的步骤跑完。只借思路。

**心得**：上一轮把「任务在不在」与「谁触发的」分开判断，但把工作流节点整个豁免了；豁免的本意是「暂停不影响已经开始的工作流」，删除不该被一起豁免。一个工作流运行是许多次运行的序列，「执行前复查」要落在每一步，而不是只在整次开始时。

**后续想法**：
- 删除任务时可直接取消该任务仍在排队的运行（运行页这段时间仍显示「排队中」）。
- 外部触发在触发时拒绝暂停中的任务，但排队期间被暂停的仍会运行，规则可再对齐。
- 设置页电源卡片不随等待集合刷新，仍待做。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」。

## 2026-12-17 06:00 Pacific/Honolulu (HST)：设置 › 通用 › 电源在页面开着时跟随等待集合与电源状态刷新（BUG，界面与实际行为不符）

接多轮遗留的后续想法「设置页电源卡片不随等待集合刷新」。

- **问题**：电源卡片只在打开设置页时读一次 `power.get`。页面开着时接上电源、挂起的运行补跑完（或任务在等待期间成功 / 被删除），卡片仍写着「3 个任务在等电源」并列出它们，胶囊仍是「用电池 · 18%」，要离开再回来才变；用户容易以为补跑没发生而手动再跑一次。
- **改法**（只改显示，不加任何限制）：
  - `powerWire` 首次读到后交给新的 `powerFollow`：用现有的 `livePoll` + `liveFollow` + `revGate`（与任务列表同一套）。`power.deferred` 存在 settings 里，等待集合每次变化都会让 `/api/rev`（`total_changes()`）前进；rev 每分钟也会换一次，顺带刷新电池读数。只有 rev 变了才请求 `power.get`，结果与屏幕上的不同才重画。
  - 选模式的下拉框有焦点、开着对话框 / 菜单、选中了文字时（`liveQuiet`）新数据先压着，空闲时画一次、不再请求。
  - 节奏同首页：有变更流时 2 秒（不发请求），否则使用中每 5 秒、空闲 2 分钟后每 15 秒问一次 `/api/rev`。离开设置页（hash 变化）或卡片被重新渲染替换后停止；首次应答晚于你离开页面时不启动轮询，不抢下一页的 poller。
  - 跟随请求直接走 `apiRaw`（带 CSRF 头的 POST），并写回 SWR 缓存，下次打开设置页不会先显示旧数据再整页重画。
- **前后对比**（Linux，demo 数据，1024×655，Playwright 模拟 `power.get` 从「3 个任务在等电源 / 用电池 · 18%」变为「无等待 / 接电源 · 19%」）：

| 项 | 改前 | 改后 |
|---|---|---|
| 页面开着时卡片更新 | 永不（直到离开再回来） | 0.8 s（demo 有运行在写库，rev 实时前进；无写入时最迟到下一分钟） |
| rev 未变时的 `power.get` 请求 | 0 | 0 |
| 数据相同时的重画 | — | 0 |

- **测试**：`internal/webui/power_follow_test.go` `TestPowerCardFollows`（node 下跑真实 `livePoll` / `revGate` / `liveFollow` / `liveQuiet` / `powerFollow` / `powerWire` + 假定时器：rev 不变不请求、数据相同不重画、rev 变化 2 秒内重画、写回缓存、下拉框有焦点时压住并在失焦后只画一次、无变更流时 5 s / 15 s 节奏、离开页面与卡片被替换后停止、迟到的首次应答不抢 poller）；`internal/app/powersave_rev_test.go` `TestPowerWaitingMovesRev`（挂起、成功后丢弃、接电释放都让 `total_changes()` 前进，重复挂起 / 丢弃不在等的任务不写库）。`go test ./...`、`go test -race`（新测试 ×3）、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l`、`scripts/check-i18n.py` 通过。
- **截图**：`/workspace/tidebot-shots/2026-12-17-0600-power-follow-{before,after}-{zh-CN,en,zh-CN-tide,zh-CN-midnight}.png`（同一页面不刷新，前后两张；无横向滚动、无脚本错误；午夜主题按上轮心得显式设 `mode=dark`，时区设为 Asia/Shanghai）。
- **灵感**：沿用本项目 `liveFollow`（当初借鉴 uptime-kuma `src/mixins/socket.js` 的原地更新）；无新借鉴。

**心得**：「状态存在 settings 里」这件事顺带让 `/api/rev` 成了它的变更信号；给某个卡片补实时刷新时，先确认它的数据变化会不会写库，会的话只需接上现有的 rev 闸门，不需要新的推送通道。测试里的假 DOM 要同时维护父指针，否则「卡片已被替换」测不出来。

**后续想法**：
- 免打扰卡片的「现在在免打扰时段内」胶囊同样只在打开时计算，可用同一个 `powerFollow` 模式跟随（rev 每分钟会换）。
- 设置页其他卡片（数据占用、网络、更新状态）是否也需要跟随，可按「用户会盯着看等它变」的标准逐个判断，不要全量轮询。
- 删除任务时可直接取消该任务仍在排队的运行（上轮遗留）。

## 2026-12-17 09:53 Pacific/Honolulu (HST)：删除任务时，它还在排队等名额的运行立即结束为「排队期间任务已删除」，不再一直显示「排队中」（BUG，界面与实际行为不符）

接连续三轮遗留的后续想法「删除任务时可直接取消该任务仍在排队的运行」。

- **问题**：名额满时，任务的定时运行 / 立即运行 / Webhook 等排在后面；用户删除任务后，这些运行在运行页、任务页仍显示「排队中 · #2」，并继续占着队列位置（其他任务的运行仍显示前面有 N 个），直到前面那次长运行结束、轮到它时才由 `taskStartRefusal` 跳过。前面是一小时的运行，就要「排队中」一小时；用户容易以为删除没生效，或去逐个点停止（停止会记成「已被用户停止」，与真实原因不符）。
- **改法**（不加任何限制；只动「已删除」）：
  - `runner.Runner.Withdraw(runID, why)`：只对本进程里**仍在等名额**的运行生效：在 `slots` 锁内把它移出队列（`slots.withdraw`，已被交到名额的不动），再以 `withdrawnError` 取消它的上下文；`finishUnstarted` 识别这个原因后走 `finishSkipped`，记为 `skipped: <why>`，与轮到时被 BeforeStart 拒绝完全相同（从未开始、无费用）。正在运行的、已结束的、别的进程的运行返回 false，正在运行的仍只能由 `Cancel`（用户停止）结束。
  - `App.withdrawQueuedRuns`（`task_deleted_holds.go`）：`taskDeleted`（所有删除路径都经 `tasksvc.OnDeleted`）里用参数化 SQL 查该任务 `status='queued'` 的运行，逐个 `Withdraw(id, errTaskDeleted)`。结果沿用上上轮的 `skipped: task deleted` →「未启动：排队期间任务已删除…」文案；`errTaskDeleted` 是 `errTaskInactive`：不重试、不计熔断、不发通知；工作流节点运行被撤出后照旧让该次工作流运行以已取消结束。
  - 正在进行的运行照旧跑完（与删除确认框一致）；别的进程排队的运行仍在轮到时跳过。
- **前后对比**（1 个名额、前面一次约 100 秒的运行，被删任务排着 1 次定时 + 1 次立即运行，另一任务排在最后）：

| | 改前 | 改后 |
|---|---|---|
| 被删任务的 2 次运行 | 「排队中」直到前面那次结束（测试里 15 秒后仍未结束，实际约 100 秒） | 删除后 0.7 ms 即为「已跳过 · 排队期间任务已删除」 |
| 另一任务运行的队列位置 | 仍是 #3 | 立即变为 #1 |
| 定时那次的 `runWithPolicy` | 一直挂着等名额 | 立即返回，0 次重试 |
| 运行次数 / 花费 / 通知 / 熔断 | 0 / 0 / 0 / 0 | 不变：0 / 0 / 0 / 0 |

- **测试**：`internal/app/queued_withdraw_test.go` `TestDeleteTaskWithdrawsQueuedRuns`（上述场景：两次都是 `skipped: task deleted` 且未开始、正在跑的那次仍在跑且 `Withdraw` 拒绝它、再撤一次无副作用、另一任务排到 #1、熔断 0、无通知、事后无重试运行）；在 HEAD 上失败（15 秒内 `runWithPolicy` 不返回）。`internal/runner/queue_test.go` `TestSlotsWithdraw`（撤出后后面的上移、释放的名额交给下一个而不是被撤的）、`TestWithdrawNotWaiting`。`go test ./...`、相关 `-race`、`go vet`（含 GOOS=windows/darwin）、`gofmt -l` 通过。
- **界面**：无新界面；运行页沿用已有的「排队期间任务已删除」文案，没有截图。
- **灵感**：sidekiq/sidekiq `lib/sidekiq/api.rb` 的 `JobRecord#delete`（对还在队列里的任务直接 `LREM` 移出队列，而不是留给 worker 取到再丢）。只借思路。

**心得**：「轮到时再检查」保证了不花钱，但界面会在很长时间里说谎；对等待中的东西，指向的对象没了就当场把它从等待结构里拿掉，检查仍保留作兜底（别的进程、竞态）。撤出要在队列锁内判定「还没被交到名额」，否则可能撤掉一个刚拿到名额的运行。

**后续想法**：
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用同一个 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）。
- 外部触发在触发时拒绝暂停中的任务，但排队期间被暂停的仍会运行，规则可再对齐（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-17 14:04 Pacific/Honolulu (HST)：工作流任务的定时运行在电池供电时也按省电设置暂缓，接电后补跑一次（BUG，资源浪费 / 规则不一致）

- **问题**：省电（设置 › 通用 › 电源）只在运行器拿到名额时检查，且只看触发类型为 cron / retry 的运行。工作流任务的一次运行是一条 `workflow_runs`，各节点运行的触发类型是 `workflow`，所以检查从不生效：低电量（15 %）下普通优先级的工作流任务定时运行照样启动，两个节点完整运行并花费；任务也没有记入 `power.deferred`，接电后不会补跑，设置页「N 个任务在等电源」也不列它。实测改前低电量下 4 次 cron + 1 次 retry 共启动 5 次工作流运行。
- **改法**（不加任何限制；手动运行、按钮、Webhook、紧急任务、省电关闭照旧）：`runTaskWorkflow` 启动工作流前，对 cron / retry 触发调用新增的 `powerWorkflowHold`，规则与 `powerStartCheck` 完全相同（模式、优先级、电量读数），需暂缓时经同一个 `holdRunForPower` 记入等待集合并返回 `errPowerSaving`：不重试、不计熔断、不发通知；接电后由现有补跑按任务的补跑策略运行一次（`taskSucceededSince` 本就统计 `workflow_runs`，期间手动运行成功则不再补跑）。
- **前后对比**：低电量下普通优先级工作流任务 4 次 cron + 1 次 retry：改前 5 次工作流运行（10 个节点运行）、等待 0；改后 0 次工作流运行、0 个节点运行、等待 1。手动运行与紧急任务仍各运行 1 次；手动成功后等待归 0；再次暂缓后接电补跑恰好 1 次。
- **测试**：`internal/app/workflow_powersave_test.go` `TestPowerSavingHoldsScheduledWorkflowRuns`（上述场景，在 HEAD 上失败：5 次）、`TestPowerSavingOffRunsScheduledWorkflow`（省电关闭时照常运行）。`go build ./...`、`go test ./...`、`go test -race ./internal/app`（省电 / 工作流 / 删除相关 ×2）、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l` 通过。
- **界面**：无改动；暂缓后沿用已有的「接电后补跑」标记与电源卡片列表。
- **灵感**：无新借鉴；沿用本项目省电实现（当初借鉴 Duplicati 的 disable-on-battery）。

**心得**：在运行器里按触发类型做的统一检查，会漏掉不经过该触发类型的入口；工作流任务的节点运行是「代跑」，触发类型变成了 workflow。给某类运行加规则时，要顺着任务类型把工作流任务也走一遍。

**后续想法**：
- 被省电暂缓的工作流任务没有留下「已跳过」的运行记录（技能任务会有一条 skipped 的运行），历史里看不出这一时段；可考虑记一条 skipped 的工作流运行。
- 工作流在节点排队期间电量变低时不会再检查（检查在工作流开始时做一次），与技能任务拿到名额时检查略有差别。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-17 17:56 Pacific/Honolulu (HST)：排队期间暂停任务，排在后面的 Webhook / 文件变化 / 插件触发到点不再照跑（BUG，规则不一致 / 资源浪费）

接前几轮遗留的后续想法「外部触发在触发时拒绝暂停中的任务，但排队期间被暂停的仍会运行，规则可再对齐」。

- **问题**：外部事件触发（`fireTask`：Webhook、文件变化、插件触发 email / im / rss / web_monitor / poll、插件 `RunsStart`）在触发时会拒绝暂停中的任务（「task is not active」）。但名额满时这类运行会排队；触发时任务还是启用的，排队期间用户暂停了任务，轮到它时 `taskStartRefusal` 对暂停只拦 cron / retry，于是照样完整运行一次并花钱——同一个已暂停的任务，事件早到一步就被拒，晚到一步（排了队）反而运行。
- **改法**（不加任何限制；只对齐已有规则）：`app.go` 新增 `externalTrigger(trigger)`（webhook、file_change、email、im、rss、web_monitor、poll、plugin），`taskStartRefusal` 在任务不是 active 时，对 cron / retry 之外的这些触发也返回 `errTaskInactive`（`skipped: task paused`：不重试、不计熔断、不发通知）。检查仍在拿到名额时做：暂停后又恢复的任务照常运行；「立即运行」、按钮、试运行在暂停任务上照旧允许；已删除的任务规则不变。
- **界面文案**：`rd.err_skip_paused` 原来写「这次定时运行已跳过」/「this scheduled run was skipped」，现在外部触发也会用到，改为「这次运行已跳过」/「this run was skipped」（zh-CN / en）。无布局改动。
- **前后对比**（1 个名额，任务的定时运行与一次 Webhook 触发排在一次长运行后面，期间暂停任务，之后再「立即运行」）：

| 项 | 改前（HEAD `bc25765`） | 改后 |
|---|---|---|
| 排队中的 Webhook 触发 | succeeded，完整运行并花费 | skipped「skipped: task paused」，未开始 |
| 排队中的定时运行 | skipped | 不变 |
| 暂停任务上的「立即运行」 | succeeded | 不变：succeeded |
| 暂停后、轮到前恢复的文件变化触发 | succeeded | 不变：succeeded |

- **测试**：`internal/app/queued_paused_trigger_test.go` `TestQueuedExternalTriggerOfPausedTaskSkipped`（上表前三行、熔断 0；在 HEAD 上失败：Webhook 运行 succeeded）、`TestQueuedExternalTriggerRunsWhenResumed`（恢复后照跑）；`TestTaskStartRefusal` 改为暂停 × webhook / file_change / plugin 拒绝、按钮与启用任务的 webhook 放行。`go build ./...`、`go test ./...`、`go test -race ./internal/app`（排队 / 暂停 / 删除 / 触发相关）、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过。
- **界面**：只有一条已有文案的措辞调整，没有截图。
- **灵感**：无。

**心得**：同一个规则在「入口」和「轮到时」两处判断时，入口拒绝的来源要逐个列出来对一遍；上一轮按「删除」统一了所有来源，却把「暂停」留给了按触发类型区分的旧分支，外部触发正好落在缝里。

**后续想法**：
- 工作流任务由外部触发启动时不经过运行器的 `BeforeStart`，排队等名额的是它的节点运行（trigger=workflow）；暂停期间的外部触发工作流是否同样照跑，待查。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况：撤出后恢复应重新排队或只在轮到时判断）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
## 2026-12-17 22:05 Pacific/Honolulu (HST)：排队期间暂停工作流任务，尚未开始的定时 / Webhook / 文件变化 / 插件工作流运行不再照跑（BUG，规则不一致 / 资源浪费）

接上一轮遗留的后续想法「工作流任务由外部触发启动时不经过运行器的 BeforeStart，排队等名额的是它的节点运行（trigger=workflow）；暂停期间的外部触发工作流是否同样照跑，待查」。

- **问题**：工作流任务的定时（cron / retry）或外部触发（Webhook、文件变化、插件触发）在名额满时会先创建 `workflow_runs` 并把入口节点送入运行器排队，节点运行的触发类型是 `workflow`。`taskStartRefusal` 为不中断已在跑的工作流而对 `trigger == "workflow"` 直接放行，导致即使整个工作流还没开始跑任何一步、用户在排队期间暂停了任务，轮到入口节点时仍会完整启动整个工作流（所有步骤照跑并花费），与单技能任务「排队期间暂停则跳过」的规则不一致。
- **改法**（不加任何限制；手动运行 / 按钮 / 试运行、已开始执行的工作流、以及暂停后轮到前恢复的工作流均照旧）：
  - `workflow.StartOptions` / `workflow.RunInfo` 记录任务运行的原始触发来源 `Trigger`，并新增 `workflow.ErrTaskPaused`（`workflow stopped: task paused`）。
  - `wfRun` 记录该工作流运行是否已有至少一个技能节点真正进入执行（在 `RunPromptEx` 的 `AtStart` 中标记，覆盖不排队直跑与排队后拿到名额两种路径）；`BeforeStart` 新增 `workflowNodePauseRefusal`：仅当该工作流尚未有任何节点开始且原始触发属于定时 / 外部触发（`pauseRefusesTrigger`）时复查任务状态，已暂停则返回 `errTaskInactive`（入口节点子运行记为 `skipped: task paused`）。
  - `runTaskWorkflow` 启动前也复查一次 `taskStartRefusal`（挡住空槽位下触发与暂停竞态）；`executeWorkflowNode` 将非删除的 `errTaskInactive` 转为 `workflow.ErrTaskPaused`；`workflow/engine.go` 收到 `ErrTaskPaused` 时不再重试节点、立即取消同级入口节点与后续待执行节点（`task paused before this node started`），整次工作流以 `canceled` 结束；`workflowRunError` 将其解包为 `errTaskInactive`，做到 0 重试、0 熔断、0 通知。
  - `errinfo.go` 与中英文 i18n 补 `wf_task_paused` / `wf_not_started_paused` 两条错误说明（无界面布局改动）。
- **前后对比**（1 个名额，工作流任务的 1 次定时 + 1 次 Webhook 触发排在长运行后面，期间暂停任务；另测已开始执行后暂停、暂停后恢复与暂停任务上「立即运行」）：

| 场景 | 改前（HEAD `715da90`） | 改后 |
|---|---|---|
| 排队中的定时 / Webhook 工作流触发 | 入口节点放行，后续步骤全部运行并花费 | 入口节点 `skipped: task paused`（未开始），后续步骤 `canceled`，工作流 `canceled`，0 重试 / 0 熔断 / 0 通知 |
| 暂停任务上的「立即运行」工作流 | succeeded | 不变：succeeded |
| 排队期间暂停后又在轮到前恢复 | succeeded | 不变：succeeded |
| 第一步已在跑时暂停任务 | 后续步骤继续跑完，succeeded | 不变：后续步骤继续跑完，succeeded |

- **测试**：`internal/workflow/task_gone_test.go` 新增 `TestTaskPausedBeforeStartCancelsRun`（入口节点不重试、并行同级入口节点立即取消、下游节点标记未开始）；`internal/app/workflow_task_paused_test.go` 新增 `TestPausedWorkflowTaskQueuedTriggerSkipped`、`TestPausedWorkflowTaskResumedWhileQueuedRuns`、`TestPausedWorkflowTaskMidRunFinishes`；`internal/webui/errinfo_test.go` 补两条新码。`go build ./...`、`go test ./...`、`go test -race`（workflow / app 相关）、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全通过。
- **界面**：只新增两条工作流报错文案，无布局改动，无需截图。
- **灵感**：无。

**心得**：把「已在跑的工作流不被暂停打断」做成无条件放行 `trigger == "workflow"`，会把「还没开始跑、只是入口节点在排队」也一并豁免。用 `AtStart`（而非只用 `BeforeStart`）标记工作流是否已真正开始，能同时正确处理直跑和排队两种路径。

**后续想法**：
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
## 2026-12-18 02:10 Pacific/Honolulu (HST)：修复 main 上 race CI 25 分钟超时与 TestPromisedRunsHome 整点边界失败（CI 稳定性 / 性能）

巡检 `main` 最近一次 CI（run `50255471540`）发现 `matrix / race` 同时出现两处失败：`internal/app` 跑满 25 分钟触发 `panic: test timed out after 25m0s`，以及 `internal/webui` 的 `TestPromisedRunsHome` 在 UTC `:30` 失败。

- **问题 1（`TestPromisedRunsHome` 整点边界必挂）**：测试把免打扰结束时间设为 `now + 150m`，`QuietAt` 按半开区间 `[start, end)`（`at.Before(end)`）判定；每小时 `:30` 运行时 `end` 恰好落在整点 `:00`，该整点的 `0 * * * *` 时段不在免打扰内（是正常待跑时段），但测试断言 `!at.After(end)` 把 `at == end` 误判为「仍在免打扰窗口内」。
- **问题 2（`matrix / race` 在 `internal/app` 25 分钟超时、`internal/webui` 近 10 分钟）**：CPU profile 显示 `go test -race` 自动开启 `-d=checkptr`，使纯 Go 的 `modernc.org/sqlite` 每次从零执行 59 个 SQL 迁移耗时约 1.5–1.8s；`internal/app` 有 476 处 `newTestApp`、`internal/webui` 有 215 处 `testServer`/`login`（外加每次 `SetPassword` + `POST /api/login` 各跑一遍 64 MiB argon2id，合计约 2.1s/测试），导致顺序测试时间逼近并突破 25 分钟上限。同时 `db.Migrate` 每次打开数据库都会循环查 59 次 `schema_migrations`，`EnsurePhase1Columns` / `EnsurePhase1bColumns` 也会重复发出 5 条必然报 duplicate column 的 `ALTER TABLE`。
- **改法**：
  - `internal/webui/promised_runs_test.go`：断言改为 `at.Before(end)`，并新增显式整点边界检查（`exactEnd := now.Truncate(time.Hour).Add(2 * time.Hour)`），确保无论几点跑都会验证 `at == end` 正常放出、严格早于 `end` 的时段折叠。
  - `internal/db/db.go` 与 `internal/db/columns.go`：`Migrate` 改为单条 `SELECT version FROM schema_migrations` 一次读入 map（1 次查询替代 59 次）；`EnsurePhase1Columns` / `EnsurePhase1bColumns` 先通过 `PRAGMA table_info` 跳过已有列，不再在每次启动时重复执行 5 条失败的 `ALTER TABLE`。
  - `internal/app/testutil_test.go` 与 `internal/webui/server_test.go` / `ux3_test.go`：通过 `sync.Once` 在测试进程启动时构建一次已完成迁移的 SQLite 模板字节切片（`PRAGMA wal_checkpoint(TRUNCATE)` + `journal_mode=DELETE` 后读入内存并立即清理临时目录），每个测试仍将模板写入各自 `t.TempDir()` 的独立数据库文件并照常走 `db.Open`；`webui` 的 `login(t)` 辅助函数改用已有的 `CreateLocalSession` 发会话，免去非认证测试重复跑 64 MiB argon2id（登录/密码/会话测试仍走 `/api/login` 真实验证）。
- **前后实测对比（`-race -count=1`）**：

| 指标 | 改前 | 改后 |
|---|---|---|
| 5 个代表性 `internal/app` 测试（`-race`） | 12.05s（单测 ~1.7–4.3s） | 5.94s（含首次建模板 1.69s；后续单测 0.09–0.58s） |
| 5 个代表性 `internal/webui` 测试（`-race`） | 11.94s（单测 ~2.1–2.2s） | 4.43s（含首次建模板 2.78s；后续单测 0.07–0.25s） |
| 完整 `internal/app`（629 个测试，`-race`） | CI 25m0s 超时失败（>1500s） | **213.5s（3m33s）全部通过（>7× 提速）** |
| 完整 `internal/webui`（`-race`） | CI 586.9s（9m47s）且边界失败 | **85.7s（1m26s）全部通过（6.8× 提速）** |

- **测试**：`internal/db/db_test.go` 加强 `TestMigrateIdempotent`（校验迁移条数及 `runs` / `users` 扩展列齐全）；`internal/webui/promised_runs_test.go` 新增整点边界回归断言。完整运行 `go test -race -count=1 ./internal/db ./internal/webui`、`go test -race -count=1 ./internal/app`、`go test -count=1 ./...`、`go build ./...`、`go vet ./...`（含 `GOOS=windows` / `GOOS=darwin`）、`gofmt -l`、`scripts/build-webui.py --check`、`scripts/check-i18n.py`，全部通过。
- **界面**：无改动，无需截图。
- **灵感**：无。

**心得**：`go test -race` 附带的 `-d=checkptr` 会把纯 Go SQLite（`modernc.org/sqlite`）的大量 DDL 指针运算放大一个数量级；把空库迁移模板缓存到内存字节切片、每次测试复制到独立临时目录，在不牺牲测试隔离性的前提下直接把整个 race CI 从超时边缘拉回 4 分钟内。

**后续想法**：
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
## 2026-12-18 06:05 Pacific/Honolulu (HST)：工作流任务的定时运行排队期间拔掉电源，轮到时也按省电设置暂缓（BUG，规则不一致 / 资源浪费）

接前几轮遗留的后续想法「工作流在节点排队期间电量变低时不会再检查（检查在工作流开始时做一次），与技能任务拿到名额时检查略有差别」。

- **问题**：工作流任务的省电检查 `powerWorkflowHold` 只在 `runTaskWorkflow` 启动工作流之前做一次。名额满时入口节点会以 trigger=`workflow` 排队，节点运行拿到名额时运行器的 `powerStartCheck` 只看 cron / retry，直接放行。于是插着电时排进队列、排队期间拔掉电源（电量低）的定时工作流，轮到时仍完整运行两个节点并花费，也不记入「等电源」，与单技能任务「拿到名额时检查」的规则不一致。
- **改法**（不加任何限制；手动运行、紧急任务、省电关闭、已有节点开始运行的工作流照旧）：
  - `app.go` 的 `StartCheck`（每个运行拿到名额时都会执行，排队与否都一样）在磁盘与单技能省电检查之后，对工作流节点调用新增的 `workflowNodePowerHold`（`powersave.go`）：仅当原始触发为 cron / retry 且该工作流运行尚无节点开始（`wfRun.isStarted()`）时，复用 `powerWorkflowHold` 的同一套模式 / 优先级 / 电量规则，需暂缓则记入等待集合并返回 `errPowerSaving`。
  - `executeWorkflowNode` 把 `errPowerSaving` 转为新增的 `workflow.ErrPowerSaving`（`workflow stopped: power saving`）；`workflow/engine.go` 收到后不重试该节点，取消同级与后续待执行节点（`held back to save battery before this node started`），整次工作流以 `canceled` 结束；`workflowRunError` 将其解包为 `errPowerSaving`，做到 0 重试、0 熔断、0 通知，接电后由已有的补跑逻辑补跑一次。
  - `errinfo.go` 与中英文 i18n 补 `wf_task_power` / `wf_not_started_power` 两条错误说明（无界面布局改动）。
- **前后对比**（1 个名额，插电时工作流任务的定时运行排在长的手动运行后面，排队期间改为电池 15 %，过了 15 秒电量读数缓存后停掉长运行）：

| 场景 | 改前（HEAD `ff1b76c`） | 改后 |
|---|---|---|
| 排队的定时工作流，轮到时电池 15 % | 入口节点 started 并运行，第二个节点接着运行，工作流 running，等待 0 | 入口节点 `skipped: power saving: low 15`（未开始），后续节点 `canceled`，工作流 `canceled`「workflow stopped: power saving」，等待 1，0 重试 / 0 熔断 / 0 通知 |
| 接电后 | — | 恰好补跑 1 次并成功 |
| 排队的定时工作流，轮到时仍插电 | succeeded | 不变：succeeded |
| 排队的手动工作流，轮到时电池 10 % | succeeded | 不变：succeeded |
| 已开始运行的定时工作流中途拔电 | 后续节点跑完 | 不变：succeeded |

- **测试**：`internal/app/workflow_powersave_queued_test.go` 新增 `TestPowerSavingHoldsQueuedScheduledWorkflow`（上表第一、二行；在 HEAD 上失败：入口节点 started 并运行）、`TestQueuedWorkflowRunsOnMainsOrByHand`、`TestPowerSavingLetsStartedWorkflowFinish`；`internal/workflow/task_gone_test.go` 新增 `TestPowerHeldBeforeStartCancelsRun`；`errinfo_test.go` 补两条映射。`go build ./...`、`go test -count=1 ./...`、`go test -race -count=1 ./internal/app ./internal/workflow ./internal/webui`、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过。
- **界面**：只新增两条工作流报错文案，无布局改动，无需截图。
- **灵感**：无。

**心得**：电量读数有 15 秒缓存，复现「排队期间拔电」时要等缓存过期，否则检查读到的仍是插电状态，会误以为没有问题。

**后续想法**：
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录；本轮排队后暂缓会留下一条 canceled 的工作流运行，两处展示不一致，可统一。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
## 2026-12-19 04:03 Pacific/Honolulu (HST)：磁盘剩余空间低于下限时，工作流任务不再误判失败、发失败通知并触发熔断暂停（BUG，规则不一致 / 可靠性）

- **问题**：单技能任务在磁盘剩余空间低于 `disk.min_free_mb`（默认 500 MB）时，`diskStartCheck` 返回 `errDiskFull`，运行记为 `skipped`，不重试、不发 `run_failed` 通知、不计熔断，清理空间后下次照常运行。但工作流任务的节点命中 `errDiskFull` 时，`executeWorkflowNode` 未转成工作流哨兵错误，引擎把节点与整次工作流判为 `failed`（`node a: skipped: disk full: …`），`notifyTaskWorkflow` 发出 `run_failed`，`workflowRunError` 未解包为 `errDiskFull`，`runWithPolicy` 记入连续失败——定时触发 3 次即触发熔断暂停任务，即使之后清理出磁盘空间，任务也仍处于暂停状态不会恢复；执行页也直接暴露英文原始错误。
- **改法**（不加任何限制；磁盘检查关闭或无法测量磁盘时照旧放行）：
  - `internal/workflow/types.go` 新增 `ErrDiskFull`（`workflow stopped: disk full`）；`internal/workflow/engine.go` 收到 `ErrDiskFull` 时不重试节点、立即取消同级与下游待执行节点（`disk full before this node started`），整次工作流以 `canceled` 结束（若第一步已完成、第二步才遇到磁盘满，保留第一步结果并跳过第二步）。
  - `internal/app/workflow_run.go` 在 `executeWorkflowNode` 中将 `errDiskFull` 转为 `workflow.ErrDiskFull`，并在 `workflowRunError` 中将其解包为 `errDiskFull`；`notifyTaskWorkflow` 见 `canceled` 不发 `run_failed`（仍由 `diskStartCheck` 触发已节流的 `disk_low` 提醒），`runWithPolicy` 命中 `errDiskFull` 做到 0 重试、0 熔断，清理空间后下次照常成功。
  - `internal/webui/errinfo.go` 与中英文 i18n 补 `wf_task_disk` / `wf_not_started_disk` 两条本地化说明（无界面布局改动）。
- **前后对比**（两步工作流定时任务，磁盘剩余 300 MB < 500 MB 默认下限，连续触发 4 次；另测第一步成功后磁盘降至 300 MB）：

| 场景 | 改前（HEAD `564e83e`） | 改后 |
|---|---|---|
| 磁盘不足时连续 4 次定时触发 | 前 3 次 `failed`，发 3 条 `run_failed` + 1 条 `breaker_tripped`，第 3 次后任务被熔断暂停，第 4 次与清理空间后均不再跑 | 4 次均为 `canceled`「workflow stopped: disk full」，节点 `skipped`，1 条 `disk_low`、0 `run_failed`、0 熔断、任务保持 `active`，清理空间后立即成功 |
| 第一步成功后磁盘降至 300 MB | 第一步 `succeeded`、第二步 `failed`，工作流 `failed`，发 `run_failed`，`ConsecutiveFailures = 1` | 第一步 `succeeded`、第二步 `canceled`（子运行 `skipped`），工作流 `canceled`，0 `run_failed`、0 熔断 |

- **测试**：`internal/app/workflow_diskfloor_test.go` 新增 `TestDiskFloorSkipsWorkflowTask`、`TestDiskFloorStopsWorkflowMidRun`（两者在 HEAD 上均失败复现）；`internal/workflow/task_gone_test.go` 新增 `TestDiskFullCancelsRunWithoutRetry`；`internal/webui/errinfo_test.go` 补两条新码。`go build ./...`、`go test -count=1 ./...`、`go test -race -count=1`（workflow / webui errinfo / app disk+workflow）、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全通过。
- **界面**：只新增两条工作流报错文案，无布局改动，无需截图。
- **灵感**：无。

**心得**：`runWithPolicy` 豁免的 6 类非任务自身故障（`ErrShuttingDown` / `ErrStoppedByUser` / `errTaskInactive` / `errPowerSaving` / `errDiskFull` / `errBudgetHeld`）里，工作流必须逐一通过哨兵穿透 `executeWorkflowNode → engine → workflowRunError`，漏掉任何一条都会退化成 `failed` 并触发熔断暂停。

**后续想法**：
- 同一套穿透链中，`errBudgetHeld`（日预算被正在跑的其它任务暂占，单技能任务不计熔断、不发 `run_failed`）在工作流任务上也尚未透传，可按同样模式补齐。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-19 08:10 Pacific/Honolulu (HST)：今日剩余预算被正在进行的运行预留时，工作流任务不再误判失败、发失败通知并触发熔断暂停（BUG，规则不一致 / 可靠性）

接上一轮遗留的后续想法「同一套穿透链中，`errBudgetHeld` 在工作流任务上也尚未透传」。

- **问题**：设置了可选的全局每日预算后，正在进行的运行会预留剩余额度；此时另一个单技能任务开始时 `holdRunBudget` 返回 `errBudgetHeld`，运行记为 `skipped`，不重试、不发 `run_failed`、不计熔断、不暂停任务，预留的运行结束后照常运行。但工作流任务的节点命中 `errBudgetHeld` 时，`executeWorkflowNode` 未转成工作流哨兵错误，引擎把节点与整次工作流判为 `failed`（`node a: skipped: budget blocked: … cap held by 1 running …`），发出 `run_failed`，连续 3 次即熔断暂停任务；第一步完成后第二步才遇到预留时，工作流同样 `failed` 并发 `run_failed`。
- **改法**（不加任何限制；预算真正用完的拒绝、订阅类不计费的运行照旧）：
  - `internal/workflow/types.go` 新增 `ErrBudgetHeld`（`workflow stopped: budget held`）；`internal/workflow/engine.go` 收到后不重试节点，取消同级与下游待执行节点（`budget held before this node started`），整次工作流以 `canceled` 结束（中途遇到时保留已完成步骤的结果）。
  - `internal/app/workflow_run.go` 在 `executeWorkflowNode` 中将 `errBudgetHeld` 转为 `workflow.ErrBudgetHeld`，并在 `workflowRunError` 中解包为 `errBudgetHeld`，`runWithPolicy` 因此 0 重试、0 熔断；`canceled` 的工作流不发 `run_failed`。
  - `internal/webui/errinfo.go` 与中英文 i18n 补 `wf_task_budget` / `wf_not_started_budget` 两条说明（无布局改动）。
- **前后对比**（全局每日预算 $0.055，另一任务的长运行预留全部余额；deepseek 按量计费）：

| 场景 | 改前（HEAD `f6a79d8`） | 改后 |
|---|---|---|
| 预算被预留时连续 4 次定时触发工作流任务 | 工作流 `failed`，发 `run_failed`，第 3 次后熔断暂停（复现运行中任务 paused、连续失败 3） | 4 次均 `canceled`「workflow stopped: budget held」，节点 `skipped`，0 `run_failed`、0 熔断、任务 `active` |
| 预留的长运行结束后 | 任务已暂停，不再运行 | 下一次工作流成功 |
| 第一步成功后预算被预留，第二步开始 | 第一步 `succeeded`、第二步 `failed`，工作流 `failed`，`run_failed` 1 条，连续失败 1 | 第一步 `succeeded`、第二步 `canceled`（子运行 `skipped`），工作流 `canceled`，0 `run_failed`、0 熔断 |

- **测试**：`internal/app/workflow_budgetheld_test.go` 新增 `TestBudgetHeldSkipsWorkflowTask`、`TestBudgetHeldStopsWorkflowMidRun`（在 HEAD 上均失败复现）；`internal/workflow/task_gone_test.go` 新增 `TestBudgetHeldCancelsRunWithoutRetry`；`internal/webui/errinfo_test.go` 补两条新码。`go build ./...`、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1`（workflow、webui、app 相关）、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过。
- **界面**：只新增两条工作流报错文案，无布局改动，无需截图。
- **灵感**：无。

**心得**：复现预算相关问题时，先确认任务实际使用的服务商是按量计费的：测试默认服务商 `kimi-coding` 是订阅制，不预留金额，工作流节点照常成功，看起来像没有 bug。

**后续想法**：
- `runWithPolicy` 还会把 `errAccountingPending`（上一次运行的花费尚未写入账本）当作临时状况等待，工作流任务的节点遇到它时是否同样被判为失败，值得按同一穿透链检查。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-18 18:16 Pacific/Honolulu (HST)：上一笔花费尚未写入账本时，工作流任务不再误判失败、发失败通知并计入熔断（BUG，规则不一致 / 可靠性）

接上一轮遗留的后续想法「`runWithPolicy` 还会把 `errAccountingPending` 当作临时状况等待，工作流任务的节点遇到它时是否同样被判为失败」。

- **问题**：运行结束时花费写账本失败，会在后台重试；写入前 `admitRun` 对所有新运行回 `errAccountingPending`（`accounting unavailable: …`）。单技能定时任务遇到它会等待，写入完成后照常运行，不记失败。但工作流任务的节点在开始前被拒（此时还没有子运行记录）时，`executeWorkflowNode` 原样返回该错误，引擎把节点与整次工作流判为 `failed`（`node a: accounting unavailable: …`），发出 `run_failed`，计入熔断（连续 3 次即暂停）；第一步完成后第二步遇到时同样 `failed` 并发 `run_failed`。定时触发也不会等待，账本写完后这次触发就丢了。
- **改法**（不加任何限制；手动运行照旧由调用方收到结果）：
  - `internal/workflow/types.go` 新增 `ErrAccountingPending`（`workflow stopped: accounting pending`）；`internal/workflow/engine.go` 收到后不重试节点，取消同级与下游待执行节点（`accounting pending before this node started`），整次工作流以 `canceled` 结束（中途遇到时保留已完成步骤的结果）。
  - `internal/app/workflow_run.go` 在 `executeWorkflowNode` 中将 `errAccountingPending` 转为 `workflow.ErrAccountingPending`；`waitTaskWorkflow` 对因此 `canceled` 的工作流判断是否有节点真正开始过（子运行 `started_at` 非空）：没有任何节点开始时解包为 `errAccountingPending`，`runWithPolicy` 像单技能任务一样等待账本写入后再运行一次（等待期间的后续触发照旧被吸收为一次）；已有节点开始过则解包为新的 `errAccountingStopped`，`runWithPolicy` 不重跑（已完成的步骤可能已有外部动作）、不重试、不计熔断。`canceled` 的工作流不发 `run_failed`。
  - `internal/webui/errinfo.go` 与中英文 i18n 补 `wf_task_accounting` / `wf_not_started_accounting` 两条说明（无布局改动）。
- **前后对比**（测试中直接置 `accountingFailure`，模拟账本写入待重试）：

| 场景 | 改前（HEAD `5454ddf`） | 改后 |
|---|---|---|
| 账本待写入时定时触发工作流任务 | 工作流 `failed`「node a: accounting unavailable …」，`run_failed` 1 条，连续失败 1，触发结束、不等待 | 工作流 `canceled`「workflow stopped: accounting pending」，任务显示等待；账本写完后运行一次并成功，0 `run_failed`、0 熔断 |
| 账本待写入时 5 次定时触发 | 3 次工作流 `failed` | 只有 1 次等待记录，写完后恰好成功 1 次 |
| 第一步成功后账本待写入，第二步开始 | 第一步 `succeeded`、第二步 `failed`，工作流 `failed`，`run_failed` 1 条，连续失败 1 | 第一步 `succeeded`、第二步 `canceled`，工作流 `canceled`，不重跑第一步，0 `run_failed`、0 熔断 |

- **同类检查**：节点开始前可能返回的临时拒绝还有 `errTaskInactive` / `errTaskDeleted` / `errPowerSaving` / `errDiskFull` / `errBudgetHeld`，均已透传；`guard.ErrDirBusy` 在工作流准入（`admitWorkflow`）时返回，`StartWith` 回滚、不留工作流记录，错误经 `workflow: %w` 保留，`runWithPolicy` 能识别并等待。未发现其他遗漏。
- **测试**：`internal/app/workflow_accounting_test.go` 新增 `TestAccountingPendingWorkflowTaskWaits`、`TestAccountingPendingWorkflowAbsorbsFirings`、`TestAccountingPendingStopsWorkflowMidRun`（在 HEAD 上均失败复现）；`internal/workflow/task_gone_test.go` 新增 `TestAccountingPendingCancelsRunWithoutRetry`；`internal/webui/errinfo_test.go` 补两条新码。`go build ./...`、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1`（workflow、webui 通过；app 第一次 `TestPowerSavingLetsStartedWorkflowFinish` 失败，单独连跑 3 次与整包重跑均通过，与本次改动无关，疑为时序偶发）、`go vet ./...`（含 GOOS=windows / darwin）、`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过。
- **界面**：只新增两条工作流报错文案，无布局改动，无需截图。
- **灵感**：无。

**心得**：同一类「临时拒绝」在单技能任务上的处理并不相同——预算预留、磁盘不足是跳过等下次，账本待写入是原地等待后补跑；工作流任务对齐时应分别沿用各自的语义，而不是一律套用上两轮的「canceled 等下次」。另外，账本待写入在入口节点被拒时不会留下子运行记录，判断「是否已有节点开始」要看子运行的 `started_at`，不能只看节点状态。

**后续想法**：
- `TestPowerSavingLetsStartedWorkflowFinish` 在 app -race 整包运行中偶发失败一次（「workflow stopped: power saving」），可单独观察是否为等待条件（`child_run_id` 已写入但节点尚未真正开始）引起的时序问题。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-18 22:01 Pacific/Honolulu (HST)：修复定时任务等待与工作流运行期间重叠触发的重复执行及 race CI 失败（BUG，并发 / 重叠策略）

巡检 `main` 最近一次 CI（run `50442293594`）发现 `matrix / race` 中 `TestAccountingPendingWorkflowAbsorbsFirings` 失败（5 次触发在账本待写入期间跑出 2 次 `succeeded`），排查确认是两处真实的并发/重叠控制漏洞：

- **问题 1（`enterPolicyRun` 在 `markPolicyWaiting` 之前的竞态窗口）**：非并行任务的定时运行拿到 `taskPolicyLock.mu` 后，在首次 `runTaskTrigger` 返回 `errAccountingPending` / `guard.ErrDirBusy` 并调用 `markPolicyWaiting`（置 `lock.waiting = true`）之前，如果下一次触发已经进入 `enterPolicyRun`，会因 `lock.waiting == false` 放行并阻塞在 `lock.mu.Lock()` 上；等前一次运行进入等待、问题解除并成功跑完释放锁后，阻塞在 `lock.mu` 上的那次触发会醒来再完整执行一次、多花一次钱（工作流任务因入口节点启动耗时更长，在 `-race` 下尤其容易命中）。
- **问题 2（`Store.HasActiveRun` 未检查 `workflow_runs`）**：调度器的 `overlap=skip` / `overlap=queue` 仅查 `runs` 表中 `status IN ('queued','running')` 的行。工作流任务在首个节点创建子运行前、节点重试退避期间、以及步骤 A 结束到步骤 B 开始的间隙里，`runs` 表没有活跃行，`HasActiveRun` 返回 `false`，导致调度器误判任务空闲而重复触发工作流。
- **改法**：
  - `internal/app/policy_lifecycle.go`：`taskPolicyLock` 新增单调代次 `waitGen`；`enterPolicyRun` 在阻塞 `lock.mu.Lock()` 前记录 `seenGen`，`markPolicyWaiting` 置 `lock.waiting = true` 时递增 `waitGen`；排队者拿到 `lock.mu` 后若发现 `lock.waitGen != seenGen`，说明前面持有者已代为等待并处理，直接释放引用与锁并跳过（无等待的正常串行路径 `waitGen` 不变，行为照旧）。
  - `internal/db/store.go`：`HasActiveRun` 改为 `SELECT EXISTS(SELECT 1 FROM runs WHERE task_id = ? AND status IN ('queued','running')) OR EXISTS(SELECT 1 FROM workflow_runs WHERE task_id = ? AND task_id <> '' AND status IN ('queued','running'))`，带 `task_id <> ''` 命中部分索引 `idx_workflow_runs_task`，覆盖工作流全生命周期且短路返回。
  - `internal/app/workflow_accounting_test.go`：消除 `TestAccountingPendingWorkflowAbsorbsFirings` 依赖固定 `200ms` 睡眠的时序假设，确保等待态建立且全部并发触发进入后再解除 `accountingFailure`。
- **测试**：
  - `internal/db/db_test.go` 新增 `TestHasActiveRunWorkflow`（验证 `workflow_runs` 的 `queued`/`running`/`succeeded` 状态及 `EXPLAIN QUERY PLAN` 命中 `idx_workflow_runs_task`）。
  - `internal/scheduler/scheduler_test.go` 新增 `TestOverlapSkipActiveWorkflowRun`（验证仅有活跃 `workflow_runs` 而无活跃 `runs` 时 `overlap=skip` 跳过并推进下次时间、`overlap=queue` 保留到期不触发）。
  - `internal/app/policy_wait_test.go` 新增 `TestWaitingScheduledRunAbsorbsFiringQueuedBeforeWait`（用 `admitRunHook` 确定性复现「第二次触发在 `markPolicyWaiting` 前已排队在 `lock.mu`」场景，确认只成功 1 次）。
  - 运行 `go test -race -count=3 ./internal/db`（`TestHasActiveRunWorkflow`）、`go test -race -count=3 ./internal/scheduler`（`TestOverlapSkip`）、`go test -race -count=5 ./internal/app`（`TestWaitingScheduledRunAbsorbs|TestAccountingPendingWorkflowAbsorbsFirings`）、`go build ./...`、`go vet ./...`（含 `GOOS=darwin/arm64`、`GOOS=windows/amd64`）、`gofmt -l` 与全量 `go test ./...` 全部通过。
- **界面**：无 UI 改动，无需截图。
- **灵感**：无。

**心得**：用单个布尔标志 `waiting` 吸收后续触发只能拦住「进入等待之后」才到的调用，拦不住「在持有者判定需要等待之前就已经排在互斥锁上」的调用；给锁加上代次 `waitGen`，拿锁后再比对一次，就能无死锁地把这两个窗口一起关上。SQLite 查询带 `WHERE task_id <> ''` 的部分索引时，绑定参数 `task_id = ?` 不会自动满足部分索引条件，必须显式补上 `AND task_id <> ''` 才能走索引。

**后续想法**：
- `TestPowerSavingLetsStartedWorkflowFinish` 在 app -race 整包运行中曾偶发失败一次，后续可单独排查（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-19 01:55 Pacific/Honolulu (HST)：修复偶发失败的 TestPowerSavingLetsStartedWorkflowFinish（测试，不稳定测试）

接上一轮遗留的后续想法「`TestPowerSavingLetsStartedWorkflowFinish` 在 app -race 整包运行中曾偶发失败一次」。

- **问题**：该测试要验证「定时工作流的节点 a 已经开始运行后拔掉电源，后面的节点照常跑完」。但它等待的条件是节点 a `status='running'` 且 `child_run_id` 非空；节点运行的 `child_run_id` 在子运行记录创建时就写入（OnStart，早于排队等名额），节点状态 `running` 也只表示引擎已调用节点，都不代表子运行已经通过拿到名额时的省电检查（`StartCheck` → `workflowNodePowerHold`）并真正开始。于是有时在子运行通过省电检查之前就切到电池，节点按「尚无节点开始」被暂缓，工作流以 `canceled`「workflow stopped: power saving」结束，测试失败。这是测试的等待条件不准，产品行为本身正确：真正开始前拔电本就应暂缓。
- **改法**：等待条件改为节点 a 的子运行 `runs.started_at IS NOT NULL`（`MarkRunRunning` 在 `AtStart` 之后写入，而 `markStarted` 在 `AtStart` 里执行，所以此时工作流必定已标记为「已开始」），并加注释说明原因。只改测试，不改产品代码。
- **前后对比**（`-race -run TestPowerSavingLetsStartedWorkflowFinish`）：改前 `-count=30` 失败 3 次、`-count=60` 失败 3 次（约 5–10%）；改后 `-count=80` 失败 0 次。同一等待条件也用于 `TestDeletedWorkflowTaskStartsNoFurtherNode` 与 `TestPausedWorkflowTaskMidRunFinishes`，但暂停 / 删除的复查在 `BeforeStart`，而 `BeforeStart` 只对排过队的运行执行，不排队的节点不受影响，`-count=40` 均通过，未改。
- **测试**：`go test -race -count=80 -run 'TestPowerSavingLetsStartedWorkflowFinish' ./internal/app`、`go test -race -count=1 ./internal/app`、`go test -count=1 ./...`、`go build ./...`、`go vet ./...`（含 GOOS=darwin/arm64、GOOS=windows/amd64）、`gofmt -l` 全部通过。
- **界面**：无 UI 改动，无需截图。
- **灵感**：无。

**心得**：「记录已创建 / 已关联」不等于「已开始」：运行记录在排队前就存在，判断一次运行是否真正开始要看 `started_at`（或内存里的 `markStarted`），不能看 `child_run_id` 或节点的 `running` 状态。

**后续想法**：
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 00:02 Pacific/Honolulu (HST)：设了每日预算时，并行节点的工作流不再被自己的兄弟节点当成「预算被预留」而取消（BUG，预算 / 工作流）

- **问题**：设置了可选的全局每日预算后，没有自带上限的节点开始时会把当天剩余额度全部预留（`ReserveRunPolicy`）。工作流默认最多 2 个节点并行；两个没有依赖关系的节点同时开始时，先开始的那个预留了全部余额，后开始的兄弟节点在 `AtStart` 被判为 `errBudgetHeld`（`skipped: budget blocked: global/ daily USD cap held by 1 running (0.0000+5.0000/5.0000)`），上一轮刚加上的透传把它变成 `workflow.ErrBudgetHeld`，整次工作流以 `canceled`「workflow stopped: budget held」结束——尽管没有任何别的运行在占用预算。每日预算只要设了且还有余额，这类并行工作流就跑不完。
- **改法**（不放宽任何预算：仍由预留保证并发运行合计不超当天余额，只是兄弟节点等前一个节点结束、预留释放后再预留）：
  - `internal/cost/hold.go`：`hold` 增加 `group`；`Hold.SetGroup`、`Service.HoldGroups`（仍在预留的今日 hold 所属分组）、`Service.HoldReleased`（下一次有 hold 释放时关闭的通道，先订阅再检查，不会漏掉释放）。
  - `internal/app/admitstart.go`：`admitAtStart` 对工作流节点的运行把 hold 标为 `wf:<workflow run id>`；若预留返回 `errBudgetHeld` 且同一工作流运行的节点仍持有预留，就等 hold 释放后重试；兄弟节点都释放后若仍被别的运行预留，照旧返回 `errBudgetHeld`。运行被停止 / 退出时 `runCtx` 取消，等待立即结束。非工作流运行、真正的预算用完（breach）行为不变。
- **前后对比**（全局每日预算 $5，deepseek 按量计费，两个并行节点、无其它运行）：

| 场景 | 改前（HEAD `64b1e82`） | 改后 |
|---|---|---|
| 并行两节点工作流定时运行 | 工作流 `canceled`「workflow stopped: budget held」，一个节点 `skipped`（cap held by 1 running），另一个 `canceled` | 工作流 `succeeded`，2 个节点运行均 `succeeded`，0 `skipped`，0 `run_failed`，结束后 0 个 hold |
| 另一任务的长运行占满余额 | `canceled`「workflow stopped: budget held」，0.04 s 返回 | 不变 |
| 兄弟节点等待预算期间停止工作流 | — | 立即结束为 `canceled`「workflow stopped by user」 |

- **测试**：`internal/app/workflow_parallel_budget_test.go` 新增 `TestParallelWorkflowNodesShareDailyBudget`（在 HEAD 的 `admitstart.go` 上失败复现）、`TestParallelWorkflowNodeHeldByOtherRunStillCancels`、`TestParallelWorkflowNodeBudgetWaitStops`。`go build ./...`、`go test -count=1 ./...`、`go test -race -count=1 ./internal/app ./internal/cost ./internal/workflow`、`go test -race -count=5`（新测试 + `TestBudgetHeld*`）、`go vet ./...`（含 GOOS=windows、darwin/arm64）、`gofmt -l`、`scripts/check-i18n.py` 全部通过。
- **界面**：无 UI 改动。
- **灵感**：无。

**心得**：「预算被正在运行的运行预留」不一定是别的任务：同一工作流的并行节点彼此也会预留。凡是把 `errBudgetHeld` 当作「稍后再来」处理的地方，都要考虑持有者是不是同一次工作流自己的节点。

**后续想法**：
- 等待兄弟节点预算的节点占着运行名额，且运行页显示为运行中；可以考虑在等待时让出名额或显示「等待预算」（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 04:09 CST (Pacific/Honolulu)：每日预算设为「只拦截这次运行（block_notify）」时，定时任务与工作流任务不再被熔断器连续 3 次后偷偷暂停（BUG，规则矛盾 / 可靠性）

- **问题**：支出页与设置页的每日预算拦截动作支持两档：「拦截并暂停任务（`pause_notify`）」与「只拦截这次运行（`block_notify`，保持任务开启，次日预算重置后自动继续）」。但此前预算拦截（含供应商配额拦截）只返回普通错误 `budget blocked: …`：
  1. 单技能定时任务设为 `block_notify` 时，`budgetBreach` 虽然没暂停任务，`runWithPolicy` 却把每次拦截记为一次连续失败——连续 3 次后熔断器触发，把任务暂停为 `pause_kind=breaker` 并发出 `breaker_tripped`，次日预算重置也不会自动恢复，与「只拦截这次运行」承诺矛盾。
  2. 工作流任务遇到每日预算拦截时，`executeWorkflowNode` 未转成工作流哨兵错误，引擎把节点与工作流判为 `failed`，`notifyTaskWorkflow` 在 `budget_breached` 之外重复发出 `run_failed`，`runWithPolicy` 同样计入熔断并在 3 次后暂停任务。
  3. 即使是 `pause_notify`，若任务此前已有 2 次无关失败，`budgetBreach` 已按预算暂停后，`runWithPolicy` 还会再记一次失败并误发 `breaker_tripped`。
- **改法**（不加任何限制；工作流自身总预算 `workflow.ErrBudget` 与运行中途超限 `runner.ErrBudget` 保持原样）：
  - `internal/app/app.go` 新增哨兵错误 `errBudgetBlocked`（文案仍为 `budget blocked`，保持所有既有日志/UI/分类匹配不变），`budgetBreach`（非 Held 的每日预算上限）与 `admitRun`（供应商配额）包装返回它；`internal/app/admitstart.go` 的 `retryableStartErr` 显式排除 `errBudgetBlocked`。
  - `internal/app/policy.go` 的 `runPolicyAttempt` 将 `errBudgetBlocked` 纳入不重试、不计熔断的早退分支（预算动作 `pause_notify` / `block_notify` 与 `budget_breached` 通知已在准入时执行完毕）。
  - `internal/workflow/types.go` 新增 `ErrBudgetBlocked`（`workflow stopped: budget reached`）；`internal/workflow/engine.go` 收到后不重试节点，取消未开始节点（`budget reached before this node started`），工作流以 `canceled` 结束。
  - `internal/app/workflow_run.go` 在 `executeWorkflowNode` 中将 `errBudgetBlocked` 转为 `workflow.ErrBudgetBlocked`，在 `workflowRunErrorWait` 中解包为 `outsideStopError{cause: errBudgetBlocked}`，不再重复发 `run_failed`、不计熔断。
  - `internal/webui/errinfo.go`、中英文 i18n 与 `errinfo_test.go` 补 `wf_task_budget_cap` / `wf_not_started_budget_cap` 两条文案（无布局改动）。
- **前后对比**（全局每日预算已用尽，连续 4 次定时触发 `runWithPolicy`）：

| 场景 | 改前（HEAD `6f9cc5a`） | 改后 |
|---|---|---|
| 单技能任务 `block_notify` 连续 4 次触发 | `status=paused (pause_kind=breaker)`，`consecutive_failures=4`，`breaker_tripped=2`，次日不恢复 | `status=active`，`consecutive_failures=0`，`budget_breached=4`，`breaker_tripped=0`，预算放开后下次成功 |
| 工作流任务 `block_notify` 连续 4 次触发 | 3 次工作流 `failed`、发 3 条 `run_failed`、第 3 次熔断暂停，第 4 次未跑 | 4 次工作流 `canceled`「workflow stopped: budget reached」，0 `run_failed`、0 熔断、任务保持 `active`，预算放开后下次成功 |
| `pause_notify`（任务已有 2 次旧失败）单技能 + 工作流各 1 次 | `budget_breached=2`、误发 `run_failed=1` 与 `breaker_tripped=2` | `budget_breached=2`、`run_failed=0`、`breaker_tripped=0`，两任务均以 `pause_kind=budget` 暂停且旧失败计数不变 |

- **测试**：新增 `internal/app/budget_block_policy_test.go`（`TestBlockNotifyDoesNotTripBreaker`、`TestBlockNotifyWorkflowTaskDoesNotFailOrTripBreaker`、`TestPauseNotifyDoesNotSpuriouslyTripBreaker`，3 个测试均在 HEAD `6f9cc5a` 上先失败复现）；`internal/workflow/task_gone_test.go` 新增 `TestBudgetBlockedCancelsRunWithoutRetry`；`internal/webui/errinfo_test.go` 补两条映射。`go build ./...`、`go test -count=1 ./...`、`go test -race -count=1 ./internal/workflow`、`go test -race -count=5`（新增及 `TestBudgetHeld*`）、`go vet ./...`（含 `GOOS=windows`、`darwin/arm64`）、`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：仅新增两条工作流报错文案，无布局改动，无需截图。
- **灵感**：无。

**心得**：预算策略已经显式表达了「超限时只拦截不暂停」还是「拦截并暂停」，熔断器不应把预算准入拦截当成程序故障再兜底暂停一次，否则会把用户的 `block_notify` 悄悄改写成 `pause_notify`。

**后续想法**：
- 并行工作流节点等待兄弟节点预算预留（`admitstart.go`）时有两个小问题待修：1）`res.hold.SetGroup(group)` 在 `admitAtStartOnce` 释放 `policyMu` 之后才调用，存在微小竞态窗口；2）等待兄弟节点期间每次重试都会经 `budgetBreach` 往 `budget_events` / `notifications` 写入虚假的 `budget_held` 记录，且取消等待时返回 `errBudgetHeld` 而非 `runStartAborted(runCtx)`。
- 等待兄弟节点预算的节点占着运行名额，且运行页显示为运行中；可以考虑在等待时让出名额或显示「等待预算」（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-19 13:45 Pacific/Honolulu (HST)：并行工作流节点等待兄弟节点预算预留时不再写入虚假的「预算被预留」记录，等待期间被停止按停止返回（BUG，预算 / 工作流 / 记录准确性）

- **问题**：上一轮（`6f9cc5a`）让并行节点在兄弟节点预留了每日预算时等待，而不是取消整个工作流；但等待过程还有三处遗留问题：
  1. 兄弟节点的 hold 在 `admitAtStartOnce` 释放 `policyMu` 之后才 `SetGroup`，窗口内兄弟节点看到的是无分组的 hold，可能把它当成「其它运行的预留」而取消工作流（竞态窗口虽小，但正是上一轮要修的症状）。
  2. 等待兄弟节点时，每次「held」拒绝都经 `budgetBreach` 写入 `budget_events`（kind=held）和一条 `budget_held` 通知：一个最终成功的并行工作流也会在支出页的预算事件列表里留下「预算被预留」记录；等待中被停止的工作流同样留下。
  3. 等待兄弟节点期间工作流被停止 / 退出，等待返回的是 `errBudgetHeld` 而不是停止原因。
- **改法**（不改变预算判定本身：并发运行合计仍不超当天余额；被其它运行预留时照旧取消并记录）：
  - `internal/cost/hold.go`：新增 `WithHoldGroup` / `HoldGroupOf`；`internal/cost/policy.go`：`ReserveRunPolicy` 创建 hold 时直接写入 ctx 上的分组，不再事后 `SetGroup`（删除已无调用方的 `Hold.SetGroup`）。
  - `internal/app/admitstart.go`：工作流节点的每次准入尝试带上 `wf:<workflow run id>` 分组；通过 ctx 传入 `deferSiblingHeldKey`，拒绝时若同一工作流的兄弟节点仍持有预留，则暂不记录，留到最后判定；等待中或最后一次尝试前 `runCtx` 已取消时返回 `runStartAborted(runCtx)`；若延后的拒绝最终成立（被其它运行预留），补记一次 held 事件与日志。
  - `internal/app/app.go`：`budgetBreach` 对 Held 拒绝，在兄弟节点持有预留时只保存拒绝内容、不写事件与通知。
- **前后对比**（全局每日预算 $5，deepseek 按量计费，两个并行节点）：

| 场景 | 改前（HEAD `5dcb6da`） | 改后 |
|---|---|---|
| 并行两节点工作流成功 | 工作流 `succeeded`，held `budget_events` 1 条、`budget_held` 通知 1 条 | 工作流 `succeeded`，held 记录 0 条、通知 0 条 |
| 等待兄弟节点期间停止工作流 | `canceled`「workflow stopped by user」，held 记录 1 条、通知 1 条 | 同为 `canceled`「workflow stopped by user」，held 记录 0 条、通知 0 条 |
| 另一任务的长运行占满余额 | `canceled`「workflow stopped: budget held」，held 记录 ≥1 条 | 不变 |
| hold 分组 | 取出后再设置，存在无分组窗口 | 创建时即带分组 |

- **测试**：`internal/app/workflow_parallel_budget_test.go` 新增 `TestParallelWorkflowSiblingWaitLogsNoHeldEvent`、`TestParallelWorkflowSiblingWaitStopReturnsStop`（两者在 HEAD `5dcb6da` 的 app 代码上均失败：各多出 1 条 held 事件与 1 条通知）、`TestParallelWorkflowHeldByOtherRunLogsHeldEvent`（确认真正被其它运行预留时仍记录）；`internal/cost/policy_test.go` 新增 `TestReserveRunPolicyGroupFromContext`。`go build ./...`、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/app ./internal/cost ./internal/workflow ./internal/webui`、`go test -race -count=5 ./internal/app -run TestParallelWorkflow`、`go vet ./...`（含 GOOS=windows、darwin/arm64）、`gofmt -l`、`scripts/check-i18n.py` 全部通过。
- **界面**：无 UI 改动（只是预算事件列表不再出现误导记录）。
- **灵感**：无。

**心得**：把一次「拒绝」记成事件之前，要先确定它是最终结果；会等待重试的临时拒绝应当延后记录，否则成功的运行也会在历史里留下失败痕迹。另外，给共享对象打标签应在对象对外可见的同一时刻完成，事后补标签总会留下窗口。

**后续想法**：
- 等待兄弟节点预算的节点占着运行名额，且运行页显示为运行中；可以考虑在等待时让出名额或显示「等待预算」（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 12:07 Pacific/Honolulu (HST)：并行工作流节点等待兄弟节点预算时让出并发名额，并修复排队后唤醒的兄弟节点误被 BeforeStart 取消工作流（BUG，预算 / 调度 / 工作流）

- **问题**：
  1. **占坑浪费并发名额**（上轮遗留）：并行工作流（默认 `MaxParallel: 2`）节点 B 在 `admitAtStart` 中等待兄弟节点 A 释放每日预算预留期间，一直占着 runner 的并发槽位（`r.slots`）。在默认并发上限为 2 时，实际只有 1 个 Claude Code 进程在跑，却占满了 2 个名额，其它不冲突的任务或快速运行被迫排队等到节点 A 结束。
  2. **排队唤醒的兄弟节点误取消整条工作流**：当并行节点 B 在拿到名额前排过队（`waited == true`，例如并发名额暂时被其它运行占用）时，`runner.RunOnce` 会先调用 `BeforeStart` 再调用 `AtStart`。`BeforeStart` 里冗余调用了 `admitRunRetry`（既不延迟记账也不等兄弟预留），直接把兄弟节点 A 的预留判成 `errBudgetHeld`、写入虚假 `held` 预算事件、跳过节点 B 并把整条工作流 `canceled`。
  3. **前置钩子顺序**：`opts.AtStart` 原先先执行 `callerAt`（能力绑定写入 `capability_run_bindings`、编辑目录快照）再执行 `admitAtStart`，让出名额或预算拒绝时会提前产生副作用或重入。
- **改法**：
  - `internal/runner/queue.go`、`internal/runner/runner.go`：新增 `runner.YieldSlot(wait)`。`AtStart` 返回该错误时，`RunOnce` 立即释放并发槽位（`r.slots.release()`），在无槽位状态下等待 `wait(ctx)`（同时监听 `runCtx` 与 `r.quit`，停止或退出时立即结束且无 goroutine 泄漏），唤醒后标记 `waited = true` 重新排队获取槽位并重跑 `StartCheck` / `BeforeStart` / `AtStart`。
  - `internal/app/admitstart.go`：兄弟节点仍持有同一工作流分组的预算预留时，`admitAtStart` 返回 `runner.YieldSlot` 等待 `HoldReleased()`，不再占着并发名额死等。
  - `internal/app/app.go`：`AtStart` 先执行 `admitAtStart` 再执行 `callerAt`（若 `callerAt` 失败则立即释放预留）；当 `a.Cost != nil` 时，`BeforeStart` 不再重复调用 `admitRunRetry`（由紧随其后的 `AtStart` 在 `policyMu` 下统一准入并处理兄弟预留等待）。
- **改前 / 改后**：
  - 并行节点等兄弟预算时占用的并发槽位：由 1 个（阻塞无关运行直至兄弟结束）降为 0 个（无关运行立即拿到第 2 个槽位并在兄弟仍在运行时完成）。
  - 排过队（`waited == true`）的并行兄弟节点：由直接被 `BeforeStart` 判 `errBudgetHeld` 取消整条工作流并记虚假 `held` 事件，变为正常等待兄弟释放后完成、工作流 `succeeded`、0 条 `held` 记录。
- **测试**：
  - `internal/runner/beforestart_test.go` 新增 `TestAtStartYieldSlotReleasesAndReacquires`（1 槽位下运行 1 让出槽位期间运行 2 立即跑完，恢复后按 `check,at-yield,check,before,at-ok` 顺序完成）、`TestAtStartYieldSlotCancelAndQuit`（`Cancel` 与 `quit` 立即结束且不漏槽位）。
  - `internal/app/workflow_parallel_budget_test.go` 新增 `TestParallelWorkflowSiblingWaitYieldsSlot`（并发 2 下兄弟等待期间无关运行立即跑完且节点 1 仍在运行）、`TestParallelWorkflowQueuedSiblingSharesDailyBudget`（另一运行短暂占槽使兄弟节点 `waited == true` 后仍正常完成、0 条 `held` 记录）。
  - `gofmt -l`、`go build ./...`、`go vet ./...`（含 `GOOS=windows`、`GOOS=darwin GOARCH=arm64`）、`go test -count=1 ./...`、`go test -race -count=1 ./internal/runner ./internal/cost ./internal/workflow ./internal/app`、`go test -race -count=3` 定向测试全部通过。
- **界面**：无 UI 改动。
- **灵感**：无。

**心得**：把「等待条件」放在已持有的稀缺资源（并发槽位）内部，既会导致跨任务饥饿，也会在重入路径上暴露重复校验（`BeforeStart` 与 `AtStart` 各做一次准入）。通过显式的 `YieldSlot` 把等待移出槽位持有期，并收拢单一准入点，两类问题可以一起根除。

**后续想法**：
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 暂停任务时，其排队中的定时运行（cron / retry）同样会在轮到时跳过，可用 `Withdraw` 当场撤出（需注意暂停后马上恢复的情况）（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 16:03 Pacific/Honolulu (HST)：修复省电轮询在免打扰期间清空等待集合后永久卡死，以及退出时未停止轮询导致 goroutine 泄漏与关闭后访问数据库（BUG，电源感知 / 生命周期）

- **问题**：
  1. **免打扰期间等待集合清空导致省电轮询永久失活**：任务在低电量下被省电暂缓（`holdForPower`）后会启动 `watchPower` 后台轮询。若在免打扰时段内，等待中的最后一个任务被手动跑成功（`dropPowerHold`）或删除（`taskDeleted`），等待集合 `w.deferred` 变空；下一次轮询触发 `powerTick` 时，免打扰分支直接返回 `len(w.deferred) == 0` 而**未将 `w.watching` 置为 `false`**。`watchPower` 看到 `0` 后退出，但 `w.watching` 永久卡在 `true`；此后进程生命周期内再有任务被省电暂缓，`holdForPower` 见 `w.watching == true` 不再启动轮询，插回电源也永远不会补跑。
  2. **`power.settings` 与 `watchPower` 并发竞争导致重复轮询**：切换省电模式时会直接调用 `powerTick` 清空 `w.watching`，但原本处于 `time.Sleep` 的旧 `watchPower` 未被唤醒退出；紧接着再有任务暂缓会再起一个 `watchPower`，造成多协程重复轮询。
  3. **退出未停止 `watchPower`**：`watchPower` 使用不可中断的 `time.Sleep`，且 `App.Close` / `Daemon.Stop` 未停止或等待它；关闭后轮询仍继续读电量和访问已关闭数据库，测试中 1 小时周期的轮询协程也会泄漏到进程结束。
- **改法**：
  - `internal/app/powersave.go`：给 `powerWatch` 增加当前轮询专属的 `stop chan struct{}`、`closed bool` 与 `wg sync.WaitGroup`，新增 `stopWatcherLocked()` 与幂等的 `stopPowerWatch()`。`watchPower` 改用 `time.NewTimer` + `select <-stop`，`forgetPowerHold` 与 `powerTick`（含空集合前置短路与免打扰分支）在等待集合为空时统一调用 `stopWatcherLocked()` 立即唤醒并退出当前轮询；退出中（`w.closed`）不再起新轮询、也不删除已持久化的 `power.deferred`，重启后仍可恢复。
  - `internal/app/app.go`、`internal/app/daemon.go`：`App.Close()` 与 `Daemon.Stop()` 在 `Sched.Stop()` 之后、`stopPolicyRuns()` 之前调用 `stopPowerWatch()`，确保退出前无在途补跑、无关闭后访问数据库、无协程泄漏。
- **改前 / 改后**：
  - 免打扰期间清空等待集合后再暂缓新任务并插电：改前 `TestPowerWatchSurvivesQuietHoursDrain` 超时失败（永远不补跑）；改后自动补跑成功且 `watching` 归 `false`。
  - `App.Close()` 之后省电轮询读电量次数：改前 `TestPowerWatchStopsOnClose` 在关闭后仍继续读取（2 → 8 次）且长间隔协程不退出；改后 0 次关闭后读取、1 小时周期轮询在关闭时立即退出且 `power.deferred` 持久化保留。
- **测试**：
  - `internal/app/powersave_watch_test.go` 新增 `TestPowerWatchSurvivesQuietHoursDrain`、`TestPowerWatchSettingsToggleCatchUp`、`TestPowerWatchStopsOnClose`（覆盖短间隔立即停机与 1 小时间隔快速退出 + 重启恢复）。
  - `gofmt -l`、`go build ./...`、`go vet ./...`（含 `GOOS=windows`、`GOOS=darwin GOARCH=arm64`）、`go test -count=1 ./...`、`go test -race -count=5 -run TestPowerWatch ./internal/app`、`go test -race -count=1 -run 'TestPower|TestQuiet|TestDaemon|TestTaskDeleted' ./internal/app` 全部通过。
- **界面**：无 UI 改动。
- **灵感**：无。

**心得**：把「后台轮询协程是否存活」的状态位（`watching`）交给外部函数在不同提前返回分支里维护，极易在免打扰或外部手动触发等分支漏清或与在途协程错位。给每代轮询配独立 `stop` channel 并通过单一 `stopWatcherLocked` 收口，同时接入 `Close` / `Stop`，可一次性消除卡死、重复启动与退出泄漏三类问题。

**后续想法**：
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 02:05 Pacific/Honolulu (HST)：暂停全部定时期间接上电源，省电挂起的定时运行不再照跑（BUG，规则不一致 / 资源浪费）

- **问题**：省电轮询 `powerTick` 在免打扰时段内会保留等待集合，等时段结束再补跑；但「暂停全部定时」（设置 / 托盘 / `scheduler.pause.set`）没有同样处理。任务在电池低电量下被省电暂缓后，用户暂停了全部定时，此时接上电源，下一次轮询就把挂起的任务按 cron 补跑：暂停期间照样启动、照样花费，等待集合也被清空。实测改前暂停期间接电后 1 个技能任务补跑成功 1 次、等待 2 → 0。
- **改法**（不加任何限制；手动运行、按钮、Webhook 不受暂停全部定时影响，照旧）：`internal/app/powersave.go` 的 `powerTick` 在免打扰判断之外，再用 `Sched.PauseState(now)` 判断是否处于暂停全部定时；暂停中同样保留等待集合并返回，轮询继续。暂停结束或定时暂停到期（`PauseState` 到期即视为已恢复）后，下一次检查按原有补跑规则处理：补跑窗口仍从第一次挂起算起，期间已手动成功的不再补跑，等待集合持久化在 `power.deferred`，重启也不丢。
- **改前 / 改后**：
  - 暂停全部定时（手动恢复型）期间接电：改前等待 2 → 0，技能任务与工作流任务各补跑；改后等待保持 2，0 次运行，`power.deferred` 仍存 2 个任务，轮询仍在。
  - 恢复后：改后各补跑恰好 1 次（暂停期间手动成功的任务不再补跑）。
  - 定时暂停已到期：视为已恢复，照常补跑；挂起超过 6 小时补跑窗口的照旧丢弃。
- **测试**：`internal/app/powersave_schedpause_test.go` 新增 `TestPowerCatchUpWaitsForSchedulePause`、`TestPowerCatchUpAfterTimedSchedulePause`（两者在 HEAD 上均失败：暂停期间 left 0）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 GOOS=windows、GOOS=darwin GOARCH=arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=3 -run TestPower ./internal/app`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：无 UI 改动。暂停期间接电后，设置 › 通用 › 电源仍列出「N 个任务在等电源」，恢复后补跑。
- **灵感**：无。

**心得**：免打扰和「暂停全部定时」都是「定时运行先不启动」的闸门，但它们分散在调度器 poll 里，轮询式的补跑（省电接电补跑）要自己逐个认一遍；给其中一个加了判断后，应把另一个也对照一次。

**后续想法**：
- 自动重试的计时器同样不看「暂停全部定时」与免打扰，暂停期间到点的重试是否照跑，待查（免打扰一项 backlog 曾记「需另定规则」）。
- 排队等名额、在免打扰开始或暂停全部定时之后才轮到的定时运行，是否应在拿到名额时再检查，待查。
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。


## 2026-12-20 06:01 Pacific/Honolulu (HST)：暂停全部定时与免打扰时段内，定时任务的自动重试不再照跑（BUG，调度 / 重试）

- **问题**：定时运行失败后会在 1–5 分钟后触发自动重试（`runRetry`）。此前 `runRetry` 只检查单个任务是否被暂停或删除（`taskStillRunnable`）以及是否已被更新运行覆盖（`retrySuperseded`），完全不检查「暂停全部定时」（`Sched.PauseState`）与「免打扰时段」（`Sched.QuietState`）。结果：用户点击暂停全部定时或进入免打扰时段后，之前已排队的自动重试仍照常启动、占用资源并产生花费；若重启时仍处于暂停/免打扰，`restorePolicyRetries` 也会在 1 分钟后照跑。
- **改法**（不加任何限制；手动运行、按钮、Webhook 照旧不受影响）：
  - 新增 `internal/app/retry_gate.go`：`retryGate` 统一检查 `Sched.PauseState(now)` 与 `Sched.QuietState(now)`；命中时由 `parkPolicyRetry` 将重试暂存到 `policyRuns.gated`（不执行、也不在暂停/免打扰期间提前发送失败通知），并持久化到 `policy.retries`；有明确结束时间（定时暂停或免打扰）时同步更新 `TaskHolds()` 的预计重试时间并挂定时器到点自动唤醒。
  - 在 `SetSchedPause`、`onSchedPauseEnded`、`SetQuiet` 中调用 `wakeGatedRetries`，提前恢复、修改暂停时长或关闭免打扰时立即重新评估（若此时仍落入另一闸门如免打扰则继续挂起）；唤醒后按 `taskStillRunnable`、`retrySuperseded` 及补跑策略（`Catchup == "skip"` 或超过宽限期则放弃并补发之前的失败通知，经免打扰挂起时宽限期从免打扰结束算起，与 `powersave.go` 一致）决定是否运行。
  - `dropPendingRetries`（任务删除或手动成功恢复）、`stopPolicyRuns`（退出时冲刷失败通知并保留 `policy.retries` 供重启恢复）、`savePolicyRetries`、`TaskHolds` 全部覆盖 `s.gated`，并发与停机均纳入 `s.wg`。
- **改前 / 改后**：
  - 暂停全部定时（手动/定时）或免打扰期间到点的自动重试：改前照常启动运行并花费；改后 0 次运行、0 条期间失败通知，`policy.retries` 与 `TaskHolds()` 保留等待状态。
  - 恢复定时 / 定时暂停到期 / 免打扰结束或关闭后：改后自动唤醒并按补跑规则恰好重试 1 次；期间手动成功或删除任务立即取消，不重复运行。
- **测试**：
  - `internal/app/retry_gate_test.go` 新增 8 项测试（`TestRetryWaitsForManualSchedulePause`、`TestRetryWaitsForTimedSchedulePause`、`TestRetryWaitsForQuietHours`、`TestGatedRetryCanceledByManualSuccessOrDelete`、`TestGatedRetryExpiredAndSkipPolicyOnResume`、`TestGatedRetrySurvivesRestartAndFlushesNoticeAtQuit`、`TestGatedRetryQuietHoursGraceCountsFromWindowEnd`、`TestGatedRetryResumeIntoQuietHoursStaysHeld`）。
  - `gofmt -l`、`go build ./...`、`go vet ./...`（含 `GOOS=windows`、`GOOS=darwin GOARCH=arm64`）、`go test -count=1 ./...`（48 个包全部通过）、`go test -race -count=3 -run 'TestRetry|TestGatedRetry|TestPendingRetry|TestManualSuccess|TestDroppedRetry' ./internal/app`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：无 UI 改动（任务页与日程页复用 `TaskHolds()`，免打扰或定时暂停期间会直接显示到结束时间点的重试时间）。
- **灵感**：延续 `internal/app/powersave.go` 跨免打扰/暂停全部定时挂起并按免打扰结束重算补跑窗口的做法，以及 Sidekiq retry set（`sidekiq/sidekiq` `lib/sidekiq/job_retry.rb`）将待重试任务留在持久化集合中直至可运行的思路。

**心得**：把定时任务的三个「后台延后执行」入口对照起来看（调度器 poll、省电接电补跑、失败自动重试），前两者已收口到 `PauseState` + `QuietState`，补齐自动重试后「暂停全部定时」与「免打扰」的语义终于完整一致。

**后续想法**：
- 排队等名额、在免打扰开始或暂停全部定时之后才轮到的定时运行，是否应在拿到名额时再检查并转入补跑，待查。
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 删除确认框可在任务有正在进行的运行时提示「正在进行的运行会跑完，可在运行页停止」（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 10:10 Pacific/Honolulu (HST)：排队等名额的定时运行，在「暂停全部定时」或免打扰开始后才轮到时不再照跑（BUG，调度 / 排队）

- **问题**：上一轮「后续想法」记下的待查项。定时运行（cron 及其自动重试）在调度正常时被派发，但并发名额被占满，只能排队。若排队期间用户「暂停全部定时」或进入免打扰时段，轮到它时 `BeforeStart` 只检查任务本身是否暂停/删除，不看这两个全局闸门，于是照常启动、照样花费。工作流任务的节点以 `workflow` 触发运行，同样漏掉。实测改前：排队的 cron 运行在暂停全部定时后轮到，`succeeded` 并已开始。
- **改法**（不加任何限制；手动运行、按钮、Webhook 不受这两个闸门影响，照旧）：
  - 在 `BeforeStart`（只对排过队或让出名额后重新排队的运行执行）中，任务状态检查之后调用新增的 `schedGateHold`（`internal/app/schedgate.go`）：cron / retry 触发且 `retryGate` 命中时，本次运行以 `skipped: schedules held: schedules paused|quiet hours` 结束（不重试、不计熔断、不发通知），任务记入等待集合并持久化到 `sched.deferred`。
  - 工作流任务：`workflowNodeSchedGate` 在本工作流尚无节点开始时按工作流自身的触发类型做同样检查；执行器把 `errSchedHeld` 映射为 `workflow.ErrSchedHeld`，引擎以 `canceled`「workflow stopped: schedules held」结束，后续节点记「schedules held before this node started」，不重试。已开始的工作流照常跑完。
  - 新增等待集合的监视协程：暂停/免打扰设置变化、定时暂停到期时立即唤醒，另每 30 秒兜底检查（覆盖免打扰自然结束）。闸门都解除后逐个按补跑规则处理：任务仍 active、期间没有成功的运行、补跑策略不是 skip、未超过补跑宽限（经免打扰挂起时从免打扰结束算起），然后以 cron 触发补跑一次。任务删除、之后有成功运行时丢弃；退出时停止协程并保留 `sched.deferred`，启动时恢复。
  - 界面：运行详情与工作流执行页新增中英文说明文案。
- **改前 / 改后**：
  - 排队的 cron 运行，排队期间暂停全部定时：改前轮到后 succeeded；改后 skipped「schedules held: schedules paused」、未开始，暂停期间 0 次运行，恢复后恰好补跑 1 次。
  - 免打扰同理，关闭免打扰后补跑 1 次。
  - 排队的手动运行在暂停期间照旧 succeeded。
  - 排队的工作流入口节点：改后节点 skipped、工作流 canceled「workflow stopped: schedules held」，0 熔断、0 通知；恢复后补跑的工作流 succeeded。
  - 挂起期间手动运行成功：丢弃，恢复后不再补跑。重启后恢复等待集合，闸门解除后补跑。
- **测试**：`internal/app/schedgate_test.go` 新增 7 项（`TestQueuedCronHeldBySchedulePauseRunsOnResume`、`TestQueuedCronHeldByQuietHoursRunsAfter`、`TestQueuedManualRunNotHeldBySchedulePause`、`TestSchedHoldDroppedByManualSuccess`、`TestSchedHoldRestoredAfterRestart`、`TestSchedHoldSkipPolicyNotCaughtUp`、`TestSchedPauseHoldsQueuedScheduledWorkflow`）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`、`go test -race -count=3 -run 'TestQueuedCronHeld|TestQueuedManualRunNotHeld|TestSchedHold|TestSchedPauseHoldsQueued|TestRetry|TestPower|TestQueued' ./internal/app`、`go test -race -count=2 ./internal/workflow`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：仅新增跳过原因文案，无布局改动，无需截图。
- **灵感**：延续 `internal/app/powersave.go` 把暂缓的任务持久化、等条件恢复后按补跑规则执行的做法。

**心得**：`BeforeStart` 只在排过队的运行上执行，正好对应「派发时允许、轮到时已被闸门拦住」的情形；若放在每次都执行的 `StartCheck`，会把测试和省电补跑里直接以模拟时间触发的 cron 运行也拦下，语义也超出了排队场景。

**后续想法**：
- 任务页 / 日程页的 `TaskHolds()` 尚未列出因排队被「暂停全部定时」或免打扰挂起的任务，可补上预计补跑时间。
- 派发后、尚未排队就遇到闸门开始的极短窗口（未排队的运行不经过 `BeforeStart`）未处理，影响很小，待评估。
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 13:47 Pacific/Honolulu (HST)：任务页、任务列表与首页「接下来 24 小时」列出因排队被「暂停全部定时」或免打扰挂起、待补跑的任务（改进，调度 / 可见性）

- **问题**：上一轮「后续想法」记下的待办。定时运行排队等名额期间遇到「暂停全部定时」或免打扰，轮到时会被挂起（`sched.deferred`），闸门解除后按补跑规则补跑一次。但 `TaskHolds()` 只列出待自动重试和等电源的任务，这类挂起的任务在任务页、任务列表和首页只显示被跳过的那次运行和下一个 cron 时段，看起来像这次时段丢了。
- **改法**（只增加展示，不改调度行为）：
  - `TaskHolds()` 读 `sgate.deferred`，为每个任务填 `SchedSince`、`SchedWhy`（`paused` / `quiet` / 空表示两者都已结束、即将补跑）和 `SchedUntil`（新增 `schedHoldRelease`：定时暂停的结束时间或免打扰结束时间，取两者都结束的时刻；手动暂停无结束时间为零）。
  - 任务接口新增 `sched_held_since` / `sched_held_why` / `sched_held_until`（仅 active 任务）；`/api/rev` 的指纹纳入这三个字段，挂起出现、结束时间变化或消失时页面跟随刷新。
  - 首页「接下来 24 小时」新增 `kind: "sched"` 行（附 `why`、`until`），结束时间已知时排在该时刻，未知时排在最前（同「接电后补跑」）；超过 24 小时视野的不列。
  - 界面：任务页标题、任务列表状态列和任务详情侧栏新增胶囊，首页时间线新增一行，中英文：免打扰「{t} 免打扰结束后补跑」、定时暂停「{t} 定时恢复后补跑」、手动暂停「恢复全部定时后补跑」、已解除「即将补跑」，提示说明补跑规则（跳过、超过补跑期限、期间手动成功则不补）。
- **改前 / 改后**：改前挂起的任务在三处均无提示；改后任务接口与首页都列出，并给出预计补跑时间（手动暂停则提示恢复后补跑）；补跑完成后不再列出。
- **测试**：`internal/app/taskholds_sched_test.go` 新增 `TestTaskHoldsListsSchedHolds`（排队 cron 被 1 小时暂停挂起后列出且结束时间等于暂停结束；改为手动暂停后无结束时间；恢复并补跑后不再列出）、`TestSchedHoldRelease`（空闲、免打扰、定时暂停叠加免打扰、手动暂停）。`internal/webui/sched_hold_test.go` 新增 `TestSchedHoldAPI`（详情、列表、首页行、`/api/rev` 变化、暂停的任务不显示）、`TestSchedHoldUI`（node 运行胶囊与首页行渲染，检查中英文键与转义）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`、`go test -race -count=3 -run 'TestTaskHolds|TestSchedHold|TestQueuedCronHeld|TestSched' ./internal/app`、`go test -race -count=2 ./internal/webui`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：有 UI 改动（新增胶囊与首页时间线一行），建议截图。
- **灵感**：延续此前 `TaskHolds()` 把待重试与等电源的任务列到任务页和首页的做法。

**心得**：挂起集合本身只记「何时挂起」，预计补跑时间要从当前闸门状态推算；暂停与免打扰可能重叠，展示的结束时间要取两者都结束的时刻，否则会给出偏早的时间。

**后续想法**：
- 派发后、尚未排队就遇到闸门开始的极短窗口（未排队的运行不经过 `BeforeStart`）未处理，影响很小，待评估。
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-20 22:38 Pacific/Honolulu (HST)：派发后、拿到名额前任务被暂停 / 删除或「暂停全部定时」/ 免打扰开始的运行，即使没排过队也不再照跑（BUG，调度 / 任务状态）

- **问题**：上一轮「后续想法」记下的待办。运行器只对排过队（`waited == true`）的运行调用 `BeforeStart`，而任务状态检查（`taskStartRefusal`：已删除，或已暂停任务的定时 / 外部触发）、`schedGateHold`（暂停全部定时 / 免打扰）、工作流任务入口节点的 `workflowNodePauseRefusal` 与 `workflowNodeSchedGate` 都只放在 `BeforeStart` 里。定时运行由调度器派发后还要编译提示词、准备技能、规划上下文，之后才向运行器要名额；这段时间里任务被暂停 / 删除，或「暂停全部定时」/ 免打扰开始，而此时恰有空闲名额（没有排队）的运行，会完整运行并花费。已删除的任务连手动运行也会照跑。
- **改法**（不加任何限制；暂停任务上的手动运行、按钮照旧）：把上述四项检查从 `BeforeStart` 移到 `StartCheck`（每个拿到名额的运行都会执行，排过队的也一样；`YieldSlot` 让出名额后重新拿名额时也会再查），顺序仍在磁盘与省电检查之后，与原先排过队的运行一致。`BeforeStart` 只保留排队运行才需要的免费池 key 刷新与（无花费模块时的）预算复核。
- **改前 / 改后**（测试钩子 `beforeRunOnceHook` 把运行停在要名额之前，期间改变状态，名额空闲）：
  - 未排队的定时运行，准备期间开始「暂停全部定时」或免打扰：改前 `succeeded`、已开始；改后 `skipped: schedules held: …`、未开始，记入 `sched.deferred`，0 熔断，恢复 / 免打扰结束后恰好补跑 1 次。
  - 未排队的运行，准备期间任务被删除（cron、manual）或被暂停（cron、webhook）：改前均 `succeeded`；改后 `skipped: task deleted` / `skipped: task paused`，0 熔断、0 重试。
  - 未排队的工作流任务定时运行，准备期间开始「暂停全部定时」：改前两个节点都 `succeeded`；改后入口节点 skipped、工作流 `canceled`（`workflow.ErrSchedHeld`），0 通知，恢复后补跑成功。
  - 暂停任务 + 暂停全部定时下的手动运行：改前改后都照常成功。
- **测试**：新增 `internal/app/unqueued_start_gate_test.go`（`TestUnqueuedCronHeldBySchedulePauseRunsOnResume`、`TestUnqueuedCronHeldByQuietHoursRunsAfter`、`TestUnqueuedRunOfDeletedOrPausedTaskSkipped` 4 个子用例、`TestUnqueuedManualRunNotHeldByPause`、`TestSchedPauseHoldsUnqueuedScheduledWorkflow`），在改前逻辑上除手动运行用例外全部失败。调整了依赖旧漏洞的既有测试：`retry_gate_test.go` 4 处原先在暂停 / 免打扰期间直接调 `runWithPolicy(…, "cron")` 让首次运行失败以产生重试，现在首次运行会被挂起，改为首次运行失败后再开始暂停 / 免打扰；`powersave_schedpause_test.go` 的 `TestPowerCatchUpAfterTimedSchedulePause` 用未来时间调用 `powerTick` 模拟定时暂停到期，但补跑运行按真实时间复查暂停，改为让暂停在真实时间里到期；`workflow_task_deleted_test.go` 的 `TestDeletedWorkflowTaskStartsNoFurtherNode` 原先以节点 `child_run_id` 已关联判断节点 a 在运行，改为等子运行 `started_at` 非空（-race 下改前 20 次失败 2 次，改后 20 次 0 次）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/app ./internal/webui`、`go test -race -count=2 ./internal/runner ./internal/workflow`、`go test -race -count=3` 定向测试、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。另：`TestBudgetWarningOncePerDay` 在 -race 下单独运行时于 HEAD 与本轮都失败（整包 -race 时通过），与本轮改动无关，待查。
- **界面**：无 UI 改动。
- **灵感**：无。

**心得**：同一个「开始前复查」分散在 `StartCheck`（所有运行）与 `BeforeStart`（只限排过队的运行）两处时，新加的检查很容易放错地方；凡是「轮到时状态可能已变」的条件都应放在 `StartCheck`。另外，测试若靠直接调用内部入口绕过调度器的前置闸门来制造场景，会把漏洞当成前提。

**后续想法**：
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
- `TestBudgetWarningOncePerDay` 在 -race 下单独运行失败（HEAD 同样），待查。

## 2026-12-25 06:18 Pacific/Honolulu (HST)：预算预警按「范围 + 任务 + 金额/Token」分别每天提醒一次，全局与任务预警不再互相吞掉，Token 每日上限也会预警

- **问题**：上一轮记下的 `TestBudgetWarningOncePerDay` 待查项。预算预警去重用进程级 `sync.Map`，键是「日期 + 预警文字的第一个词」，于是：
  - 所有任务的预警共用键 `task`：任务 A 预警过之后，同一天任务 B 达到自己的预警线也不再提醒。
  - 全局与任务同时越过预警线时，`CheckResult` 只有一个 `WarnDetail`，后检查的任务预警覆盖全局预警，只发出 1 条。
  - 任务每日 Token 上限设了 `warn_at_pct` 也从不预警（只在达到上限时拦截）。
  - 去重表是进程级的，同一进程里的多个 App 实例互相影响；`TestBudgetWarningOncePerDay` 在同一进程重复运行（`-count>1`）时第 2 次起拿到 0 条而失败。
  - 去重表按天累积，不清理旧日期。
- **改法**（只改提醒，不改任何预算拦截与上限，不加限制）：`CheckResult` 新增 `Warnings []BudgetWarning{Scope, ScopeID, Metric, Detail}`，`CheckBeforeRun` 与 `checkPolicy` 在每个越过预警线的范围各追加一条（保留首条到 `WarnDetail` 兼容旧字段）；策略路径的金额预警文字由「approaching daily cap」改为与另一路径一致的百分比写法。`budget_warn.go` 改为 App 实例内的去重状态，键为「范围|任务 ID|金额或 Token」，跨天时整体清空；任务预警事件带上 `TaskID` 与任务名，正文前加任务名，便于区分是哪个任务。
- **改前 / 改后**（同一测量用例：全局 $10 与任务 Alpha $5 都已花到 85%，Alpha 准入；随后任务 Beta 上限 $1 花到 85%，Beta 准入；再把全局上限调到 $1000，任务 Gamma 只设 Token 上限 1000 且已用 850，Gamma 准入）：
  - Alpha 准入：改前 1 条（`task spend approaching daily cap`，全局预警被覆盖）；改后 2 条（全局 85%，以及带 Alpha 任务名的任务 85%）。
  - Beta 准入：改前 0 条（被 Alpha 的任务预警吞掉）；改后 1 条（Beta）。
  - Gamma 准入：改前 0 条；改后 1 条（Gamma 的 Token 预警）。
  - `TestBudgetWarningOncePerDay -race -count=10`：改前失败 9 次；改后失败 0 次。
- **顺带修复偶发测试**：`TestPausedWorkflowTaskMidRunFinishes` 以节点 a 的 `child_run_id` 已关联判断「已开始」，但关联发生在拿到名额并通过开始前检查之前；上一提交把暂停检查移到 `StartCheck` 后，在这之间暂停任务会取消尚未开始的工作流。改为等子运行 `started_at` 非空。`-race -count=20`：改前失败 3 次，改后 `-count=40` 失败 0 次。
- **测试**：新增 `internal/app/budget_warn_test.go`（不同 App 实例互不影响、全局 + 各任务 + Token 分别提醒、同日去重、跨天重新提醒并清理旧键、16 个并发只发 1 条）与 `internal/cost/budget_warn_test.go`（两条检查路径都保留全局与任务两条预警、Token 预警）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/app ./internal/webui ./internal/cost`、定向 `-race -count=3/5`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：无 UI 改动（通知正文多了任务名前缀）。
- **灵感**：无。

**心得**：`-count>1` 或整包运行时失败、单独运行通过的测试，常常是进程级全局状态在用例之间泄漏；去重、缓存这类状态应挂在实例上。

**后续想法**：
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
- 预算预警正文仍是英文（`global spend at 85% of daily USD cap`），通知里可按语言本地化（遗留）。

## 2026-12-25 10:14 Pacific/Honolulu (HST)：预算预警与超限通知按语言本地化，补齐策略路径超限数值与 WebUI 结构化通知翻译（BUG / i18n，通知 / 预算）

- **问题**：上一轮「后续想法」记下的预算预警英文正文待查项，排查时发现整条链路共有三处断层：
  - 通知渠道（邮件、Slack、微信、托盘）与桌面系统通知里，`EventBudgetWarning` 与 `EventBudgetBreached` 直接把英文原文（如 `global spend at 85% of daily USD cap`、`task/tsk_xxx daily USD cap reached (5.1000/5.0000)`）塞进正文，中文模式下依然显示英文且渠道通知暴露内部 `task/<id>`。
  - WebUI 通知铃铛 `notifText` 只对旧版无 `key` 的记录调用 `budgetWhy`，新版结构化通知（`key: "budget_breached" | "budget_warning"`）绕过了 `budgetWhy`，直接渲染英文 `{detail}`；且 `budgetWhy` 不识别预算预警文案、无数值超限文案及 Token 预留文案。
  - 策略准入路径 `internal/cost/policy.go` 返回每日金额/Token 超限时漏掉了 `(used/cap)` 数值，导致花费页 `parseBudgetDetail`、任务暂停气泡与运行跳过详情都匹配不到、直接退回英文原文。
- **改法**（只改展示与文案，不改任何预算规则或限制）：
  - `internal/cost/policy.go`：每日金额与 Token 达上限原因补齐 `(%.4f/%.4f)` 与 `(%d/%d)`，与 `cost.go` / `hold.go` 一致。
  - 新增 `internal/app/budget_i18n.go`（`formatBudgetDetail`）与中英文词条（`internal/i18n/locales/{zh-CN,en}.json`），在 `EventToMessage`（渠道与托盘）和 `DesktopNotice`（桌面通知）里按当前语言格式化金额/Token 预警、达上限（含/不含数值旧记录）、预算预留、剩余为 0 等原因，未识别文案回退时把 `task/<id>` 替换为任务名；`m.Params["detail"]` 保留规范原文供 WebUI 按访客语言实时渲染。
  - `internal/webui/src/shell-status.js` 与 `internal/webui/api_errors.go`：`budgetWhy` 与 `parseBudgetDetail` 补齐预算预警（金额/Token，支持任务名含冒号）、无数值旧超限记录及 Token 预留文案；`notifText` 对结构化 `budget_breached` / `budget_warning` 调用 `budgetWhy`，并重新构建 `internal/webui/static/app.js`。
- **测试**：新增 `internal/app/budget_i18n_test.go`（13 组中英文通知与桌面通知用例）、`internal/cost/policy_breach_reason_test.go`（策略路径金额与 Token 超限带数值）、`internal/webui/budget_notif_ui_test.go`（`parseBudgetDetail` 与 node 执行 `budgetWhy` + `notifText` 覆盖结构化与旧版通知）。`gofmt -l`、`scripts/check-i18n.py`、`scripts/build-webui.py --check`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包全部通过）、`go test -race -count=1 ./internal/cost ./internal/webui` 及定向 `-race -count=3 ./internal/app` 全部通过。
- **界面**：WebUI 通知铃铛、花费页预算事件表、运行跳过与暂停提示中的预算预警/超限文案按语言本地化（无布局变更）。
- **灵感**：无。

**心得**：策略路径改写旧逻辑时，错误/原因字符串少了一截 `(used/cap)` 不会让后端单测报错，却会让前端正则解析静默退回英文原文；把规范字符串的前后端解析都纳入跨语言单测能早发现这类断层。

**后续想法**：
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 被省电暂缓的工作流任务（启动前暂缓）没有留下「已跳过」的记录，与排队后暂缓留下 `canceled` 工作流运行不一致，可统一（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。

## 2026-12-25 14:13 Pacific/Honolulu (HST)：被省电暂缓的工作流任务在启动前暂缓时也留下一条「已取消」的工作流运行记录（改进，记录一致性 / 可见性）

- **问题**：上一轮「后续想法」记下的遗留项。定时运行的工作流任务在电池供电下被省电暂缓，有两种时机：工作流启动前（`runTaskWorkflow` 里的 `powerWorkflowHold`）直接返回 `errPowerSaving`，不创建任何记录；入口节点排队后拿到名额时（`workflowNodePowerHold`）则留下一条 `canceled`「workflow stopped: power saving」的工作流运行，节点记「held back to save battery before this node started」。同一种暂缓，前者在任务页的工作流运行历史里完全看不到，用户只能从设置 › 电源的等待列表知道它在等电，补跑之后这次被跳过的定时连痕迹都没有；单技能任务被省电暂缓时则每次都留下 `skipped: power saving` 的运行。
- **改法**（只补记录，不改省电规则、补跑规则，不加任何限制）：
  - `internal/workflow/store.go` 新增 `RecordHeld`：按 `StartWith` 同样的方式取版本、校验、`Prepare` 并生成快照，但直接写入一条已结束的 `canceled` 工作流运行（`finished_at` 为写入时间，`started_at` 为空），所有节点为 `canceled` 并带给定原因；不启动执行器、不做准入、不占用名额。
  - `internal/app/workflow_run.go`：`powerWorkflowHold` 命中后调用 `recordHeldWorkflow` 写入该记录（原因与排队后暂缓一致），写入失败只记日志，暂缓与等待集合不受影响；返回值仍是原来的 `errPowerSaving`，0 重试、0 熔断、0 通知。
- **改前 / 改后**：定时工作流任务在低电量下触发 4 次 cron + 1 次 retry：改前工作流运行记录 0 条；改后 5 条 `canceled`「workflow stopped: power saving」，节点运行 0 条。接电补跑后：改前 1 条（补跑成功）；改后 2 条（暂缓记录 + 补跑成功）。
- **测试**：新增 `internal/app/workflow_power_record_test.go` `TestPowerHeldWorkflowBeforeStartIsRecorded`（记录状态、原因、未开始、节点全部 canceled 且无子运行、无节点运行、无通知、仍在等待集合、补跑后记录保留）。按新记录调整了 `workflow_powersave_test.go` 与 `powersave_schedpause_test.go` 中按工作流运行总数断言的用例，`waitWorkflowRuns` 改为分别指定成功数与总数。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/app ./internal/workflow ./internal/webui`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：无 UI 代码改动；任务页工作流运行列表与工作流执行页会多显示这些已取消记录，原因沿用已有的本地化文案（`wf_task_power` / `wf_not_started_power`）。
- **灵感**：无。

**心得**：同一规则在「开始前」和「拿到名额时」两处执行时，除了判断结果要一致，留下的记录也应一致；否则用户看到的历史取决于当时名额是否空闲。

**后续想法**：
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
- 启动前暂缓的记录 `started_at` 为空，排队后暂缓的记录有 `started_at`；若执行页显示时长，可留意两者差异（待观察）。

## 2026-12-25 18:07 Pacific/Honolulu (HST)：Linux 桌面版不再用旧的电源闸门拦下所有到期定时任务，省电规则与服务端及其他系统一致（BUG，跨平台 / 省电）

- **问题**：桌面壳 `cmd/tidebot-desktop/main.go` 自 2026-10-16 起设置了 `core.Sched.Gate = powerGate(...)`，这是 10-25 核心省电功能（`internal/power` + `powersave.go`）之前的旧钩子。它只在 Linux 上读取 `/sys/class/power_supply`（macOS / Windows 是 TODO 空实现，永远不拦），并且：
  - 不看设置 › 通用 › 电源的模式：选了「不限制」时，Linux 桌面版在电池 < 20% 放电时仍拦下到期任务。
  - 不看任务优先级：「紧急 · 用电池也照常运行」的任务同样被拦。
  - 不区分系统电池与外设电池（蓝牙鼠标、耳机的 `scope=Device`），接了低电量外设的 Linux 台式机也可能被误判。
  - 被拦的任务只是留在「到期」，调度器每轮重查，不留下 `skipped: power saving` 记录，不进入等电源集合，设置页不显示「N 个任务在等电源」，也不按补跑规则（错过的运行 = 跳过、补跑时限）处理；电量回到 20% 以上但仍用电池时就直接运行。
  - 结果是 Linux 桌面版与 Linux 服务端 / 浏览器 WebUI、macOS、Windows 桌面版行为不一致。
- **改法**（不改核心省电规则，不加任何限制）：删掉 `main.go` 里的 `core.Sched.Gate = powerGate(core.Log)`，删除只为它服务的 `cmd/tidebot-desktop/power.go`。所有平台、桌面版与服务端统一由核心省电逻辑在运行拿到名额时判断。调度器的 `Gate` 钩子保留（目前无人设置）。
- **改前 / 改后**（代码路径）：改前 Linux 桌面版到期任务先经过旧闸门，低电量时紧急任务、模式「不限制」的任务都被挡在核心之外且无记录；改后到期任务直接进入核心，按模式与优先级决定是否暂缓，暂缓时留下 skipped 记录、进入等电源集合、接电后按补跑规则补跑一次，与其他平台一致。
- **测试**：`cmd/tidebot-desktop/power_test.go` 删除旧闸门的两个测试，新增 `TestDesktopLeavesSchedulerGateToCore`（桌面壳源码不得再设置 `Sched.Gate`），保留 `TestAutostartLinux`。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/app ./internal/scheduler ./internal/power`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3`（Linux）与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：无 UI 改动。
- **灵感**：无。

**心得**：核心后来补上的统一逻辑，若早期外壳里还有一份更早的同类钩子，会在外壳之前悄悄改变行为；跨平台差异排查时也要看桌面壳、agentd 各自的启动代码。

**后续想法**：
- 等待兄弟节点预算的节点已让出并发名额，运行页仍显示为排队中；可在界面上区分「等待预算」原因（遗留）。
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 最近几次 main 的 CI 只有 macOS 任务因托管 runner 容量不足未被分配而失败（15 分钟后放弃），代码任务均通过；可留意是否持续。

## 2026-12-25 22:05 Pacific/Honolulu (HST)：并行工作流节点等待兄弟节点预算时显示「等待预算」，不再显示「排队中」（改进，可见性 / 工作流 / 预算）

接 2026-12-20 12:07 的遗留项：并行节点等待兄弟节点的每日预算预留时已让出并发名额，运行页仍显示为排队中。

- **问题**：并行工作流（设了每日预算时）节点 B 在 `admitAtStart` 里等兄弟节点 A 释放预算预留，期间通过 `runner.YieldSlot` 让出并发名额，既不在等名额的队列里（`queue_pos` 为 0），运行行仍是 `queued`。于是运行页、运行列表、任务页运行列表和首页「正在运行」都只显示「排队中」，看起来像在等并发名额；工作流执行页的步骤卡片和流程图同样把子运行 `queued` 的步骤显示为「排队中」。用户无法区分「名额满了在排队」和「在等同一工作流的兄弟步骤」。
- **改法**（只改显示，不改准入、预算或调度规则，不加任何限制）：
  - `internal/runner/queue.go`：新增 `YieldSlotFor(reason, wait)`（`YieldSlot` 等价于空原因），`Runner` 记录让出名额、正在无槽位等待的运行及其原因，`QueueWait(runID)` 返回该原因；`internal/runner/runner.go` 在让出后登记、等待结束（含停止 / 退出）后清除。
  - `internal/app/admitstart.go`：兄弟预算等待改用 `YieldSlotFor("budget", …)`。
  - `internal/webui`：新增可选 `Deps.QueueWait`（`app.go` 接入 `Runner.QueueWait`）；运行 DTO 在 `queued` 时带 `queue_wait`（运行详情、运行列表、任务页、`/api/dashboard` 共用）；工作流执行的步骤 DTO 在步骤显示为 `queued` 时按子运行带 `queue_wait`。
  - 前端：`statusPill` 增加第 4 个参数，`queued` 且 `queue_wait === "budget"` 时显示「等待预算」/「Waiting for budget」，说明放在 tooltip；首页「正在运行」列表、工作流执行页步骤状态和工作流执行流程图节点文字同样显示。zh-CN / en 双语。
- **改前 / 改后**：兄弟节点等待预算期间，节点运行与工作流步骤的接口：改前只有 `status: queued`、无 `queue_pos`，界面显示「排队中」；改后带 `queue_wait: "budget"`，界面显示「等待预算」，tooltip 说明在等兄弟步骤释放每日预算预留、不占并发名额。等名额的运行仍显示「排队中 · 第 n 位」，等待结束后 `queue_wait` 清空。
- **测试**：新增 `internal/runner/yield_wait_test.go` `TestQueueWaitReportsYieldReason`（让出期间为 budget、无队列位置，正常恢复与停止后清空）、`internal/app/workflow_budget_wait_reason_test.go` `TestParallelWorkflowSiblingWaitReportsBudgetReason`（真实并行工作流 + 任务每日预算，等待中的节点报告 budget，结束后清空，工作流 succeeded）、`internal/webui/queue_wait_test.go` `TestQueuedRunWaitingForBudgetReason`（详情、列表、dashboard、工作流执行步骤带 queue_wait，等名额的运行不带；前端接线）。按新签名更新 `skiprun_test.go`、`stoprun_test.go`、`workflow_canvas_test.go`、`workflow_skill_gone_test.go` 的源码断言。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/runner ./internal/app ./internal/webui ./internal/workflow`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：有 UI 改动。路由：`#/runs/<节点运行 id>`、`#/runs`、任务页运行列表、`#/`（首页正在运行）、`#/workflow-runs/<id>`（步骤卡片与流程图），状态为并行节点等待兄弟预算期间。
- **灵感**：无。

**心得**：运行状态只有一个 `queued`，但「排队」背后可能是不同的等待原因；把等待原因作为运行时状态从 runner 透出，比在界面上猜（例如没有 queue_pos 就当某种等待）可靠，也不会把重启后遗留的 queued 行误标。

**后续想法**：
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 最近几次 main 的 CI 只有 macOS 任务因托管 runner 容量不足未被分配而失败（15 分钟后放弃），代码任务均通过；可留意是否持续。

## 2026-12-26 02:05 Pacific/Honolulu (HST)：工作流运行记录并显示由什么触发（定时 / 手动 / Webhook 等）（改进，记录一致性 / 可见性）

接 12-08 的后续想法「运行记录可显示由哪个触发器 / 任务触发（工作流运行仍不记录触发任务）」。触发任务已由迁移 048 记录，但「由什么触发」仍没有：节点运行的 `trigger_kind` 一律是 `workflow`，工作流运行本身只在内存里的 `RunInfo.Trigger` 带着触发方式（供暂停、省电、闸门判断），结束后就丢了。于是同一个工作流任务既有定时、又有手动「立即运行」、按钮或 Webhook 触发时，执行页、工作流页的运行历史、任务页的工作流运行列表都看不出某次是定时跑的还是手动跑的；普通运行页一直显示触发方式，两边不一致。

- **改法**（只补记录与显示，不改调度、预算或任何限制）：
  - 迁移 060：`workflow_runs` 新增 `trigger_kind`（默认 `''`）。旧记录里没有任务的是在工作流页手动运行的，回填为 `manual`；旧的任务运行无法得知触发方式，保持 `''`。
  - `internal/workflow/store.go`：`StartWith` 与 `RecordHeld`（启动前被省电暂缓而记下的已取消运行）写入 `StartOptions.Trigger`；工作流页手动运行的 `Start` 记为 `manual`。`GetRun`、`ListRuns`、`ListRunsByTask` 读出为 `Run.Trigger`（JSON `trigger`，为空时不输出），执行页、工作流运行列表、任务的工作流运行列表接口随之带上。
  - 前端：执行页头部和运行历史在任务标签后加一个触发方式标签；任务页概览的工作流运行小列表和任务运行页的工作流运行表格在时间 / 版本后追加「· 定时触发」等。文案复用运行页的 `triggerText`，zh-CN / en 已有；旧记录不显示。
- **改前 / 改后**：改前工作流运行接口没有触发方式，界面只显示任务名；改后任务定时运行返回 `trigger: "cron"`，工作流页手动运行返回 `manual`，启动前暂缓的记录带原触发方式，旧任务运行不带。
- **测试**：新增 `internal/workflow/run_trigger_test.go` `TestWorkflowRunKeepsTrigger`（cron、带空格的 webhook、手动、RecordHeld 的 retry，详情与两个列表一致）、`internal/db/workflow_run_trigger_test.go` `TestWorkflowRunTriggerBackfill`（060 回填）、`internal/webui/workflow_run_trigger_test.go` `TestWorkflowRunTriggerAPI`（执行页、工作流列表、任务列表接口）与 `TestWorkflowRunTriggerUI`（前端接线）。按新接线更新 `workflow_run_task_test.go` 的源码断言，`workflow_answer_same_test.go`、`workflow_run_live_test.go` 的 node 桩补上 `wfRunTrigger`。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：有 UI 改动。路由：`#/workflow-runs/<id>`（执行页头部）、`#/workflows/<id>`（运行历史）、`#/tasks/<id>`（概览的工作流运行小列表）、`#/tasks/<id>/runs`（工作流运行表格）。
- **灵感**：无。

**心得**：一次运行的「起因」（谁触发、怎么触发）如果只放在内存上下文里供判断用，运行结束后就无法回答用户「这次为什么跑了」；起因应当和结果一起落库。

**后续想法**：
- 免打扰卡片「现在在免打扰时段内」胶囊可用 `powerFollow` 模式跟随（遗留）。
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 暂停任务时，其排队中的定时运行会在轮到时跳过；若当场撤出需注意暂停后马上恢复时这次运行本应照跑，暂不改。

## 2026-12-26 06:01 Pacific/Honolulu (HST)：免打扰卡片实时跟随变化，并补齐暂停全部定时 / 免打扰待补跑计数里的排队暂缓与挂起重试任务（BUG / 体验，设置 › 常规 / 调度）

接 2026-12-26 遗留项：免打扰卡片「生效中」胶囊未随时间与变化实时更新，排查时同步发现 `SchedPause.Due` 与 `QuietView.Due` 漏计了排队中被暂缓或重试挂起的任务。

- **问题**：
  - 「暂停全部定时」与「免打扰」的 `Due` 计数（`internal/app/schedpause.go`、`internal/app/quiet.go`）只查 `next_run_at <= now`；但排队等名额时遇上暂停 / 免打扰而被暂缓的任务（`sgate.deferred`）以及被闸门挂起的自动重试（`policyRuns.gated`），其 `next_run_at` 已推进到未来，导致侧栏胶囊、暂停菜单与免打扰胶囊的「待补跑任务数」偏少甚至显示为 0，与首页「接下来 24 小时」及任务列表的暂缓标记矛盾。
  - 「设置 › 常规」的免打扰卡片（`#set-quiet`）只在进页时拉一次 `scheduler.quiet.get`；停留在该页期间跨过免打扰开始 / 结束整点、有任务到期暂缓、或在其他窗口 / CLI 修改免打扰设置时，状态胶囊与开关不会自动更新。
- **改法**（只修正计数与前端实时跟随，不改任何调度、省电或限制规则）：
  - `internal/app/schedpause.go`、`internal/app/quiet.go`：抽出 `schedDueCount(ctx, now)`，合并 `next_run_at <= now`、`sgate.deferred` 与 `policyRuns.gated` 中的任务 ID 去重，并按参数化 SQL 仅计入 `status='active'` 的任务（排除已暂停 / 已删除任务）；`SchedPause` 与 `QuietView` 共用。
  - `internal/webui/src/settings-general.js`：新增共享轮询器 `generalFollow(card, check)`，让省电卡片（`powerFollow`）与免打扰卡片（`quietFollow`）共用页面唯一的 `livePoll` 定时器而不互相覆盖；免打扰卡片在 `/api/rev` 变化（含每分钟翻页）时按需拉取 `scheduler.quiet.get`、更新 SWR 缓存，并在时间输入框聚焦时延后重绘（`liveQuiet`），离开页面或卡片卸载后自动停轮询。重新生成 `internal/webui/static/app.js`。
- **测试**：新增 `internal/app/sched_due_count_test.go` `TestSchedDueCountIncludesHeldQueuedAndGatedRetries`（覆盖过期任务、排队暂缓、挂起重试、重复去重、已暂停/已删除排除，在免打扰与暂停全部定时两种状态下均验证）；`internal/webui/power_follow_test.go` 更新 `TestPowerCardFollows` 并新增 `TestQuietCardFollows`（node 实测省电与免打扰双卡共用 `livePoll` 不互踩、跨时段与 `due` 变化自动重绘、时间输入框聚焦暂缓重绘、离页停轮询与慢响应不劫持）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`、`go test -race -count=1 ./internal/webui`、定向 `-race -count=5`、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 全部通过。
- **界面**：有轻量 UI 行为改动（不改布局与文案，仅使免打扰卡片实时更新）。路由：`#/settings/general`、`#/settings/general/quiet`。
- **灵感**：无。

**心得**：同一页面多个需要实时跟随的卡片不能各自直接调用全局单一 `livePoll`，否则后注册的会停掉先注册的；共享一个页面级轮询器、各自保留独立的 `liveFollow` / `liveQuiet` 守卫即可互不干扰。

**后续想法**：
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 暂停任务时，其排队中的定时运行会在轮到时跳过；若当场撤出需注意暂停后马上恢复时这次运行本应照跑，暂不改。

## 2026-12-26 10:02 Pacific/Honolulu (HST)：删除任务确认框在任务有正在进行的运行时说明「正在进行的运行会跑完」（改进，界面与实际行为对齐）

接 12-17 起多次记下的遗留项「删除确认框可在任务有正在进行的运行时提示『正在进行的运行会跑完，可在运行页停止』」。

- **问题**：删除任务时，已经开始的运行照旧跑完（只有还在排队等名额的运行会被当场撤出，记为「排队期间任务已删除」）。但任务页的删除确认框写着「它将不再运行」，任务列表批量删除写着「它们将不再运行」，用户容易以为删除会立刻停下正在跑的那次，也不会想到可以去运行页停止它。
- **改法**（只改确认框文案，不改删除行为）：
  - `internal/webui/src/page-lifecycle.js` 新增 `confirmTaskDelete(ids, o)`：打开确认框前请求 `/api/runs?status=running&limit=1000`（该筛选同时包含 queued，前端只认 `status === "running"`），所选任务中有正在进行的运行时，在原正文后追加一句「正在进行的运行会跑完,可在运行页停止。」（批量多个任务用「其中正在进行的运行会跑完…」）；没有则文案不变。检查失败时只省略这句，确认框照常打开；检查期间重复点击不会叠出第二个框。仍是应用内确认框，删除仍需输入任务名。
  - 任务页 `#t-del`（`task-detail.js`）与任务列表批量删除（`tasks.js`）改用它。新增 zh-CN / en 词条 `td.del_running`、`tl.del_running`，重新生成 `static/app.js`。
- **测试**：新增 `internal/webui/task_delete_running_test.go` `TestTaskDeleteDialogMentionsRunningRun`（源码接线；node 执行 `confirmTaskDelete`：只有别的任务在跑或本任务只有排队运行时不加句、本任务在跑时加单数句、批量中有一个在跑时加复数句、请求失败时原样打开、重复点击只开一个框）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...` 全部通过，`go test -race -count=1 ./internal/webui` 通过，`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：有 UI 改动（仅删除确认框正文多一句，无布局变更）。路由：`#/tasks/<id>`（任务页删除）、`#/tasks`（列表批量删除）。
- **灵感**：无。

**心得**：运行列表的 `status=running` 筛选实际是「queued + running」一组；拿它判断「正在运行」必须再按行的 `status` 过滤，否则排队中的运行也会被当成正在进行。

**后续想法**：
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 暂停任务时，其排队中的定时运行会在轮到时跳过；若当场撤出需注意暂停后马上恢复时这次运行本应照跑，暂不改。
- 触发方式文案 `triggerText` 只翻译了定时、手动、快速、按钮、会话；自动重试、Webhook、文件变化、插件等触发在运行页与工作流运行上显示为「触发方式：retry / webhook …」，可补齐中英文词条。

## 2026-12-26 14:06 Pacific/Honolulu (HST)：运行页、运行列表与工作流运行上的触发方式补齐中英文（改进，i18n / 可见性）

接上一轮的后续想法。`triggerText` 只翻译了定时、手动、快速、按钮、会话五种触发；自动重试、Webhook、文件变化、插件触发，以及邮件、IM、RSS、网页监控、轮询等插件触发器，还有试运行、技能优化、工作流步骤、依赖检查、AI 生成插件、对照评测、需求整理这些运行，在运行列表副标题、运行页状态卡和 12-26 新增的工作流运行触发标签上都显示成「触发方式：retry」「Trigger: webhook」这样的原始英文代码。运行导出（CSV / JSONL）的「触发方式」列同样只认 8 种，其余原样写出代码。

- **改法**（只改显示文案，不改记录、调度或任何限制）：
  - `internal/webui/src/shell-status.js`：`triggerText` 改为查 `TRIGGER_KEYS` 表，覆盖 tidebot 会写入的 21 种触发；用 `hasOwnProperty` 查表，`constructor`、`__proto__` 这类名字不会被当成已知触发；未知触发仍显示「触发方式：<代码>」。
  - `static/i18n/zh-CN.json`、`en.json`：新增 16 个 `trig.*` 词条（如 `trig.retry`「自动重试」/「Automatic retry」，`trig.webhook`「Webhook 触发」/「Triggered by webhook」），重新生成 `static/app.js`。
  - `internal/webui/runs_export.go`：导出的触发方式标签补上 retry、session、email、im、rss、web_monitor、poll、dry_run、workflow、dependency_check、plugin_ai、skill_set_eval、amend_structure。
- **改前 / 改后**：改前自动重试的运行显示「触发方式：retry」/「Trigger: retry」，Webhook 显示「触发方式：webhook」；改后显示「自动重试」/「Automatic retry」、「Webhook 触发」/「Triggered by webhook」。导出 CSV 中 retry 由 `retry` 变为「自动重试」/「Automatic retry」。
- **测试**：新增 `internal/webui/trigger_text_test.go` `TestTriggerTextNamesEveryTrigger`（21 种触发在 zh-CN / en 都有词条且中文不是原始代码；导出两种语言都有标签；node 执行 `triggerText`：两种语言逐一返回对应词条、未知触发走原回退、原型链上的名字走回退）。改前该测试失败。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/webui` 通过，`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：有 UI 改动（仅文案，无布局变更）。路由：`#/runs`（运行列表副标题）、`#/runs/<id>`（状态卡）、`#/workflow-runs/<id>`、`#/workflows/<id>`、`#/tasks/<id>` 与 `#/tasks/<id>/runs`（工作流运行的触发标签）。截图：`/workspace/tidebot-shots/2026-12-26-1400-trigger-text-zh-CN-graphite.png`、`-en-graphite.png`（1024×655）。
- **灵感**：无。

**心得**：同一份枚举（触发方式）在界面和导出里各有一张翻译表，新增取值时容易只补一处；测试把两张表和词条一起对照同一份清单，能防止再次漏掉。

**后续想法**：
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 暂停任务时，其排队中的定时运行会在轮到时跳过；若当场撤出需注意暂停后马上恢复时这次运行本应照跑，暂不改。
- 运行页状态卡在有目录和权限级别时（`runCtxText` 的 short 模式）不显示触发方式，只在检查器里能看到；若要一眼看出「这次为什么跑了」，可考虑在状态卡补上。

## 2026-12-26 18:02 Pacific/Honolulu (HST)：运行页状态卡在有目录和权限级别时也显示触发方式（改进，可见性 / 运行页）

接上一轮的后续想法。运行页顶部「状态」卡下方的一行用 `runCtxText(r, true)` 的 short 模式：运行没有目录或权限级别时显示触发方式，但只要运行带目录和权限级别（运行对话框发起的运行，以及记录了工作目录与权限级别的任务运行），就只显示「目录名 · 权限级别」，把触发方式丢掉。于是这类运行的状态卡看不出这次是定时、手动、自动重试还是 Webhook 触发的，只能回到运行列表的副标题去看；上一轮补齐的触发方式中英文词条在这里也用不上。

- **改法**（只改显示，不改记录、调度或任何限制）：
  - `internal/webui/src/shell-status.js`：`runCtxText` 去掉 short 参数，有目录和权限级别时一律返回「触发方式 · 目录名 · 权限级别」，与运行列表副标题一致；没有目录或权限级别时仍只返回触发方式。
  - `internal/webui/src/log-view.js`：状态卡改用 `runCtxText(r)`；这一行原来只在有目录时把完整目录路径放进提示，现在提示始终给出这一行的完整文字，有目录时再换行附上完整路径（提示样式支持 `pre-line` 换行）。状态卡较窄，加上触发方式后目录名或权限级别可能被省略号截断，悬停或聚焦即可看到全文。输出仍经 `esc()`。重新生成 `static/app.js`。
- **改前 / 改后**：改前带目录的手动运行状态卡显示「clean-logs · 可修改」，提示为目录路径；改后显示「手动触发 · clean-logs · …」（1024×655 下省略号截断），提示为「手动触发 · clean-logs · 可修改」加一行完整路径。英文由「clean-logs · Can edit」变为「Triggered manually · clean-l…」。
- **测试**：新增 `internal/webui/run_ctx_trigger_test.go` `TestRunStatusCardShowsTrigger`（源码与 `static/app.js` 不再调用 short 模式，状态卡与提示接线正确；node 执行 `runCtxText`：zh-CN / en 下定时、手动、自动重试且带目录和权限级别的运行都带触发方式，Windows 反斜杠路径取目录名正确，无目录或无权限级别时仍只显示触发方式）。`internal/webui/run_dialog_test.go` 的源码断言改为新的函数签名。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/webui` 通过，`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：有 UI 改动（状态卡一行文字与提示，无布局变更）。路由：`#/runs/<id>`（状态卡）。截图：`/workspace/tidebot-shots/2026-12-26-1754-run-status-trigger-zh-CN-graphite.png`、`-en-graphite.png`（1024×655）。
- **灵感**：无。

**心得**：同一个格式化函数为窄位置提供「精简版」时，精简掉的往往是调用方没想到会丢的信息；窄位置更适合显示完整文字再靠省略号和提示兜底，而不是预先删掉其中一段。

**后续想法**：
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 暂停任务时，其排队中的定时运行会在轮到时跳过；若当场撤出需注意暂停后马上恢复时这次运行本应照跑，暂不改。
- 1024 宽时状态卡一行放不下「触发方式 · 目录名 · 权限级别」，权限级别常被截断；若要一眼看到权限级别，可考虑让状态卡的这一行允许两行显示（待评估，涉及统计卡高度）。

## 2026-12-27 02:36 Pacific/Honolulu (HST)：「可修改」运行现在真的能改文件：dontAsk 下预授权 Edit（BUG，权限 / 任务 / 运行对话框 / 会话 / 工作流）

接上一轮留下的探针 `internal/app/zz_probe_test.go`（比较 manual / cron / webhook / rss / web_monitor / poll / plugin 触发时 `runTaskTrigger` 传给 CLI 的参数与模式）。探针结果：默认「可执行命令」的任务在各触发方式下 `run_mode` 都是 exec，都带沙箱设置、都不带 `--restricted`；webhook / plugin 只是在 `--allowedTools` 前面多了外部触发的收紧列表（`guard.ExternalTools`），后面仍追加 `Bash,WebFetch,WebSearch`。用本机 Claude Code 2.1.301 + 本地假 Messages API 实测，手动与 Webhook 的可执行命令运行都能执行 `echo`，所以这不是 bug。但顺着探针实测发现另一个真 bug：

- **问题**：tidebot 的运行都是 `--permission-mode dontAsk --permission-prompts none`。Claude Code 2.1.301 在 dontAsk 下会拒绝没有预授权的 `Edit`（「Permission to use Edit has been denied because Claude Code is running in don't ask mode」，`permission_denials` 里 `reason_type: mode`）。「可执行命令」由 `applyExecSandbox` 预授权 Bash，可以经 shell 改文件；「只读」本来就禁止 Edit；而「可修改」（`--restricted`、没有 Bash、也没有 `--allowedTools Edit`）以及没有 `run_mode` 的老任务（按可修改跑）只能读文件，模型每次 Edit 都被拒，文件一个字也改不了。运行对话框的可修改运行、可修改会话（包括会话里改技能草稿）、可修改工作流节点、任务的可修改运行和试运行都受影响。2026-11-03 的记录写过 dontAsk 下「普通文件照常写」，现在的行为已经不是这样。
- **改法**（只放开「可修改」应有的 Edit，不加限制）：
  - 新增 `internal/app/editmode.go` `allowEditTools`，在 `RunPromptEx` 里非 exec 的分支、`applyExecSandbox` 之后调用：运行带 `--restricted`、没有整体禁止 Edit、任务没有自己的 allowed-tools（策略或规格）时，用 `addAllowed` 给 `--allowedTools` 加上 `Edit`（已有列表就追加，例如会话的 `mcp__tidebot`、外部触发的收紧列表）。
  - 不给「可执行命令」加 Edit：实测不带 `--restricted` 时 Edit 能写工作目录之外的文件，会绕过命令沙箱的写范围；命令运行仍经沙箱里的 shell 改文件。
  - `run_mode` 为空只在任务运行（有 TaskID，且不是 `amend_structure` 辅助分析）时视为老任务的「可修改」；普通提示词的 QuickRun（在 tidebot 数据目录里跑）和辅助分析保持原样。
  - `--restricted` 保留：实测 Edit 写工作目录之外被拒（「--restricted confines the file tools to the working directory」），`--add-dir` 的草稿目录可以写；`CLAUDE.md`、`.claude/settings.json` 仍写不进去。
- **改前 / 改后**（真 Claude Code 2.1.301 + 假 Messages API，用 tidebot 实际传给 CLI 的参数）：可修改任务手动运行，改前 Edit 新建 `probe.txt` 被拒、目录为空；改后 `probe.txt` 写入成功。Webhook 触发的可修改任务同样由被拒变为写入成功。只读、可执行命令的参数不变。
- **测试**：新增 `internal/app/editmode_test.go`：`TestEditRunsMayEditFiles`（edit 的 manual / cron / webhook / plugin、老任务的 manual / webhook 都预授权 Edit 且保留 `--restricted`；read 不预授权且仍禁止 Edit；exec 不预授权）、`TestEditRunKeepsTaskAllowedTools`（规格或策略里声明了 allowed-tools 的任务列表不变）、`TestEditModeRunDialogAndSession`（运行对话框可修改运行、可修改会话轮次预授权 Edit 且保留 `mcp__tidebot`；会话切到只读后不再预授权；无模式的临时运行不变）。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...` 全部通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：无 UI 改动。
- **灵感**：无。探针的思路是把各触发方式实际传给 CLI 的参数逐一打出来对比。
- **探针文件**：`internal/app/zz_probe_test.go` 已删除，未提交。

**心得**：参数里「没有禁止」不等于「允许」。dontAsk 这类默认拒绝的模式要看有没有显式预授权；mock CLI 不执行权限判断，只比对参数的测试发现不了这类问题，权限相关的改动要用真 Claude Code 加假 Messages API 实测一次。

**后续想法**：
- 「可执行命令」运行里 Edit 没有预授权，模型用 Edit 改文件会被拒，只能改用 shell；若要放开，需要先确认 Edit 的写范围能限制在工作目录内（例如保留 `--restricted` 或用 deny 规则限定路径），否则会绕过沙箱写范围（待评估）。
- 外部触发（webhook / plugin）的收紧工具列表在可执行命令下被后续追加的 Bash 覆盖，在可修改下现在也追加了 Edit；这个列表是否还符合「先不设限」，待评估，不在本轮改。
- 依赖检查对「可修改」下的 Edit 仍显示「尚未核实」，可以像可执行命令的 Bash 一样报告为可用（待做）。

## 2026-12-27 06:09 Pacific/Honolulu (HST)：依赖检查把「可修改」下的 Edit 报告为可用（改进，业务逻辑与实际行为对齐 / 依赖检查）

接上一轮的后续想法「依赖检查对『可修改』下的 Edit 仍显示『尚未核实』，可以像可执行命令的 Bash 一样报告为可用」。

- **问题**：上一轮让「可修改」运行（以及没有 `run_mode` 的老任务）由 `allowEditTools` 预授权 Edit。但依赖检查的 `checkTool` 只把可执行命令下 `execRunTools` 里的工具判为可用，Edit 在可修改下仍显示「尚未核实 / Unchecked」，声明需要 Edit 的技能在可修改下拿不到「已发现」，与运行实际行为不一致。
- **改法**（只改依赖检查的判定，不改运行参数或任何限制）：
  - `internal/app/preflight.go` 新增 `editRun()`：目标是可修改——运行对话框 / 工作流（草稿或已保存）的画像为 `edit`；任务表单草稿（`execution=task`）所选级别为 `edit`（没选时表单按 `edit` 保存）；已保存的提示词任务（含运行该任务的按钮）保存的 `run_mode` 为 `edit` 或 `""`（三档之前保存的老任务，按可修改运行）。画像须带 `--restricted`，且目标没有自己的允许工具列表（与 `allowEditTools` 一致：有自己列表的任务保持原列表，不预授权 Edit）。
  - `checkTool` 在 deny 规则之后、任务策略预授权之前：`editRun()` 且工具为 Edit 时返回 `present`，依据为新词条 `dep.txt.dep_ev_tool_edit_mode`（zh-CN「可修改模式已预授权 Edit：--restricted 把它限制在工作目录内，仍受保护规则约束」/ en `A "Can edit" run pre-authorizes Edit; …`）。
  - `internal/app/dependency_check.go`：收集器记下已保存提示词任务的 `run_mode`（工作流任务按工作流级别，不记），供按钮 / 任务页的检查使用。
  - Write、Read 等其它工具照旧；只读的 deny 规则仍优先；可执行命令不变。
- **改前 / 改后**（探针，声明 Edit / Write / Bash 的技能）：运行对话框可修改、任务表单可修改、任务表单未选级别、已保存的可修改任务、已保存的老任务：Edit 由 `unchecked` 变为 `present`；可修改且自带允许工具 `[Read]` 的任务仍 `unchecked`，自带 `[Edit]` 的仍按策略 `present`；只读运行仍 `blocked`，可执行命令仍 `unchecked`。
- **测试**：新增 `internal/app/dependency_edit_tools_test.go` `TestDependencyEditModeEditAvailable`（上述目标 Edit 为 present 且依据为新词条、Write 仍 unchecked；只读、可执行命令、自带允许工具、工作流草稿只读 / 可执行命令不变），关掉新判定时 6 处失败。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...` 全部通过，`go test -race -count=1 ./internal/webui` 通过，`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：有 UI 改动（仅依赖检查结果文字，无布局变更）。路由：任务编辑表单的「检查依赖」抽屉等依赖检查入口。截图：`/workspace/tidebot-shots/2026-12-27-0600-dep-edit-mode-zh-CN-graphite.png`、`-en-graphite.png`（1024×655，无横向滚动，无页面错误）。
- **灵感**：沿用 2026-11-24 那轮的思路（kubernetes/kubectl `pkg/cmd/auth/cani.go`：以真正授权的规则回答能不能用），检查端读运行端实际加工具的规则。

**心得**：运行端放开一个工具后，依赖检查这类「预判」要同步跟上；判断条件（`--restricted`、任务自带允许工具、老任务的空 `run_mode`）要逐条对照运行端的函数，否则会出现检查说可用而运行被拒，或反过来。

**后续想法**：
- 任务表单和任务页检查只读任务时，画像为 `task` 且没有 deny 列表，Edit / Write / Bash 显示「尚未核实」而不是「被阻止」（运行对话框的只读运行会显示被阻止）；可以按任务的只读级别补上 `readOnlyDeny`（待做）。
- 「可执行命令」运行里 Edit 没有预授权，模型用 Edit 改文件会被拒，只能改用 shell；若要放开，需要先确认 Edit 的写范围能限制在工作目录内（待评估）。
- 外部触发（webhook / plugin）的收紧工具列表在可执行命令下被后续追加的 Bash 覆盖，在可修改下也追加了 Edit；这个列表是否还符合「先不设限」，待评估。

## 2026-12-27 10:06 Pacific/Honolulu (HST)：依赖检查把只读任务的 Edit / Write / Bash 报告为「被阻止」（改进，业务逻辑与实际行为对齐 / 依赖检查）

接上一轮的后续想法「任务表单和任务页检查只读任务时，画像为 task 且没有 deny 列表，Edit / Write / Bash 显示『尚未核实』而不是『被阻止』，可按任务只读级别补上 readOnlyDeny」。

- **问题**：只读任务的运行和试运行都会加上 `--disallowedTools` 的 `readOnlyDeny`（Edit、Write、MultiEdit、NotebookEdit、Bash、PowerShell），且 `--disallowedTools` 优先于任何允许。但依赖检查里任务表单草稿（`execution=task`）、已保存的提示词任务和运行该任务的按钮，画像都是 `task` 且 deny 列表为空，所以声明这些工具的技能只显示「尚未核实 / Unchecked」，Read 也显示「尚未核实」；只读任务若自带允许工具 `[Bash]`，Bash 甚至显示「已发现」，与运行实际被拒相反。运行对话框和工作流的只读检查本来就会显示「被阻止」。
- **改法**（只改依赖检查的判定与显示，不改运行参数或任何限制）：
  - `internal/app/preflight.go`：任务表单草稿所选级别为 `read` 时，画像带上 `readOnlyDeny`。
  - `internal/app/dependency_check.go`：已保存的提示词任务（含运行它的按钮）保存的 `run_mode` 为 `read` 时，画像带上 `readOnlyDeny`；工作流任务仍按工作流自己的级别。
  - `checkTool`：deny 规则先判，所以只读任务自带的允许工具也显示被阻止；画像为 `task` 时依据文字写 `read`，与运行对话框一致（「目标运行模式 read 通过 --disallowedTools 禁止 …」）。新增 `readOnlyTask()`，让只读任务的 Read / Glob / Grep 与只读运行一样报告为可用。
  - 检查结果的「本次运行环境」同时列出「明确禁止的工具」。可修改、可执行命令、没有 `run_mode` 的老任务（按可修改运行）不变。
- **改前 / 改后**（探针，声明 Edit / Write / Bash / Read 的技能）：任务表单只读、编辑已保存只读任务的表单、已保存的只读任务：Edit / Write / Bash 由 `unchecked` 变为 `blocked`，Read 由 `unchecked` 变为 `present`；自带 `[Bash]` 的只读任务 Bash 由 `present` 变为 `blocked`。运行对话框只读仍 `blocked`，可修改任务 Edit 仍 `present`。
- **测试**：新增 `internal/app/dependency_readonly_task_test.go` `TestDependencyReadOnlyTaskToolsBlocked`（任务表单只读、编辑只读任务的表单、表单只读且自带允许工具、已保存只读任务、自带 `[Bash]` 的只读任务、运行只读任务的按钮：Edit / Write / Bash 为 blocked 且依据为 read 的 deny 文字，Read 为 present，画像列出 deny；表单可修改 / 未选级别 / 把只读任务改回可修改、表单可执行命令、已保存可修改 / 老任务 / 可执行命令不变；只读工作流草稿不变）。去掉修复后该测试有多处失败。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...` 全部通过，`go test -race -count=1 ./internal/app ./internal/webui` 通过，`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c ./internal/app` 通过。
- **界面**：有 UI 改动（仅依赖检查结果文字与禁止工具列表，无布局变更）。路由：任务页 `#/tasks/<id>` 的「检查依赖」抽屉、任务编辑表单的「检查依赖」。截图：`/workspace/tidebot-shots/2026-12-27-0950-dep-readonly-task-zh-CN-graphite.png`、`-en-graphite.png`（1024×655，石墨主题；潮汐、午夜主题也核对过，无横向滚动，无页面错误）。
- **灵感**：沿用前两轮的思路（kubernetes/kubectl `pkg/cmd/auth/cani.go`：以真正授权的规则回答能不能用），检查端读运行端实际加的 deny 规则。

**心得**：同一个运行级别在不同入口会落到不同的画像（运行对话框是 `read`，任务是 `task`），按级别补判定时要把每个入口的画像和级别来源（表单所选、已保存的 `run_mode`、按钮指向的任务）逐个对上；deny 优先于 allow 的顺序也要在检查端保持一致。

**后续想法**：
- 「可执行命令」运行里 Edit 没有预授权，模型用 Edit 改文件会被拒，只能改用 shell；若要放开，需要先确认 Edit 的写范围能限制在工作目录内（待评估）。
- 外部触发（webhook / plugin）的收紧工具列表在可执行命令下被后续追加的 Bash 覆盖，在可修改下也追加了 Edit；这个列表是否还符合「先不设限」，待评估。
- 依赖检查结果里「本次运行环境」的权限对任务一律显示「定时任务策略」，看不出该任务是只读、可修改还是可执行命令；可在旁边补上任务的级别（待评估，界面小改）。

## 2026-12-27 14:20 Pacific/Honolulu (HST)：「可执行命令」运行可以用 Edit 改工作目录内的文件，且改不到目录外（BUG，权限 / 任务 / 运行对话框 / 会话 / 工作流）

接前几轮的后续想法「『可执行命令』运行里 Edit 没有预授权，模型用 Edit 改文件会被拒，只能改用 shell；若要放开，需要先确认 Edit 的写范围能限制在工作目录内」。

- **问题**：tidebot 的运行都是 `--permission-mode dontAsk --permission-prompts none`。默认的「可执行命令」运行由 `applyExecSandbox` 预授权 Bash、WebFetch、WebSearch，但没有 Edit。用本机 Claude Code 2.1.301 + 本地假 Messages API，按 tidebot 实际传给 CLI 的参数实测：模型调用 Edit 新建或修改工作目录里的文件，都被拒（「Permission to use Edit has been denied because Claude Code is running in don't ask mode」）。技能说明或模型习惯用 Edit 改文件时，这一步失败，只能绕去用 shell，白白多走几轮；「可修改」运行上一轮已经能用 Edit，默认的「可执行命令」反而不能，和「先不设限」不一致。
- **为什么不能直接加裸的 `Edit`**：命令运行去掉了 `--restricted`。实测给 `--allowedTools` 加上裸 `Edit` 后，Edit 能写工作目录之外的文件（`/tmp/.../o.txt` 写入成功），会绕过命令沙箱的写范围（Edit 工具不经过 bwrap / Seatbelt）。
- **改法**（只放开工作目录内的 Edit，不加限制）：
  - 新增 `internal/app/execedit.go`：`applyExecSandbox` 之后调用 `allowExecEditTools`，对 `runWriteDirs`（工作目录和 `--add-dir` 目录，与沙箱可写范围一致，包括会话的技能草稿目录）各加一条路径规则 `Edit(//<目录>/**)`。目录先 `EvalSymlinks`。
  - 实测路径规则按解析后的真实路径匹配：目录内、子目录、`sub/../x` 可以写；目录外、经目录内符号链接指到外面、`..` 跳出都被拒；`CLAUDE.md`、`.claude/settings.json` 仍被 agent 配置 deny 规则拦住。`--disallowedTools` 里整体禁止 Edit 时不加。
  - 目录名含 `*`、`?`、`[` 时不能写成字面模式：实测 `*` 和 `?` 会当通配符，`/tmp/probe-star*` 的规则让 Edit 写进了 `/tmp/probe-starXY`；`[` 则匹配不上。这类目录（以及含反斜杠、逗号、`)`、换行的）不加规则，Edit 维持原来的拒绝，不放宽范围。
  - Windows 路径按 Claude Code 文档转成 POSIX 形式（`C:\Users\me` → `//c/Users/me`）；UNC 路径不加规则。Windows 上未实测。
  - 依赖检查：`checkTool` 对可执行命令目标的 Edit 报告「已发现」，依据为新词条 `dep.txt.dep_ev_tool_exec_edit`（zh-CN「可执行命令模式已预授权 Edit，仅限工作目录和附加目录内，仍受保护规则约束」/ en `A command run pre-authorizes Edit inside its working folder and added folders only; protection rules still apply`）；目标目录名含上述字符时仍为「尚未核实」。
- **改前 / 改后**（真 Claude Code 2.1.301 + 假 Messages API，用 tidebot 实际传给 CLI 的参数）：可执行命令任务手动运行，Edit 在工作目录新建 `new.txt`：改前被拒、目录为空；改后写入成功。子目录写入成功。目录外、符号链接逃逸：改前改后都被拒。`CLAUDE.md` 与 `.claude/settings.json` 改后仍被拒。Bash `echo` 照常。
- **测试**：新增 `internal/app/execedit_test.go`：`TestEditPathRule`（规则格式、glob 字符目录不加规则）、`TestExecRunsMayEditInWorkingFolder`（exec 的 manual / cron / webhook / plugin 都带工作目录的路径规则、没有裸 Edit、没有 `--restricted`、命令工具仍在；只读不加规则且仍禁止 Edit；glob 目录不加；`--add-dir` 目录另有一条规则）。`dependency_edit_tools_test.go`、`dependency_readonly_task_test.go` 中可执行命令目标的 Edit 期望由 unchecked 改为 present。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`scripts/check-i18n.py`、`scripts/build-webui.py --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：依赖检查结果文字变化，无布局变更。路由：任务页 `#/tasks/<id>` 的「检查依赖」抽屉。截图：`/workspace/tidebot-shots/2026-12-27-exec-edit-dep-zh-CN-graphite.png`、`-zh-CN-tide.png`、`-zh-CN-midnight.png`、`-en-graphite.png`（1024×655，无横向滚动，无页面错误）。
- **借鉴**：Claude Code 权限文档「Configure permissions」的路径写法（`//path` 为文件系统根起的绝对路径，Windows 路径匹配前转成 POSIX 形式）；只借规则语义。

**心得**：放开一个工具前要先看它的写范围由谁限制。「可修改」靠 `--restricted`，「可执行命令」没有它，所以要用路径规则代替；路径规则本身是 glob，目录名里的通配符会悄悄放宽范围，生成规则前要排除这些字符。

**后续想法**：
- 外部触发（webhook / plugin）的收紧工具列表在可执行命令下被后续追加的 Bash 覆盖；实测外部触发与手动触发提供给模型的工具相同（Edit / Read / Bash），这个列表目前不起收紧作用，是否保留待评估。
- 依赖检查结果里「本次运行环境」的权限对任务一律显示「定时任务策略」，看不出该任务是只读、可修改还是可执行命令；可在旁边补上任务的级别（待评估，界面小改）。
- 目录名含 `*`、`?`、`[` 的工作目录里 Edit 仍被拒；若 Claude Code 以后支持转义，可再放开。

## 2026-12-27 22:08 Pacific/Honolulu (HST)：依赖检查「本次运行环境」在「定时任务策略」旁显示任务的权限级别（改进，可见性 / 依赖检查）

接上一轮的后续想法「依赖检查结果里『本次运行环境』的权限对任务一律显示『定时任务策略』，看不出该任务是只读、可修改还是可执行命令；可在旁边补上任务的级别」。上一轮定时优化被中断：开始时 `git status` 只有未跟踪的构建产物 `cmd/tidebot-desktop/tidebot-desktop`，没有本地未推送提交，也没有 rebase 残留，无需处理。

- **问题**：依赖检查的运行画像对提示词任务（任务页、任务表单草稿、编辑已保存任务的表单、运行该任务的按钮）一律记为 `mode: "task"`，抽屉「本次运行环境 › 权限」因此只显示「定时任务策略 / Task policy」。前几轮已经让只读任务的 Edit / Write / Bash 显示「被阻止」、可修改和可执行命令任务的 Edit 显示「已发现」，但顶部的权限一栏仍看不出这个任务按哪一档运行，用户要对照下面逐条依赖才能推断。
- **改法**（只补显示，不改检查结论，不加任何限制）：
  - `internal/webui/dependency_check.go`：`DependencyRuntimeProfile` 新增可选字段 `task_level`（read / edit / exec），`mode` 保持 `"task"`，依赖判定逻辑不变。
  - `internal/app/dependency_check.go`：收集结束前调用 `markTaskLevel`。画像仍为 `task` 时：任务表单草稿取表单所选级别（没选时表单按 `edit` 保存，记为 edit）；已保存任务和运行该任务的按钮取已保存的 `run_mode`（`""` 为三档之前的老任务，按可修改运行，记为 edit）。工作流任务的画像已换成工作流自己的级别，不写 `task_level`；任务读不到或没有规格时不写。
  - `internal/webui/src/compositions-workflows.js`：新增 `depModeText(p)`，`mode` 为 `task` 且 `task_level` 是 read / edit / exec 时，在原文字后追加「 · 」和运行页同一套级别词条（`rn.read` / `rn.edit` / `rn.exec`：只读 / 可修改 / 可执行命令，Read-only / Can edit / Run commands），经 `esc()` 输出；其他画像不变。重新生成 `internal/webui/static/app.js`。没有新增词条。
- **改前 / 改后**（演示实例，1024×655）：可执行命令任务「Exec Report」的检查抽屉，改前「权限：定时任务策略」，改后「权限：定时任务策略 · 可执行命令」；可修改任务「Daily Report」英文界面改后「Permission: Task policy · Can edit」。
- **测试**：新增 `internal/app/dependency_task_level_test.go` `TestDependencyTaskLevelShown`（表单只读 / 可修改 / 未选 / 可执行命令、编辑已保存只读任务但表单选可执行命令、已保存只读 / 老任务 / 可执行命令、运行只读任务的按钮得到对应级别；运行对话框可执行命令与只读工作流草稿不带级别）；新增 `internal/webui/dependency_task_level_test.go` `TestDependencyTaskLevelInPage`（node 下渲染中英文、无级别与非法级别不追加、非任务画像不受 `task_level` 影响）。`gofmt -l`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`、`go test -race -count=1 ./internal/app ./internal/webui`、`scripts/check-i18n.py`、`scripts/build-webui.py --check`、`node --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go test -c` 通过。
- **界面**：依赖检查抽屉「本次运行环境」权限一栏文字变化，无布局变更。路由：任务页 `#/tasks/<id>` 的「检查依赖」抽屉。截图：`/workspace/tidebot-shots/2026-12-27-dep-task-level-zh-CN-graphite.png`、`-zh-CN-tide.png`、`-zh-CN-midnight.png`、`-en-graphite.png`、`-exec-en-midnight.png`（1024×655，无横向滚动，无页面错误）。
- **借鉴**：无。

**心得**：画像里的 `mode` 同时被依赖判定当作分类用（`"task"` 表示「按任务策略」），要展示更多信息时另加字段，比改 `mode` 的取值安全，旧的判定分支不用动。

**后续想法**：
- 外部触发（webhook / plugin）的收紧工具列表在可执行命令下被后续追加的 Bash 覆盖；实测外部触发与手动触发提供给模型的工具相同，这个列表目前不起收紧作用，是否保留待评估。
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 1024 宽时运行页状态卡一行放不下「触发方式 · 目录名 · 权限级别」，权限级别常被截断（tooltip 有完整文字）；可考虑允许两行显示（待评估）。

## 2026-12-28 02:05 Pacific/Honolulu (HST)：运行页状态卡分两行显示触发方式、权限级别和目录，1024 宽时权限级别不再被截断（改进，可见性 / 运行页）

接上一轮的后续想法「1024 宽时运行页状态卡一行放不下『触发方式 · 目录名 · 权限级别』，权限级别常被截断（tooltip 有完整文字）；可考虑允许两行显示」。

- **问题**：12-26 让运行页状态卡在有目录和权限级别时也显示触发方式，文字为「触发方式 · 目录名 · 权限级别」一行，超出部分省略。1024×655 下状态卡是四列之一，文字可用宽度约 168px；演示数据里英文显示「Triggered manually · backu…」，中文显示「手动触发 · backup-sync-…」，权限级别完全看不到，目录名也只剩开头几个字母，要悬停看提示才知道。
- **改法**（只改状态卡的排版，运行列表副标题和提示文字不变，不加任何限制）：
  - `internal/webui/src/shell-status.js`：新增 `runCtxCardHtml(r)`。运行有目录和权限级别时输出两行：第一行触发方式，第二行「权限级别 · 目录名」，目录名单独放在可省略的 `span.ell` 里，权限级别 `flex: none` 不收缩；没有目录或级别的运行（如快速运行）仍是原来的一行。提示仍是完整的 `runCtxText(r)`，有目录时再加完整路径。目录名、触发方式和级别都经 `esc()`。
  - `internal/webui/src/log-view.js`：状态卡改用 `runCtxCardHtml(r)`。
  - `internal/webui/src/styles.css`：新增 `.rw-ctx` 相关规则，纵向排列两行，第二行用 flex，只有目录名省略。重新生成 `static/app.js`、`static/styles.css`。没有新增词条。
- **改前 / 改后**（演示实例，1024×655）：「Backup & sync workspace」的手动运行，改前英文「Triggered manually · backu…」、中文「手动触发 · backup-sync-…」；改后英文两行「Triggered manually」/「Can edit · backup-sync-work…」，中文「手动触发」/「可修改 · backup-sync-wo…」，权限级别完整可见。状态卡高度由 105px 变为 126px（英文）、107px 变为 128px（中文），四张卡一起变高；没有目录的快速运行仍为 107px 一行。石墨、潮汐（打开检查器）、午夜三种主题均正常，无横向滚动，无页面错误。
- **测试**：新增 `internal/webui/run_status_card_lines_test.go` `TestRunStatusCardTwoLines`（node 执行 `runCtxCardHtml`：中英文下手动 / 网页监控 / 定时运行输出两行且级别在目录前，Windows 路径取目录名，未知级别按只读；快速运行、无目录、无级别的运行保持一行；目录名中的 HTML 被转义；CSS 规则存在）。`run_ctx_trigger_test.go` 的状态卡断言改为检查 `runCtxCardHtml(r)` 和提示文字。`gofmt -l`、`go build ./...`、`go vet ./...`（含 windows、darwin/arm64）、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/webui`、`scripts/check-i18n.py`、`scripts/build-webui.py --check`、`node --check` 通过；桌面模块 `go vet -tags gtk3 && go test -tags gtk3 -count=1 && go build -tags gtk3` 与 `GOOS=windows go vet ./...`、`GOOS=windows go test -c` 通过。
- **界面**：运行页 `#/runs/<id>` 状态卡。截图：`/workspace/tidebot-shots/2026-12-28-run-status-card-lines-zh-CN-graphite.png`、`-en-graphite.png`、`-zh-CN-midnight.png`、`-en-tide-inspector.png`，改前 `-before-en-graphite.png`（1024×655）。
- **借鉴**：无。

**心得**：一行里几段信息按重要性排列时，省略号总是从最不重要的一端开始截，但排在最后的不一定最不重要；把必须看到的一段放在会被截断的一段前面，比单纯允许换行更可靠。

**后续想法**：
- 外部触发（webhook / plugin）的收紧工具列表在可执行命令下被后续追加的 Bash 覆盖；本轮用本机 Claude Code 2.1.301 实测，可修改和只读下手动与 Webhook 提供给模型的工具也相同（可修改为 Edit / Read，只读为 Read），这个列表目前不起收紧作用，是否保留待评估。
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 英文下较长的触发方式（如「Triggered by web monitor」，约 147px）在 168px 内能放下；若以后窗口更窄或字号更大，第一行也会省略，提示里仍有完整文字。

## 2027-01-01 02:01 Pacific/Honolulu (HST)：停止工作流或退出 tidebot 时，节点运行记录具体停止原因并翻译旧的取消记录（修复，工作流 / 国际化）

完成上一轮被中断的未提交改动。

- **问题**：用户停止整个工作流时，工作流以 `workflow.ErrCanceled` 取消正在运行和排队的节点；tidebot 退出时以 `workflow.ErrInterrupted` 取消。runner 只识别自己的 `ErrStoppedByUser` 和 `ErrShuttingDown`，所以这些节点运行都记成通用的 `run canceled`，WebUI 原样显示英文。单独停止一次运行则会显示「已手动停止」或退出原因。
- **改法**（不加任何限制）：
  - `internal/runner/runner.go`：`finishUnstarted` 和 `endedByContext` 把 `workflow.ErrCanceled` 记为 `stopped: by user`，把 `workflow.ErrInterrupted` 记为退出时停止。runner 引用 workflow 不会形成循环引用，workflow 不依赖 runner。
  - `internal/workflow/store.go`、`internal/app/workflow_run.go`：工作流任务到达时限或调用方上下文结束时，原来也调用 `Workflows.Stop`。现改用 `StopWithCaller`，工作流本身的记录不变，节点运行仍记通用取消，不会误显示为用户手动停止。
  - `internal/webui/errinfo.go`：扩展 `run_stopped`、`run_quit` 的匹配，兼容节点错误在 `": "` 后附带原因的形式；新增 `run_canceled` 翻译旧记录。合并到原有代码条目中，避免重复错误代码。
  - `internal/webui/src/shell-status.js` 和 zh-CN / en 词条：新增 `wfe.run_canceled`、`rd.err_canceled`，重新生成 `static/app.js`。`run canceled` 也可能出现在非工作流运行中，因此使用通用译文。
- **改前 / 改后**：用户停止工作流后，节点运行改前记录 `run canceled`，中文界面显示 `run canceled`；改后记录 `stopped: by user`，显示「已手动停止。」/「Stopped by you.」。退出时改后显示「已停止：tidebot 退出时这次运行还没结束。…」。旧的 `run canceled` 记录显示「已取消。」/「Canceled.」。
- **测试**：新增 `internal/runner/workflow_cancel_test.go` `TestWorkflowCausesEndUnstartedAndRunningRuns`；新增 `internal/app/workflow_node_stop_message_test.go`（串行、并行、排队节点被停止，退出，调用方取消和截止时间）；新增 `internal/webui/workflow_node_cancel_text_test.go`（错误映射，以及 node 下执行源码和打包后的 `runErr`，覆盖中英文和不相关文本）。`gofmt -l`、`go vet ./...`、`go test ./...`（48 个包 ok，含 node 执行的界面测试）、windows 和 darwin/arm64 的相关包 `go vet`、`scripts/check-i18n.py`、`scripts/build-webui.py --check`、`node --check` 通过。
- **界面**：运行页 `#/runs/<id>` 和工作流执行页的取消原因文字，无布局变更。
- **借鉴**：无。

**心得**：同一个取消原因可能被多条路径复用。把 `workflow.ErrCanceled` 解释为「用户停止」之前，要核对所有调用 `Stop` 的地方，其中任务超时和调用方取消也会走到这里。

**后续想法**：
- 外部触发（webhook / plugin）的收紧工具列表在可执行命令下被后续追加的 Bash 覆盖；这个列表目前不起收紧作用，是否保留待评估。
- 调度器 `Gate` 钩子已无使用者，若以后不需要可连同注释一起清理（待评估）。
- 工作流任务超时后，工作流本身仍记录为 `canceled: workflow stopped by user`，可考虑让工作流这一层也区分超时（待评估）。

## 2027-01-01 05:55 Pacific/Honolulu (HST)：供应商检测与模型列表只跟随同源重定向（修复，安全 / 供应商）

- **问题**：供应商能力检测（probeProvider）和获取模型列表（fetchModels）共用 providerTestClient，使用 Go 默认的重定向行为。Go 只在跨域时移除 Authorization、Cookie 等少数请求头，自定义的 x-api-key 仍会转发给其他主机；307 / 308 还会转发请求体。Bearer 令牌在同一主机的不同端口、子域名或 HTTPS 降级到 HTTP 时也不会被移除。
- **改法**：新增 internal/app/provider_redirect.go，供应商检测与模型列表的客户端只跟随与配置的 Base URL 同源（协议、主机、端口相同，默认端口视为等价）的重定向，并保留最多 10 次重定向。其他重定向在发送下一个请求前报错，提示把 Base URL 改为最终地址。其他用途的 netproxy 客户端不受影响，运行任务没有新增限制。
- **改前 / 改后**：改前调用链可把携带 x-api-key 的请求带到另一个源；改后跨源重定向不会发出请求，同源重定向照常成功并保留认证。若用户填写的 HTTP 地址会跳转到 HTTPS，需要直接填写 HTTPS 地址。
- **测试**：新增 internal/app/provider_redirect_test.go（两种认证方式 × 301 / 302 / 303 / 307 / 308，同源与跨源的模型列表和能力检测，HTTPS 降级、端口、子域名、IPv6 及重定向循环）。go test -race -count=1 ./internal/app -run 'TestProviderRedirect|TestProbeProvider|TestListModels|Test.*Provider'、go test -count=1 ./...（48 个包 ok）、go vet ./internal/app ./internal/netproxy、windows 和 darwin/arm64 的 internal/app go vet 通过。
- **界面**：无变更。
- **借鉴**：无。项目内 freepool 网关原本就不跟随重定向。

**心得**：发送认证请求时不能只依赖 net/http 默认的敏感请求头处理；自定义认证头和请求体需要由客户端自己限制重定向范围。

**后续想法**：
- 通知发送（internal/notify/notify.go 的 postJSON）可能携带通知内容或 webhook 地址中的密钥，可检查其重定向是否也需要限制到同源。
- 工作流任务超时后，工作流本身仍记录为 canceled: workflow stopped by user，可考虑让工作流这一层也区分超时（待评估）。

## 2027-01-01 09:58 Pacific/Honolulu (HST)：通知与官方 IM 插件只跟随同源重定向，避免泄露通知内容和密钥（修复，安全 / 通知）

接上一轮的后续想法「通知发送（internal/notify/notify.go 的 postJSON）可能携带通知内容或 webhook 地址中的密钥，可检查其重定向是否也需要限制到同源」。

- **问题**：通用 Webhook、飞书、钉钉、企业微信和 Telegram 通知共用的 postJSON 使用 Go 默认重定向。Go 跟随重定向时会把上一个地址写入 Referer，Telegram 的机器人令牌在路径中，钉钉、企业微信的密钥在查询参数中；307 / 308 还会转发通知内容。同一主机不同端口或子域名仍可能收到 Authorization。官方企业微信 / 钉钉插件虽在发送前检查主机，发送和获取企业微信令牌时同样会跟随跨源重定向。
- **改法**：新增 internal/notify/redirect.go 和 internal/plugin/official/im_redirect.go，每次发送使用客户端副本，只跟随协议、主机、端口都相同的重定向（默认端口视为等价），保留最多 10 次的限制和客户端原有的重定向策略。用户原本在通知地址中配置的用户名和密码可在同源相对重定向中继续使用。共享客户端、代理设置、插件的 RSS 和网页监控不受影响，运行任务没有新增限制。通知被拒绝时记录不含地址的固定错误，WebUI 用中英文显示并提示改为最终地址，重新生成 static/app.js。
- **改前 / 改后**：本地测试中，5 种通知渠道 × 5 种重定向状态码共 25 组，每组测试直接跨源和经同源再跨源两次重定向，改前另一源共收到 50 个请求，改后为 0；官方 IM 插件 4 条路径改前另一源收到 4 个请求，改后为 0。同源重定向仍然成功。若用户配置的 HTTP 通知地址会跳转到 HTTPS，需要直接填写 HTTPS 地址。
- **测试**：新增 internal/notify/redirect_test.go（5 种渠道、301 / 302 / 303 / 307 / 308、同源与跨源、多跳、HTTPS 降级、默认端口、子域名、IPv6、地址内凭据、循环及自定义客户端策略）、internal/plugin/official/im_redirect_test.go（企业微信、钉钉、企业微信应用获取令牌和发送）、internal/webui/notify_redirect_text_test.go（源码和打包脚本中的中英文错误提示）。跨源测试改前失败。gofmt -l、go test -race -count=1 ./internal/notify ./internal/plugin/official、go test -count=1 ./...（48 个包 ok）、go vet ./internal/notify ./internal/plugin/official ./internal/webui（含 windows、darwin/arm64）、scripts/check-i18n.py、scripts/build-webui.py --check、node --check 通过。
- **界面**：设置 › 通知 #/settings/notifications 的测试发送提示和上次发送失败的 tooltip 新增两种错误译文，无布局变更。截图：/workspace/tidebot-shots/2027-01-01-notify-redirect-zh-CN-graphite.png、-zh-CN-tide.png、-zh-CN-midnight.png、-en-graphite.png（1024×655，无横向滚动，无页面错误）。
- **借鉴**：无。沿用项目内上一轮供应商重定向限制的做法。

**心得**：密钥不只在请求头里，也可能在 URL 路径或查询参数中；即使用户没有配置认证头，重定向的 Referer 仍可能把完整地址带给另一个源。通知错误本身也不能回显这个地址。

**后续想法**：
- 工作流任务超时后，工作流本身仍记录为 canceled: workflow stopped by user，可考虑让工作流这一层也区分超时（待评估）。
- internal/notify/notify.go 的 postJSON 在创建请求失败时直接返回 http.NewRequestWithContext 的错误，可检查无效地址的解析错误是否会带出地址中的密钥（待评估）。

## 2027-01-01 13:56 Pacific/Honolulu (HST)：通知创建请求失败时不再返回地址中的密钥（修复，安全 / 通知）

接上一轮的后续想法「internal/notify/notify.go 的 postJSON 在创建请求失败时直接返回 http.NewRequestWithContext 的错误，可检查无效地址的解析错误是否会带出地址中的密钥」。

- **问题**：通用 Webhook、飞书、钉钉、企业微信和 Telegram 通知共用的 postJSON 在创建请求失败时直接返回 url.Parse 的错误。错误会包含完整地址，细节中还可能重复地址的一部分。旧渠道、命令行保存的无效地址，以及通过设置页保存的含无效字符的 Telegram 机器人令牌都会走到这里；返回的错误会显示给调用方，其中一部分还会经过 cleanErr 写入上次发送记录和渠道故障通知。
- **改法**：创建请求失败时返回固定错误 invalid notification address or Telegram bot token，不包装原始错误。数据库迁移 061 将非邮件渠道中旧的解析错误，以及 channel_down 通知正文和参数中的旧错误替换为同一固定错误，保留渠道设置、失败次数和通知状态。WebUI 用中英文显示新错误，重新生成 static/app.js。官方 IM 插件原本就返回固定的 bad request。有效地址的发送方式不变，没有新增运行限制。
- **改前 / 改后**：改前例如返回 parse "http://127.0.0.1:…/hook/demo-secret%ZZ": invalid URL escape "%ZZ"；若主机部分无效，数据库中的上次发送记录和渠道故障通知也会保留其中的内容。改后返回、保存和转发的都是固定错误：通知地址或 Telegram 令牌无效，请检查设置。升级时也会清理已保存的同类错误。
- **测试**：新增 internal/notify/request_error_test.go TestNotifyInvalidRequestHidesSecrets（5 种渠道 × 6 种无效输入，覆盖发送、测试发送、Telegram 表单测试、数据库记录、渠道故障通知，以及有效地址继续发送），改前失败；新增 internal/db/notify_invalid_request_test.go TestNotifyInvalidRequestErrorsMigration（清理旧错误，保留其他错误和邮件渠道，兼容非对象或无效 JSON 参数）；internal/webui/notify_redirect_text_test.go 增加源码和打包脚本中的中英文提示检查。gofmt -l、go test -race -count=1 ./internal/notify ./internal/db、go test -race -count=1 ./internal/webui -run 'TestNotify'、go test -count=1 ./...（48 个包 ok）、go vet ./internal/notify ./internal/db ./internal/webui（含 windows、darwin/arm64）、scripts/check-i18n.py、scripts/build-webui.py --check、node --check 通过。
- **界面**：设置 › 通知 #/settings/notifications 的测试发送提示和上次发送失败的 tooltip 新增错误译文，无布局变更。截图：/workspace/tidebot-shots/2027-01-01-notify-invalid-request-zh-CN-graphite.png、-zh-CN-tide.png、-zh-CN-midnight.png、-en-graphite.png（1024×655，无横向滚动，无页面错误）。
- **借鉴**：无。沿用项目内 official IM 插件和通知发送失败时返回固定错误的做法。

**心得**：URL 解析错误不只在引用的完整地址中包含用户输入，具体原因里也可能带有输入片段，所以在源头返回固定错误比事后替换 URL 更可靠。

**后续想法**：
- 工作流任务超时后，工作流本身仍记录为 canceled: workflow stopped by user，可考虑让工作流这一层也区分超时（待评估）。
- 旧的每日摘要等合并通知中可能仍留有以前的通知解析错误，可评估是否也需要清理。

## 2027-01-01 18:03 Pacific/Honolulu (HST)：工作流任务超时后，工作流运行记录为超时失败（修复，工作流 / 记录一致性）

接上一轮的后续想法「工作流任务超时后，工作流本身仍记录为 canceled: workflow stopped by user，可考虑让工作流这一层也区分超时」。

- **问题**：工作流任务到达用户设置的最长时长，或调用方的截止时间到期时，工作流本身仍记录为 `canceled: workflow stopped by user`，执行页显示「已手动停止。」，超时通知也会带上 `workflow stopped by user`。
- **改法**（不加任何限制）：
  - `internal/workflow/store.go` 新增 `StopWithTimeout`；`internal/app/workflow_run.go` 在等待超时后停止工作流时传入超时原因和任务设置的分钟数。
  - `internal/workflow/engine.go` 将这类工作流记录为 `failed`，与工作流自身超时一致，并保存 `task timeout (N min)`；任务未设置时长而调用方截止时间到期时保存 `workflow timeout`。最先发生的停止原因不变：用户先停止或 tidebot 先退出时，仍保留原来的记录。
  - `internal/policy/policy.go` 把单独保存的任务超时信息归类为 `time_limit`。`internal/webui/errinfo.go` 和 zh-CN / en 词条新增 `wf_task_timeout`，中英文显示设定的分钟数。
  - 返回给任务的错误、通知、重试和熔断规则不变；节点运行仍为取消。没有设置超时的工作流仍不限时。旧记录无法区分是用户停止还是超时，因此保留原样。
- **改前 / 改后**：串行和并行工作流在任务时限到达后，改前为 `canceled` / `workflow stopped by user`，中文显示「已手动停止。」；改后为 `failed` / `task timeout (30 min)`，中文显示「运行到了任务设定的最长时长（30 分钟），已停止，不会自动重试。……」。超时通知改前以 `workflow stopped by user: ` 开头，改后只保留超时信息。
- **测试**：新增 `internal/app/workflow_task_timeout_test.go` `TestWorkflowTaskTimeoutRecordedOnWorkflowRun`（串行、并行、调用方截止时间、先由用户停止、先退出、调用方取消，以及失败通知），改前 3 个超时场景失败；新增 `internal/workflow/task_timeout_test.go` `TestStopWithTimeout`；新增 `internal/webui/workflow_task_timeout_test.go` `TestWorkflowTaskTimeoutTranslated`（接口数据和源码、打包脚本中的中英文显示）。`gofmt -l`、`go test -count=1 ./...`（48 个包 ok）、`go test -race -count=1 ./internal/workflow ./internal/policy`、internal/app 和 internal/webui 相关测试的 `go test -race`、linux、windows、darwin/arm64 的相关包 `go vet`、`scripts/check-i18n.py`、`scripts/build-webui.py --check`、`node --check` 通过。
- **界面**：工作流执行页 `#/workflow-runs/<id>` 的状态和超时原因文字，无布局变更。截图：/workspace/tidebot-shots/2027-01-02-workflow-task-timeout-zh-CN-graphite.png、-zh-CN-tide.png、-zh-CN-midnight.png、-en-graphite.png（1024×655，无横向滚动，无页面错误）。
- **借鉴**：无。沿用项目内工作流自身超时记录为 failed 的做法。

**心得**：之前的修正只区分了节点运行的停止原因，工作流本身仍复用用户停止的文字。区分取消原因时，要同时检查父运行、子运行和由它们生成的通知。

**后续想法**：
- 调用方取消工作流任务（不是超时）时，工作流本身仍记录为 `workflow stopped by user`，可评估是否改为通用的取消说明（例如命令行断开连接）。
- 每日摘要和免打扰结束后的合并通知直接读取原通知的 body，合并结果不另存为通知；迁移 061 已清理等待发送的原通知。可检查是否还有其他历史副本，例如事件或审计记录。

## 2027-01-01 21:53 Pacific/Honolulu (HST)：调用方取消工作流任务时记录为调用取消（修复，工作流 / 记录一致性）

接上一轮的后续想法「调用方取消工作流任务（不是超时）时，工作流本身仍记录为 workflow stopped by user，可评估是否改为通用的取消说明（例如命令行断开连接）」。

- **问题**：调用方取消工作流任务（例如命令行断开连接）时，节点运行记录通用取消，工作流本身却记录为 canceled: workflow stopped by user，界面显示「已手动停止。」，与实际原因不符。
- **改法**：调用方取消时，工作流记录 canceled: workflow canceled by caller；节点结束时若取消原因被写入节点记录，也使用同一说明。WebUI 新增中英文显示。用户手动停止仍记录 workflow stopped by user，超时和退出 tidebot 的记录不变；仍然以最先发生的停止原因为准。旧记录无法区分是用户停止还是调用方取消，保留原样。运行状态、重试和通知行为不变，没有新增运行限制。
- **改前 / 改后**：调用方取消工作流任务，改前工作流记录 workflow stopped by user（已手动停止。 / Stopped by you.）；改后记录 workflow canceled by caller（发起这次运行的调用已取消，工作流已停止。 / The call that started this run was canceled, so the workflow stopped.）。
- **测试**：新增 internal/workflow/caller_cancel_test.go TestStopWithCaller，覆盖调用方取消、节点在取消后仍返回成功，以及与用户停止、退出 tidebot 的先后顺序，改前 6 个子测试失败；更新并扩展 internal/app/workflow_task_timeout_test.go（无最长时长的并行工作流）和 internal/app/workflow_node_stop_message_test.go；新增 internal/webui/workflow_caller_cancel_test.go TestWorkflowCallerCancelTranslated（接口数据和源码、打包脚本中的中英文显示）。gofmt -l、go test -count=1 ./...（48 个包 ok）、go test -race -count=1 ./internal/workflow、internal/app 和 internal/webui 相关测试的 go test -race、linux、windows、darwin/arm64 的相关包 go vet、scripts/check-i18n.py、scripts/build-webui.py、scripts/build-webui.py --check、node --check 通过（重新构建后 static/app.js 无变化，译文从语言文件加载）。
- **界面**：工作流执行页 #/workflow-runs/<id> 的取消原因文字，无布局变更。截图：/workspace/tidebot-shots/2027-01-01-workflow-caller-cancel-zh-CN-graphite.png、-zh-CN-tide.png、-zh-CN-midnight.png、-en-graphite.png（1024×655，无横向滚动，无页面错误）。
- **借鉴**：无。沿用项目内区分工作流停止、超时和退出原因的做法。

**心得**：停止原因如果在写入时就复用另一种原因的文字，事后无法从记录中区分；不同原因应在一开始分别记录。

**后续想法**：
- 上一轮提到的旧通知解析错误：内存事件总线只有桌面端和通知处理两个订阅者，没有发现另外持久保存渠道故障事件的代码。升级前创建的数据库备份不在本次检查范围内。
- 可继续评估已知延后项：CI 中端到端 bwrap 测试、dangerouslyDisableSandbox 的直接测试、runs / sessions 记录 effort、workflow runs 记录由哪个任务触发、每个会话多个技能草稿。

## 2027-01-02 01:56 Pacific/Honolulu (HST)：邮件触发器解码邮件正文、主题和发件人后再匹配关键词（修复，扩展 / 邮件）

- **问题**：官方邮件扩展的 IMAP 触发器直接用从服务器读取的原始正文匹配关键词并生成摘要。常见中文邮件使用 Base64 或 Quoted-Printable 编码，多部分邮件还带有 MIME 边界；因此正文里明明有关键词也不触发，邮件却已被记为处理过，不会再次触发。没有设置关键词时，预览和传给任务的摘要是编码后的原文。IMAP 库也没有配置其他字符集，GBK 等编码的主题和发件人保持为编码文字。
- **改法**：新增 internal/plugin/official/email_body.go。pollIMAP 在同一次只读请求中额外读取 Content-Type、Content-Transfer-Encoding 和 Content-Disposition，解码 Base64、Quoted-Printable 和常见字符集；多部分邮件优先使用纯文本，没有纯文本时从 HTML 提取可见文字，忽略附件。IMAP 返回的正文可能被截断，解码保留截断处之前的完整文字，不留下半个字符。为 IMAP 库启用其他字符集，解码主题和发件人。没有 MIME 头的旧式邮件沿用原来的正文。仍使用 BODY.PEEK，不改变邮件已读状态；没有新增运行限制。
- **改前 / 改后**：本地 TLS IMAP 服务器上的三封测试邮件，关键词为「紧急退款」：一封 Base64 正文含该词，一封 GBK 主题含该词，一封不匹配。改前触发 0 封；改后触发前 2 封，摘要分别为「请处理紧急退款」和「中文正文」，第二封的主题和发件人为「紧急退款通知」和「客服 <sender@example.com>」。
- **测试**：新增 internal/plugin/official/email_body_test.go 的 TestDecodedMailBody（Base64、Quoted-Printable、GBK、HTML、嵌套多部分邮件、附件、旧式纯文本和截断内容）和 TestPollIMAPDecodesMail（本地 TLS IMAP 服务器，覆盖轮询、预览和只读读取），集成测试在原实现上失败。gofmt -l、go test -race -count=1 ./internal/plugin/official、linux、windows、darwin/arm64 的 internal/plugin/official 的 go vet 通过。go test -count=1 ./... 全部通过。
- **界面**：无布局变更。邮件触发器预览和由邮件触发的运行收到解码后的正文。
- **借鉴**：无。使用项目已有的 golang.org/x/net/html 和 charset 包。

**心得**：IMAP 的正文是 MIME 原始数据，不能直接当作可读文本匹配。触发器会把本轮邮件记为已处理，匹配前没有正确解码，漏掉的邮件就不会再触发。

**后续想法**：
- 一次轮询中匹配的邮件超过 20 封时，只触发前 20 封，但 UID 仍推进到最后一封，其余邮件不会再触发；可改为保留剩余邮件供下次轮询。
- 邮件正文仍只读取前 4000 字节；若多部分邮件开头的附件较大，后面的正文可能不在读取范围内，可改为按 BODYSTRUCTURE 单独读取正文部分。

## 2027-01-02 05:55 Pacific/Honolulu (HST)：邮件触发器分批处理超过 20 封的匹配邮件（修复，扩展 / 邮件）

接上一轮的后续想法「一次轮询中匹配的邮件超过 20 封时，只触发前 20 封，但 UID 仍推进到最后一封，其余邮件不会再触发；可改为保留剩余邮件供下次轮询」。

- **问题**：官方邮件扩展的 IMAP 触发器每次轮询最多触发 20 封匹配邮件，但无论是否还有剩余，都会把 UID 推进到本次读取的最后一封。机器离线后恢复或短时间收到大量邮件时，第 21 封及之后的邮件会静默丢失。
- **改法**：internal/plugin/official/email.go 的 pollIMAP 按 UID 从小到大保留最早的 20 封匹配邮件，不依赖服务器返回顺序。还有更多匹配邮件时，UID 只推进到本批第 20 封，剩余邮件留到下次轮询；没有剩余时推进到本次读取的最后一封，跳过末尾不匹配的邮件。沿用已持久化的 UID 状态，重启后可继续处理。读取失败时不推进 UID，预览和 UIDVALIDITY 变化时的行为不变。
- **改前 / 改后**：本地 TLS IMAP 服务器上有 45 封匹配邮件，邮件之间夹有不匹配的邮件。改前连续四次轮询触发 20、0、0、0 封，共丢失 25 封；改后触发 20、20、5、0 封，45 封均按顺序触发一次。
- **测试**：新增 internal/plugin/official/email_batch_test.go 的 TestPollIMAPDefersExcessMail 和 TestPollIMAPExactBatchAndPreview，覆盖服务器正序和逆序返回、UID 间隔、轮询间重新加载持久化状态、读取失败、UIDVALIDITY 变化、恰好 20 封匹配、无筛选条件和预览。两个新增测试在原实现上均失败，修改后通过。gofmt -l、go test -race -count=1 ./internal/plugin/official、linux、windows、darwin/arm64 的 internal/plugin/official 的 go vet 通过；go test -count=1 ./... 全部通过（48 个包 ok）。
- **界面**：无界面变更。桌面端和服务器使用同一触发逻辑。
- **借鉴**：无。

**心得**：分批触发时，保存的游标只能推进到实际交付的最后一项。按稳定的 UID 排序可以避免服务器返回顺序不同时漏掉较早的邮件。

**后续想法**：
- 邮件正文仍只读取前 4000 字节；若多部分邮件开头的附件较大，后面的正文可能不在读取范围内，可改为按 BODYSTRUCTURE 单独读取正文部分。
- 积压邮件目前按轮询间隔（默认 5 分钟）每批处理 20 封，可考虑在仍有积压时尽快继续下一批。
