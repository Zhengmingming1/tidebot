# tidebot

[![ci](https://github.com/Zhengmingming1/tidebot/actions/workflows/ci.yml/badge.svg)](https://github.com/Zhengmingming1/tidebot/actions/workflows/ci.yml) [![License: AGPL-3.0-only](https://img.shields.io/badge/license-AGPL--3.0--only-blue)](LICENSE)

[中文](README.md) · [English](README.en.md)

tidebot is a small thing I built for myself. It's a background process on my machine that runs Claude Code on a schedule.

I had a pile of repetitive chores: skim the repo every morning and write a daily report, sync issues, clean up logs. `claude -p` handles each of these fine. The annoying parts were scheduling and changing requirements. cron plus a shell script works, but every tweak means digging through a prompt, and if I break it there's no going back.

So tidebot does a few simple things:

- Every morning at 9 it writes my daily report. If I want it to add year-over-year numbers, I just tell it on the task page: "add YoY from now on". It turns that into a requirement, I click confirm, and the task gets a new version.
- Broke something? Click an older version and you're back. History never goes away.
- Daily spend has a cap. When it's hit, things stop. No burning a month of credits overnight.

It's not a platform and doesn't want to become one. Single user, runs locally, one binary, about 35 MB of memory when idle.

![Home](docs/images/home.png)

## How it works: get it running first, add limits later

There is one main line: **skill → run or chat → adopt → save as a task → add limits when you need them**.

- **Run it first.** Type a sentence in the home composer and hit Run for a one-off, or Chat to take it into a session and work on it back and forth. Every skill has a Chat button: it opens a session with that skill bound; click Tune and the model edits a draft of the skill as you go, "Save version" stores it, and "Adopt" makes it current (always after asking you). One session can work on several skills at once, with one draft per skill. The history column on the session page follows other windows: sessions started, answering or deleted elsewhere show up here within half a second.
- **Three permission levels.** Runs, tasks, sessions and workflows can be Read-only, Can edit or Run commands; new ones default to Run commands. Commands run in the system sandbox (macOS Seatbelt; Linux needs bubblewrap + socat; native Windows has no system sandbox, which is labelled and explained the first time). If bubblewrap on Linux is blocked by AppArmor, a kernel setting or a container, tidebot tells you which one and Settings gives you a command to copy. Without a folder, a run works in a temporary folder that is removed afterwards. At every level, your local Claude Code and other agents' configuration (`~/.claude`, `.mcp.json`, `CLAUDE.md`, …) can't be changed and credential folders such as `~/.ssh` can't be read.
- **Changes can be undone.** When a run, task or session changes files in your folder, tidebot records which ones: the run page lists them, and each session turn card shows a short summary. Before reverting it checks whether those files have been changed since, and flags the ones that have.
- **Save as a task.** Run and session pages have "Save as task", which carries the instruction, folder, permission level and reasoning effort and pins skills to the version you adopted. New tasks are manual until you set a schedule; a time read from the instruction is only a suggestion you click to apply. Workflows get "Schedule / budget" too.
- **Limits come later.** New tasks have no per-run spend cap and no time limit; add per-run / daily caps or a timeout when you want them, and workflows can take a total budget. Values you set on existing tasks and workflows stay as they are.
- **Imports are scanned.** Skill imports, Git skill repository installs and extension installs share one source and risk scan: low risk imports straight away with no prompt; high-risk findings are listed and import only after you tick "I've reviewed it, import anyway".
- Automatic skill analysis and canary are off by default, under "Advanced" on the skill page.

![Chat](docs/images/chat.png)

## Screenshots

All screenshots are taken in a 1024×655 window, which is the size I actually keep it at on my Mac, in the default Graphite theme. The data comes from the demo script, not a real account.

The task list. Each row ends with a strip of the last 10 runs, tags sit next to the name, and clicking a tag filters by it; "Failing" picks out the tasks whose latest run didn't make it; tasks whose folder is gone or would be rejected are flagged too. It works from the keyboard too: `j`/`k` to move, Enter to open, `r` to run now.

![Task list](docs/images/tasks.png)

Task detail. The conversation with the task lives in the Requirements tab. What you say gets split into individual requirements, and nothing changes until you confirm. Items from the same message can be confirmed together as a single version; uncheck the ones you don't want. If the task starts a workflow, the Runs tab lists the workflow runs rather than just the individual nodes, and a workflow run shows which task started it. In the Runs tab, a run whose answer matches the previous one gets a ✓ next to its status; hover to see when that previous run was.

![Task detail](docs/images/task-detail.png)

The version tree. Every confirmation is a new version. Rolling back just moves the "current" pointer; nothing is deleted. Change something after a rollback and it branches off from that version.

<img src="docs/images/version-tree.png" width="420" alt="Version tree">

Live run log. Output is pushed as soon as it's written, so new lines show up almost instantly. Copy, download and full screen sit in the title bar, a running run has a Stop button next to it, and a queued one can simply be taken out of the queue. Secrets are masked before the log ever hits disk.

![Live log](docs/images/run-live.png)

A finished run gets a "Final answer" card: the Markdown is rendered, and you can switch to the source, copy it or download it as .md. "Compare" diffs it line by line against the task's previous successful answer, and an identical answer is marked "Same as last time"; the runs list and the recent runs on Home and the task overview show a ✓ next to the status too. Workflow run pages have the same card, compared against the previous run. If the run changed files in your folder, they're listed below and can be reverted in one go. At the bottom of the page a run can be rerun with one click; quick runs can also be edited and rerun (press `e`), or saved as a scheduled task.

![Run details](docs/images/run-detail.png)

The run dialog ("Skill & folder…" on the home page). Pick a primary skill and helpers, the provider, reasoning effort, a folder and the permission level, then write the prompt (picking a skill brings back the effort it last ran with); Ctrl+Enter (⌘+Enter on a Mac) runs it. Unsent prompts are kept as a draft, so closing the dialog or reloading the page doesn't lose them.

![Quick run](docs/images/quick-run.png)

Spend. Every model is priced at its own rate; subscription plans count tokens, not money. The daily budget resets at midnight in your own timezone (not UTC). Going over pauses the task and records an event. You can break it down by task, provider, model or tag, click a day in the chart to see just that day, and export the selected range as CSV.

The global daily cap lives in Settings → Budgets and covers every run; a task can add its own per-run / daily caps. There's no time limit by default; tick "Limit maximum execution time" on a task if you want one (1–1440 minutes, counted from when the run gets its slot; a timeout only stops that run).

![Spend](docs/images/spend.png)

The skill library. Chat on each row opens a session with that skill bound; ▷ runs it once. Imports are scanned first and low-risk ones go straight in. Every skill can be downloaded as a .zip and imported on another machine as is.

![Skills](docs/images/skills.png)

Skill versions and diffs. Compare any two versions. Rollback only moves the pointer here too, and you have 10 seconds to undo it. Any version can be downloaded on its own. Automatic analysis and canary sit under "Advanced" at the bottom, off by default.

![Skill diff](docs/images/skill-diff.png)

Ctrl+K (⌘K on a Mac) opens a command palette. It searches tasks, skills and runs, and can run a task, run a button, switch language or change the theme. You can do all of it from the keyboard; `?` lists the shortcuts.

![Command palette](docs/images/palette.png)

Appearance. Three themes: Graphite is the default, neutral grey with blue accents; Tide leans ice-blue; Midnight is a darker graphite. Each has light, dark and follow-the-system. When the window resizes, the navigation and side panes fold in and out, and wide tables scroll inside their own area. Switch it in Settings → General → Appearance; the browser and the desktop app share the setting. More screenshots in [Three-theme workspaces](docs/ui-apple.md).

![Appearance settings](docs/images/appearance.png)

If you'd rather not open Settings, pick "Change theme…" in the command palette. Moving up and down previews the whole window, Enter keeps it, and Esc or a click outside puts it back. Typing "dark" or "midnight" works too.

![Changing the theme from the palette](docs/images/palette-theme.png)

Midnight, dark:

![Midnight dark](docs/images/dark.png)

Settings are split into General / Providers / Budgets / Price catalog / Tags / Security / Notifications / Network / Data & backup / About, and every item has its own URL, e.g. `#/settings/security/2fa`. You can turn on two-factor sign-in there: scan, type one code, save the recovery codes. Nothing changes until a code checks out. Changing your password, seeing which devices are signed in and signing the others out are under Security too. Notification channels (Feishu, DingTalk, WeCom, Telegram, email, webhook) are added here as well; paste the URL and it figures out which one it is, and you can send a test before saving.

![Settings](docs/images/settings.png)

The UI speaks English and Simplified Chinese. It follows your browser by default and there's a switch in the top bar. Chinese screenshots are in [README.md](README.md).

## What it does

Scheduled tasks you can keep talking to. Tasks have a cron schedule or run on demand. You change requirements in plain language; tidebot splits them into add / modify / delete items and marks each as permanent or next-run-only. "Keep backups for 10 days this time" only affects the next run and leaves the task itself alone. If something conflicts with an existing requirement, it asks whether to replace or keep both.

Skill sets and visual workflows. Combine one primary skill with supporting skills, drag them onto a canvas, connect conditional and parallel steps, and inspect each step's output and logs; a parallel step waiting for another step's budget says "Waiting for budget", and each run records whether it was scheduled, manual or a webhook. The canvas fills the window, the workflow settings and the step settings pane both collapse, and "Fit" zooms to the visible area. If a step's skill has been deleted, the workflow card and the canvas say so right away instead of waiting for a run to fail. See the [design and usage guide](docs/skills-workflows.md).

Skill package maintenance (v0.2.1). Declare required or optional skill dependencies in `tidebot.json`, preview additions before adopting them, and run a local preflight without model calls. Optional AI analysis and primary-versus-composition text evaluations incur model usage. Package versions retain documentation and examples; explicit upgrade previews protect locally edited task and node bindings. Loaded skill material is not proof of model execution. See the [dependency, upgrade and evaluation guide (Chinese)](docs/skill-manifests.md).

Capability packages. Search for a package (skills, MCP servers and their dependencies bundled together) under Extensions → Discover or from a session. You first get a server-built install proposal: pinned source and version, dependency plan, scan findings and permissions; nothing installs until you confirm, and dependency downloads are confirmed separately. Bind an installed package to a session, task, workflow node or button. Secrets go only into the credential form, remote MCP uses OAuth, and each MCP tool a session uses needs your approval. Updates, rollback, export and uninstall live under Manage; when the model asks for an update or uninstall it only creates a card for you to confirm. An extension installed from a package can be re-imported from a newer package: you review the diff, then confirm; bindings stay and the old version can be rolled back. One whose review was closed without approving shows as "Awaiting review" and doesn't run; after restoring an old backup without extension files, the affected extensions are marked "Files missing" with one-click reinstall or re-import. Everything stays in tidebot's own data folder and Claude Code's config is never touched. See [capability packages](docs/capability-implementation.md).

Skill repositories (v0.2.1). Add HTTPS/SSH Git repositories from GitHub, GitLab, Gitee or a company host under Extensions → Sources (installs get the same scan), browse and batch-install complete skill folders, then download and explicitly adopt updates while retaining provenance and history. See the [repository installation and update guide (Chinese)](docs/skill-repositories.md).

Skills with versions and rollback. Import a Claude Code skill directory; every re-import is a new version. A task can pin a specific skill version, and you can roll back when a new one misbehaves.

Optional skill optimization (off by default, under "Advanced" on the skill page). Three modes: off, suggest only, canary. Canary sends part of the runs to a candidate version and shows success rate, cost and duration side by side. It never promotes anything on its own; you confirm that.

Buttons and plugins. Plugins install from Extensions, same as capability packages. A button is a one-click preset bound to a task or a prompt. The home page shows them in the order you set, by drag or Alt+arrow keys. If a button's task was deleted or its skill is gone, the button says so and a click takes you to rebind it instead of running. When you install a plugin you tick its permissions one by one (high-risk ones start unticked), and you can revoke a single one later. Plugins with settings get a form; password-type fields can't be read back once saved.

Keeping lots of tasks in order. Tasks take tags, which you can filter by and add or remove in bulk. Tasks export to a JSON file you can import on another machine (with a preview of each one first). Imported and copied tasks start paused, labelled "Imported · to review" or "Copy · to review", so you look before turning them on. Need a break? Pause all schedules with one click, or pause a single task for 1 hour, 4 hours or until 9 tomorrow, and it resumes on its own. Tasks that got paused automatically say why, e.g. repeated failures or an exhausted budget.

Schedules you can trust. Schedules follow the timezone you set (searchable in Settings → General), and the day clocks change for DST nothing is skipped or run twice. On a laptop running on battery, low-priority tasks can wait, and when the disk is nearly full no new runs start until there's space again; pending auto-retries, power-deferred runs, and runs held by quiet hours or Pause All show up on Home ("Next 24 hours") and task views, and survive restarts.

Notifications that don't nag. Success notifications include the first few lines of the answer, and email gets the whole thing. You can also notify only when the answer changed, so a daily report that says the same thing every day stays quiet; that works for workflow tasks too. When a scheduled run fails and retries, you get one notice only if the last attempt fails as well, saying how many retries it took and quoting the provider's message. Notifications held during quiet hours (desktop banners included) go out as one summary when the window ends; urgent ones like over-budget or breaker pauses still go out right away. Each channel shows whether its last message went out, and you get a heads-up after 3 failures in a row.

Quick runs and reruns. If you don't want a task yet, type a sentence in the home composer and go, or hit Chat to open a session. Not happy with the result? Rerun it as is, or edit the prompt and run again, and save it as a scheduled task once it's right. A running run can be stopped at any time, a queued one can be taken out of the queue, and the page shows where it is in line.

Cost caps (add them when you need them). One global daily cap covers every run, and with no cap set nothing is limited; a task can add its own per-run / daily caps. Checked before every run, checked again when a queued run gets its slot (if the budget ran out while it waited, it's skipped), and runs with a per-run cap get `--max-budget-usd` as a backstop. Runs that start at the same time each reserve their share of what's left first, so they can't overshoot the cap together. Usage is saved every 5 seconds while a run is going, so a crash doesn't lose the bill.

Priced per model. Each run is priced from its actual token usage at that model's own rate, instead of applying Claude's prices to everything; subscription plans (like Kimi Coding Plan) just count tokens. The price list syncs itself weekly from a signed price catalog (source and last update live in Settings → Price catalog). The Spend page breaks things down by task, provider and model, and exports CSV.

Data doesn't pile up. Settings → Data & backup shows how much space tidebot uses (sessions, Claude Code transcripts, extensions, skill repositories and run temp folders included), lets you change how long logs, runs and workflow runs are kept, and previews what a clean-up would delete. Empty sessions that were never used are removed once they pass the retention window. Backups live here too: the list follows the backups folder, you can delete ones you don't need (in the backups folder the file goes too; one saved elsewhere only leaves the list), and a new backup never overwrites an existing file. You get a warning when the disk holding the data folder is running low. After restoring a backup on another machine, tasks and workflows whose folder doesn't exist there are listed once.

Any model provider. Anything with an Anthropic-compatible endpoint works. Built in: Anthropic, Kimi (including Coding Plan), DeepSeek, Zhipu GLM / Z.AI, Qwen DashScope, and the local magpie gateway. Keys are injected only into the `claude` child process environment. They never go into the database or the logs. Provider errors are explained by category: used-up quota, low balance, no access to the model, content filtering and a too-long conversation won't get better on retry, so the run stops after one attempt and shows the provider's own message; rate limits and network errors still retry.

Small footprint. Measured on 2026-11-12 on a Linux x86_64 box (`go build -trimpath -ldflags="-s -w"`, i.e. `make build`; `scripts/measure.sh` reproduces it):

| What | Number |
|---|---|
| `agentd` binary (stripped) | 23.8 MB |
| `agentctl` binary | 4.1 MB |
| Idle RSS, WebUI off | ~35 MB |
| Idle RSS, WebUI on | ~43 MB |
| WebUI frontend (JS + CSS, gzipped) | ~315 KB, no CDN, no framework; cached by content hash, so a second visit downloads nothing |

That's noticeably more than the end-of-October measurement: sessions, capability packages, the workflow canvas and the permission levels all landed this month, adding about 6 MB to the binary, about 110 KB to the frontend and 6–12 MB of idle memory. The next rounds of optimization will keep an eye on it. API responses are gzipped too: 100 runs in the runs list went from ~70 KB to 12 KB.

## Architecture

```mermaid
flowchart LR
  subgraph you[You]
    CLI[agentctl]
    Browser[Browser WebUI]
  end
  subgraph agentd[agentd daemon]
    IPC[Local IPC<br/>Unix socket 0600]
    Web[WebUI server<br/>127.0.0.1 · session + CSRF]
    Sched[Scheduler<br/>cron · scheduling timezone]
    Tasks[Tasks / amendments]
    Ver[Version store<br/>immutable versions + pointers]
    Cost[Budget check + per-model pricing<br/>resets at local midnight]
    Queue[Queue / stop]
    Runner[Runner]
    Upd[Update check<br/>price catalog sync]
    Notify[Notifications<br/>Feishu / DingTalk / WeCom / Telegram / email / webhook]
    DB[(SQLite)]
  end
  Claude[claude -p<br/>stream-json]
  Provider[Model provider<br/>Anthropic / Kimi / DeepSeek / GLM / Qwen / magpie]
  Rel[tidebot-releases<br/>signed latest.json / prices.json]

  CLI --> IPC
  Browser --> Web
  IPC --> Tasks
  Web --> Tasks
  Sched --> Queue
  Web --> Queue
  Queue --> Runner
  Tasks --> Ver
  Runner --> Cost
  Runner --> Claude
  Claude --> Provider
  Tasks --> DB
  Ver --> DB
  Cost --> DB
  Runner -- logs pushed on write / SSE --> Web
  Upd -- daily / weekly --> Rel
  Upd --> Cost
  Runner -- done / failed / answer excerpt --> Notify
```

## Download

[![macOS (Apple Silicon / Intel)](https://img.shields.io/badge/macOS-Apple%20Silicon%20%7C%20Intel-black?logo=apple)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-macOS-AppleSilicon-Intel.dmg) [![Windows x64](https://img.shields.io/badge/Windows-x64-0078D6?logo=windows)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-Windows-x64-Setup.exe) [![Linux x64 (AppImage)](https://img.shields.io/badge/Linux-AppImage-FCC624?logo=linux&logoColor=black)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-Linux-x64.AppImage) [![Linux x64 (.deb)](https://img.shields.io/badge/Debian%2FUbuntu-.deb-A81D33?logo=debian)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-Linux-x64.deb)

Pick your OS. On a Mac the chip doesn't matter: Apple Silicon and Intel use the same .dmg. Server builds, ARM and Docker are on the [Releases page](https://github.com/Zhengmingming1/tidebot-releases/releases/latest), which starts with a "Which file do I download?" table.
A GitHub README can't detect your OS, so this is a plain list. These links work from v0.1.1 on; for v0.1.0 use the Releases page.

Builds aren't signed yet: on macOS right-click → Open the first time (or `xattr -dr com.apple.quarantine /Applications/tidebot.app`); on Windows click "More info → Run anyway" in SmartScreen.

## Install

Prebuilt packages are on the [Releases](https://github.com/Zhengmingming1/tidebot-releases/releases) page, with sha256 sums in `checksums.txt`.
Whichever you pick, you still need the `claude` CLI installed to actually run tasks.

- **Server (agentd + agentctl)**: grab `tidebot-server_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) and put the two binaries on your PATH.
  On Debian/Ubuntu there's a `.deb`: `sudo apt install ./tidebot-server_<version>_amd64.deb`, then `systemctl --user enable --now tidebot`.
- **Desktop app**: `.dmg` on macOS (universal, Intel and Apple silicon), `-Windows-x64-Setup.exe` on Windows (per-user, no admin),
  `.deb` or `.AppImage` on Linux (the AppImage doesn't bundle WebKitGTK; you need `libwebkit2gtk-4.1` on the system).
  Unsigned builds: on macOS right-click → Open the first time; Windows shows a SmartScreen prompt.
- **Docker**: `docker pull ghcr.io/zhengmingming1/tidebot:latest` (or a version such as `0.2.14`). The image doesn't include the `claude` CLI; see [docs/release.md](docs/release.md) for adding it.

Auto-update: the desktop app and the server check for a new version once a day (you can turn that off in Settings → About → Updates). By hand it's `agentctl update check` / `agentctl update apply`: the update manifest's signature and the package's sha256 are verified, the binaries are swapped in place (the old ones stay as `.prev`), and if the new version doesn't come up within 90 seconds it rolls back. Installs owned by a package manager, like `.deb` or Docker, only get a notification. If GitHub is slow or blocked where you are, Settings → Network has proxy and download mirror options.

Settings → About shows whether there's a new version and its release notes. "Update" asks in an in-app dialog first, then downloads, verifies, swaps the files and restarts, with the progress shown right there.

![Updates](docs/images/update.png)

**Still on the macOS desktop app 0.1.7? Install a newer one by hand, once.** In the 0.1.7 Mac build the "Update" button does nothing (WKWebView doesn't support `window.confirm()`; 0.1.8 uses an in-app dialog instead). Quit tidebot from its menu bar icon, download the new [.dmg](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-macOS-AppleSilicon-Intel.dmg) and drag tidebot.app into Applications to replace the old one, then open it the first time with right-click → Open (or run `xattr -dr com.apple.quarantine /Applications/tidebot.app`). Your data stays put. Later versions update in-app again.

## Quick start

You need Go 1.26+. Real runs need the `claude` CLI installed. If you just want to look around, the repo ships a fake `claude` that costs nothing.

```bash
git clone https://github.com/Zhengmingming1/tidebot.git
cd tidebot
make build                     # produces bin/agentd and bin/agentctl

export TIDEBOT_HOME=$HOME/.tidebot
./bin/agentd &                 # start the daemon
./bin/agentctl status
```

To see the UI right away, there's a demo script that starts an isolated instance with the fake claude and seeds demo data:

```bash
scripts/demo-webui.sh          # open http://127.0.0.1:17421, password demo-pass-99
```

To turn on the WebUI for your own instance:

```bash
./bin/agentctl auth set-password   # type it twice at the prompt (not echoed); in scripts use --password-env VAR or pipe one line
./bin/agentctl webui on        # listens on 127.0.0.1:7420 only, by default
```

## Providers

The easy way is Settings → Providers in the WebUI: pick a preset (Anthropic, Kimi, DeepSeek, Zhipu, Qwen, ...), paste the key, hit Test. The key is encrypted on this machine; the page only shows that it is set and its last 4 characters, and never sends it back.

Every provider needs a key (for official Anthropic, an API key). tidebot runs don't use Claude Code's subscription login (`claude login`) and never read, copy or pass it on: runs start with `--bare`, where Claude Code accepts only the provider's key and reads no login or keychain. What Claude Code records during a run (usage stats, session files) goes to tidebot's data folder (`CLAUDE_CONFIG_DIR=<data>/claude-config`), so your own `~/.claude`, `~/.claude.json` and subscription login are left alone.

Environment variables work too; just don't put keys in config files. The variable is `TIDEBOT_API_KEY_<PROVIDER_ID>`; Kimi Coding Plan also accepts `KIMI_API_KEY`.

```bash
export TIDEBOT_API_KEY_DEEPSEEK=...      # your own key
export TIDEBOT_DEFAULT_PROVIDER=deepseek
```

Built-in provider IDs: `anthropic`, `kimi`, `kimi-cn`, `kimi-coding`, `kimi-coding-intl`, `deepseek`, `zhipu`, `zai`, `qwen`, `qwen-coding`, `qwen-coding-intl`, `magpie`. Endpoints and sources are in [docs/providers.md](docs/providers.md).

To add another one, put it in `$TIDEBOT_HOME/providers.yaml`:

```yaml
providers:
  - name: my-gateway
    base_url: https://example.com/anthropic
    auth_env: ANTHROPIC_AUTH_TOKEN
    secret_env: MY_GATEWAY_KEY
    model: some-model
```

Other common settings go in `$TIDEBOT_HOME/config.yaml`:

```yaml
default_provider: kimi-coding
max_concurrency: 2
timezone: Asia/Shanghai      # used for displayed times and the daily budget reset; empty = system
webui_addr: 127.0.0.1:7420
shutdown_grace: 5s           # how long quitting waits for running runs before stopping them
```

Tasks, skills, buttons, plugins and triggers can all be created in the WebUI now. Drop a skill zip or folder on the import dialog; schedules come with presets (daily, weekdays, weekly) and show the next few runs in your timezone. When you create a task, the name gets filled in from what you wrote; a time in the prompt becomes a schedule suggestion you click to apply, and new tasks stay manual until you do; the add-provider form also understands a pasted Base URL or a block of env vars. If a dialog has unsaved changes, Esc or a click outside asks before throwing them away. The CLI below still works.

Skill import accepts `.zip`, `.skill`, `.tar.gz` / `.tgz` and folders. It recognizes a skill directory containing `SKILL.md`, a plugin package containing `skills/<name>/SKILL.md`, and either layout inside one download wrapper directory. The preview shows the detected directory. Only that skill and its supporting files are imported; plugin hooks and other plugin configuration are not activated. If a package contains multiple skills, the dialog lists their paths so you can select each skill folder separately. Import does not install script dependencies or configure external service credentials.

## CLI examples

```bash
# a task that runs every day at 9
agentctl tasks create --name "Daily report" --prompt "Summarize today's commits and issues" \
  --cron "0 9 * * *" --workspace ~/work/repo
# runs commands in the system sandbox by default; --mode read|edit, --effort and --skill <id> [--skill-version <v>] match the WebUI form

# change requirements in plain language, then confirm the whole batch (one version)
agentctl amend propose --task <task_id> --text "add YoY numbers; put the table first"
agentctl amend confirm --batch <amendment_id>
agentctl amend confirm --batch <amendment_id> --only <req_id>   # just some of them

# versions and rollback
agentctl tasks versions --id <task_id>
agentctl tasks rollback --id <task_id> --version <version_id>

# skills
agentctl skills import --name weekly-report --dir ./skills/weekly-report
agentctl skills pin --task <task_id> --skill <skill_id> --version <version_id>

# budgets
agentctl spend summary
agentctl spend set-budget --scope global --max-usd 5

# backups: list / create (--out saves elsewhere; --with-secrets reads the passphrase from TIDEBOT_BACKUP_PASSPHRASE) / delete
agentctl backup ls
agentctl backup create --out /mnt/usb/tidebot.agentbak
agentctl backup delete <backup_id>   # in the backups folder the file goes too; one saved elsewhere only leaves the list

# run once now; stop it (or drop it from the queue)
agentctl tasks run --id <task_id>
agentctl runs stop --id <run_id>
```

CLI messages come in English and Chinese too. They follow your system locale, or set `TIDEBOT_LANG=en` / `TIDEBOT_LANG=zh-CN`.

## Desktop app (experimental)

`cmd/tidebot-desktop` is a tray app. The core runs in the same process and the window reads the WebUI through the webview's in-process asset handler, so no port is opened.
The window has a 1024×655 minimum and reopens at its last size, position and maximized state. Closing the window just hides it to the tray; scheduled tasks keep running. The tray menu, top to bottom: a problems section that only shows up when something is wrong (core not responding, today's budget used up, failures in the last hour), how many tasks are running, your first 5 buttons, "Pause all schedules", LAN access, open, quit.
The icon has three states: idle, running, needs attention. If the core dies, the tray shows it within about 3 seconds.
You get native notifications when a run fails, needs approval, hits the budget or gets paused by the breaker. Scheduled successes stay quiet unless the task has "Notify on success too" on; runs you start yourself still tell you when they finish. During quiet hours nothing pops up, and you get one summary when they end. The menu language follows the WebUI language setting, or the OS if you never set one.
CSV exports, log and skill downloads go through the native Save dialog, with "Show in folder" afterwards; Settings → Data & backup can open the data folder directly. The browser tab icon gets a small badge, so you can see at a glance when something is running or just failed.

```bash
scripts/build-desktop.sh linux        # needs Go 1.26, libgtk-3-dev, libwebkit2gtk-4.1-dev
bin/tidebot-desktop --autostart enable --hidden   # start on login, hidden in the tray
```

Honest status: I use it on Linux and on an Apple Silicon Mac. The Windows build compiles, gets packaged and passes the tests in CI, but I haven't clicked through it on a real machine.
It's built on Wails v3 beta, which still moves. It isn't light either: with WebKit it's 400 to 500 MB RSS (the core alone is ~14 MB). Numbers are in docs/phase0-results.md.

## Status

This is a personal project maintained by one person, and it's early.

Works today:

- Scheduling (configurable scheduling timezone, DST-safe), manual runs, quick runs, concurrency limit, timeouts; timed pause for everything or one task; runs deferred on battery or when the disk is nearly full; stop a running run or drop a queued one; retries with backoff, a breaker after 3 failures in a row, catch-up after downtime, overlap rules; quitting lets running runs finish
- The run page and workflow run pages show the final answer and how the run was triggered, and can diff it against the last one, with a ✓ in the lists when it's unchanged; rerun, edit-and-rerun and save-as-task; duplicate a task; prompt drafts are saved automatically
- Task tags, last-10-runs strips and a "Failing" filter; task export/import; runs filtered by date and "Changed", search snippets, CSV / JSONL export (with answer-change comparison)
- Immutable task versions, rollback, version tree
- Plain-language amendments: structured items, conflict detection, batch confirm; it offers to consolidate once items pile up
- Skill import, versions, pinning, rollback; auto-optimization (off / suggest / canary), and a canary that does worse gets withdrawn automatically
- A global daily spend cap (no cap set means no limit) plus per-task per-run / daily caps, reset at local midnight; per-model pricing with a weekly price catalog sync; spend export to CSV
- Execution guard: read-only / can edit / can run commands; commands run in an OS sandbox (macOS Seatbelt, Linux bubblewrap), with fixed denies for editing Claude Code or other agents' config, reading credential folders such as `~/.ssh`, `sudo`, force-push and `curl | sh`; agent config is checked after each run; external input wrapped as data
- Sessions: bind a skill and iterate, edit skill drafts in the session (several skills at once), try it, save it as a version, adopt it by hand, then save as a task; the history column updates live from other windows; pick reasoning effort per turn, and each turn shows the provider and model it actually used; a session that outgrew the model's context can start a fresh one and carry on
- Change tracking and undo: files changed by each run and session turn are recorded, with a pre-check before reverting
- Capability packages: install proposals, dependency plans, risk scans, credential forms, remote MCP OAuth, per-tool MCP approval, update / rollback / uninstall
- Plugins: separate processes speaking JSON-RPC over stdio, versioned installs, permissions approved item by item, a breaker after 3 crashes; they can add MCP tools and triggers
- Triggers: webhook (token or HMAC), file changes, email and IM (via plugins); workflow pack import/export
- Notifications: email, webhook, Feishu, DingTalk, WeCom, Telegram, added and tested from Settings; answer excerpts, optional "only when the answer changed"; per-channel delivery status and alerts on repeated failures; quiet hours and a daily digest
- Backups (`.agentbak`, including the files of every installed extension version; secrets only with a passphrase) and restore (`agentd restore`), listed, created and deleted in Settings or with `agentctl backup`; log cleanup, a health summary and Prometheus `/metrics`
- Sandbox dry-runs: runs against a copy of the workspace, billed to the dry_run bucket, and tells you which files changed
- WebUI in English and Chinese, with a CI check that both dictionaries have the same keys; Graphite / Tide / Midnight themes, each light and dark or following the system; command palette and shortcuts; notifications grouped into failed / needs me / other
- Optional two-factor sign-in (TOTP) with one-time recovery codes; after too many failed logins it tells you how long to wait; change your password, see and sign out other devices
- A desktop app (tray + window)
- CI runs the tests on Linux, macOS and Windows on every push; Windows uses a named pipe for local IPC; the command sandbox gets end-to-end tests with the real Claude Code on Linux (bubblewrap) and macOS (Seatbelt); gitleaks scans the full history in CI so keys don't get committed
- Auto-update: signed manifest + sha256 check, automatic rollback on failure; system proxy and download mirrors
- Storage overview, adjustable retention, clean-up preview, low disk space warning

Not there yet:

- Requirement splitting uses a local rule by default (split on semicolons). Model-based splitting needs `TIDEBOT_AMEND_AI=1` and is still being tuned.
- No CPU limits for plugins; memory is only roughly capped with rlimit on Linux.
- Secrets live in a local encrypted file; OS keychain support isn't wired up.
- Windows has no OS sandbox, so "can run commands" there relies only on the fixed deny rules and the post-run check; the guard's path checks assume Unix paths, so the write-outside-workspace check isn't reliable on Windows.
- On macOS the command sandbox has so far only been tested end to end in CI (real Seatbelt).
- I've installed the Linux packages and the macOS .dmg myself. The Windows installer comes out of CI and hasn't been clicked through on a real machine yet.
- Builds are unsigned by default.

## About Anthropic

tidebot drives the Claude Code CLI installed on your machine, with your own API key (including plan keys such as Kimi Coding Plan). It is not affiliated with, endorsed by, or sponsored by Anthropic. Please follow the terms of Anthropic and of whichever model provider you use. "Claude" and "Claude Code" are trademarks of Anthropic.

## License

tidebot is released under the [GNU AGPL-3.0](LICENSE), version 3 only (SPDX: `AGPL-3.0-only`). Use it, change it, pass it on. The one catch: if you change it and let other people use it over a network (say, you open the WebUI to your team), you have to offer them your changed source too.

The source lives at [github.com/Zhengmingming1/tidebot](https://github.com/Zhengmingming1/tidebot). Installers and auto-update still come from [tidebot-releases](https://github.com/Zhengmingming1/tidebot-releases). The icons are Lucide (ISC). Dependency licenses are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). A copy you build from source never replaces itself with official binaries; it only tells you about new releases (see [docs/building.md](docs/building.md)). Please report security issues privately, as described in [SECURITY.md](SECURITY.md). Issues and PRs are welcome; [CONTRIBUTING.md](CONTRIBUTING.md) has the short version.

## Docs

- [Design plan](docs/final-plan.md)
- [Research report](docs/report.md)
- [Model providers](docs/providers.md)
- [Skill sets and workflows](docs/skills-workflows.md)
- [Capability packages](docs/capability-implementation.md)
- [Per-task cost controls](docs/task-cost-control.md)
- [Releases and packaging](docs/release.md)
- [Phase 0 measurements](docs/phase0-results.md)
