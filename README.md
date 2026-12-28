# tidebot

[![ci](https://github.com/Zhengmingming1/tidebot/actions/workflows/ci.yml/badge.svg)](https://github.com/Zhengmingming1/tidebot/actions/workflows/ci.yml) [![License: AGPL-3.0-only](https://img.shields.io/badge/license-AGPL--3.0--only-blue)](LICENSE)

[中文](README.md) · [English](README.en.md)

tidebot 是我给自己写的一个小工具：一个常驻在本机后台的进程，帮我定时去跑 Claude Code。

我有不少重复的活儿，比如每天早上看一眼仓库动态写个日报、同步 issue、清理日志。这些事交给 `claude -p` 都能做好，麻烦的是“定时”和“改需求”。cron 加 shell 脚本能跑，但想改点什么就得去翻 prompt，改坏了也回不去。

所以 tidebot 做的事情很简单：

- 每天早上 9 点，它替我写日报。哪天我想让它加上同比数据，直接在任务页里跟它说一句“以后加上同比”，它会整理成一条需求，我点确认，任务就多一个新版本。
- 改坏了？点一下旧版本就回去了，历史一直都在。
- 每天花多少钱有上限，到了就停，不会半夜烧掉一个月的额度。

它不是一个平台，也不打算变成平台。单用户、本地运行、一个二进制文件，空闲时大约占 35 MB 内存。

![首页](docs/images/zh-home.png)

## 怎么用：先跑通，再加限制

主线只有一条：**技能 → 运行或会话 → 采用 → 存为任务 → 需要时再加限制**。

- **先跑起来**。首页输入框写一句话，点「运行」跑一次，或点「对话」带进会话来回调。技能页每个技能都有「对话」：新建一个绑定这个技能的会话，点「改技能」后边用边让模型改技能草稿，满意了「保存为版本」，再点「采用」（采用前一定先问你）。一个会话里可以同时改好几个技能，每个技能各一份草稿。会话页左边的历史列会跟着别的窗口变：那边新开、正在回答或删掉的会话，这边半秒内就能看到。
- **三档权限**。运行、任务、会话、工作流都能选「只读 / 可修改 / 可执行命令」，新建时默认「可执行命令」：命令在系统沙箱里跑（macOS Seatbelt，Linux 需要 bubblewrap + socat；Windows 没有系统沙箱，会标出来并在第一次用时说明）。Linux 上 bubblewrap 被 AppArmor、内核设置或容器拦住时，会说清楚是哪一种，设置页给出能直接复制的命令。不选目录就在一个临时目录里跑，结束删除。无论哪一档，都不能改你本机 Claude Code 和其他 agent 的配置（`~/.claude`、`.mcp.json`、`CLAUDE.md` 等），也读不到 `~/.ssh` 这类凭据目录。
- **改了能撤销**。运行、任务和会话改了你目录里的文件都会记下来：运行页列出改了哪些，会话里每一轮的卡片上也有改动摘要。撤销前会先检查这些文件后来有没有被别的东西改过，改过的会标出来。
- **存为任务**。运行页和会话页都能「存为任务」，带上指令、目录、权限和推理强度，技能默认锁定到你采用的版本。新任务默认只手动运行；从指令里读出的时间只作为建议，点一下才会填上。工作流同样可以「定时 / 预算」。
- **限制是后加的**。新任务不设单次花费上限、不限执行时间；需要时再在任务里勾上单次 / 每日上限、超时，工作流也能加总预算。已有任务和工作流原来设的值保持不变。
- **导入先扫描**。技能库导入、Git 技能仓库安装和扩展安装用同一套来源和风险扫描：低风险直接导入，不弹确认；扫出高风险内容时列出命中的位置，勾选「我已看过，仍然导入」才会导入。
- 技能的自动分析和灰度默认关闭，放在技能页的「进阶」里。

![会话](docs/images/zh-chat.png)

## 截图

下面的截图都是按 1024×655 的窗口拍的，也就是我平时在 Mac 上开着的大小，用的是默认的石墨主题。数据是演示脚本造的，不是真账号。

任务列表。每行后面是最近 10 次运行的色块，名字旁边是标签，点一下标签就只看这一类；“失败中”能直接筛出最近没跑成功的任务；工作目录已经不在或会被拒的任务也会标出来。纯键盘也能用：`j`/`k` 选行，回车打开，`r` 立即运行。

![任务列表](docs/images/zh-tasks.png)

任务详情。和任务的对话就在需求页签里：你说的话会被拆成一条条需求，确认后才会生效。同一句话拆出来的几条可以一起确认，只生成一个版本；不想要的取消勾选就行。任务如果会启动工作流，运行页签里列的是工作流运行，不只是一个个节点；工作流运行那边也能看到是哪个任务触发的。运行页签里回答和上次一样的，状态旁边会打个 ✓，鼠标放上去能看到上次是什么时候。

![任务详情](docs/images/zh-task-detail.png)

版本树。每次确认就是一个新版本，回滚只是把“当前”指针挪回去，不会删任何东西；回滚后再改，就从那个版本分出一条新枝。

<img src="docs/images/zh-version-tree.png" width="420" alt="版本树">

运行时的实时日志。现在是写入即推送，新输出基本是秒到。复制、下载、全屏都在标题栏上，跑着的任务旁边有个“停止”，排队中的可以直接移出队列。日志里的密钥在写盘前就已经打码。

![实时日志](docs/images/zh-run-live.png)

跑完的运行有一张“最终回答”卡片：Markdown 按排版显示，也能切到源码、复制、下载成 .md。点“对比上次”会和这个任务上一次成功的回答逐行对比，回答一字没变就标一个“与上次相同”，运行列表、首页和任务概览的最近运行里也会在状态旁打个 ✓。工作流的执行页也有这张卡片，对比的是上一次执行。这次运行改了你目录里的文件的话，下面会列出改动，可以一键撤销。页面底部可以一键重跑，快速运行还能改了提示词再跑（按 `e`），或者直接存成定时任务。

![运行详情](docs/images/zh-run-detail.png)

运行对话框（首页的「技能与目录…」）。可以选主技能和辅助技能、服务商、推理强度、工作目录和权限档，再写提示词（选了技能会沿用它上次用的推理强度）；Ctrl+Enter（Mac 上 ⌘+Enter）直接跑。没提交的提示词会自动存草稿，关掉弹窗或刷新页面都还在。

![快速运行](docs/images/zh-quick-run.png)

花费页。每个模型按自己的价格算，订阅套餐只计 Token 不计钱。每日预算按你所在时区的零点重置（不是 UTC），超了会自动暂停任务并记一条事件。可以按任务、服务商、模型或标签看，点柱状图的某一天就只看那天，选中的时间段可以导出 CSV。

全局每日上限在「设置 → 预算」里设，管所有运行；任务还能单独设单次 / 每日上限。执行时间默认不限，要限就在任务里勾「限制最长执行时间」（1–1440 分钟，从拿到执行槽开始算，超时只停这一次）。

![花费](docs/images/zh-spend.png)

技能库。每行的「对话」会新建一个绑定这个技能的会话，▷ 直接运行一次。导入时先扫描，低风险直接导入；每个技能都能下载成 .zip，拿到另一台电脑上直接导入。

![技能库](docs/images/zh-skills.png)

Skill 的版本和 diff。任意两个版本可以对比，回滚同样只挪指针，10 秒内能撤销。任意版本都能单独下载。自动分析和灰度在页面底部的「进阶」里，默认关闭。

![Skill 版本对比](docs/images/zh-skill-diff.png)

按 Ctrl+K（Mac 上 ⌘K）打开命令面板，能搜任务、技能、运行记录，也能直接跑任务、跑按钮、切语言、换主题。只用键盘就够了，`?` 看全部快捷键。

![命令面板](docs/images/zh-palette.png)

外观。三套主题：“石墨”是默认的中性灰加蓝色强调，“潮汐”偏冰蓝，“午夜”是深一点的石墨色；每套都有浅色、深色和跟随系统。窗口缩放时导航和侧栏会自己收展，宽表格在自己的区域里横向滚动。在“设置 → 通用 → 外观”里切换，浏览器和桌面版共用这个设置。更多截图见 [三主题工作区](docs/ui-apple.md)。

![外观设置](docs/images/zh-appearance.png)

不想进设置的话，在命令面板里选“切换主题…”，上下移动时整个窗口跟着预览，回车保存，Esc 或点外面就恢复原样；直接输入“深色”“午夜”也行。

![命令面板切换主题](docs/images/zh-palette-theme.png)

午夜 · 深色长这样：

![午夜深色](docs/images/zh-dark.png)

设置按“通用 / 供应商 / 预算 / 价格目录 / 标签 / 安全 / 通知 / 网络 / 数据与备份 / 关于”分开，每一项都有自己的地址，比如 `#/settings/security/2fa`。两步验证可以直接在这里开：扫码、输一次验证码、存好恢复码，验证码没对上之前不会生效。改密码、看哪些设备登录着、把别的设备踢下线也在“安全”里。通知渠道（飞书、钉钉、企业微信、Telegram、邮件、Webhook）同样在这里加，粘贴地址会自动认出是哪家，保存前可以先发一条测试。

![设置](docs/images/zh-settings.png)

界面支持中文和英文，默认跟随浏览器，右上角可以切换。英文截图见 [README.en.md](README.en.md)。

## 能做什么

可以一直对话的定时任务。任务有 cron 计划，也可以手动跑。需求用大白话改，tidebot 把它拆成“新增 / 修改 / 删除”几类，并区分“永久生效”和“只对下一次生效”。比如“这次备份保留 10 天”只影响下一次运行，不会改动任务本身。和已有需求冲突时，会先让你选是替换还是共存。

技能组合与拖拽工作流。一个主技能可搭配多个辅助技能；把技能或组合拖到画布后，可连接条件分支、并行步骤及结果汇合，并查看每步输出与日志；并行步骤等别的步骤让出预算时标「等待预算」，每次运行记下是定时、手动还是 Webhook 触发的。画布占满整个窗口，流程设置和右侧步骤设置都能收起，「适应画布」按看得见的区域缩放。步骤用的技能被删了，工作流卡片和画布上会直接标出来，不用等跑失败才知道。[设计与使用说明](docs/skills-workflows.md)。

技能包维护（v0.2.1）。用 `tidebot.json` 声明必需或可选技能依赖，预览补全后明确采用；先做不调用模型的本地预检，再按需发起 AI 分析。包说明、验收样例、来源与升级影响均按版本保存，可选择任务或节点采用新版本，也可做付费的主技能/完整组合文本对照评测。已加载材料不等于模型实际使用了每个技能。[依赖、升级与评测指南](docs/skill-manifests.md)。

能力包。在「扩展 → 发现」或会话里搜能力包（技能、MCP 服务、依赖打包在一起），先看服务端生成的安装提议：固定来源和版本、依赖计划、扫描结果和权限，确认后才装，依赖下载单独确认。装好后可以绑到会话、任务、工作流节点或按钮上；密钥只在凭据表单里填，远程 MCP 走 OAuth 授权，会话里用到的 MCP 工具要你逐个批准。更新、回滚、导出、卸载都在「管理」里，模型发起的更新和卸载只会生成一张等你确认的卡片。从扩展包装的扩展可以「重新导入」新版扩展包，先看差异再确认，绑定不变、旧版本能回滚；审阅框没批准就关掉的扩展标成「待审阅」，不会运行；恢复了不含扩展文件的旧备份时，缺文件的扩展标「文件缺失」，能一键重新安装或重新导入。全部装在 tidebot 自己的数据目录里，不碰 Claude Code 的配置。[能力包说明](docs/capability-implementation.md)。

Skill 仓库（v0.2.1）。在「扩展 → 来源」里添加 GitHub、GitLab、Gitee 或公司 Git 的 HTTPS/SSH 仓库，安装前同样先扫描，浏览并批量安装完整技能目录；更新先下载，再明确采用，保留来源与历史版本。[仓库安装与更新指南](docs/skill-repositories.md)。

带版本的 Skill。可以导入 Claude Code 的 skill 目录，每次重新导入都是一个新版本。任务可以钉住某个 skill 版本，出问题了就回滚。

Skill 自动优化（可选，默认关，在技能页「进阶」里）。有三种模式：关、只提建议、灰度。灰度会拿一部分运行去试候选版本，在页面上并排比成功率、花费和耗时。它从不自己转正，转正要你点确认。

按钮和插件。插件和能力包一样在「扩展」里装。按钮就是一键预设：绑定一个任务或者一段 prompt，首页按你排好的顺序显示，可以拖，也可以用 Alt+方向键排。绑定的任务删了或技能不在了，按钮会标出来，点一下是去改绑，不会误跑。插件安装时按权限逐项勾选，高风险的默认不勾，装好以后也能单独收回某一项；有配置项的插件会给一个表单，密码类字段存进去以后就读不回来。

任务多了也好管。任务可以加标签，按标签筛、批量加删；可以导出成 JSON 拿到另一台机器导入（导入前逐条预览）。导入和复制出来的任务都是暂停的，标着「导入待启用」「副本待启用」，看过再启用。想歇一会儿，可以一键暂停全部定时，也可以只暂停某个任务 1 小时、4 小时或到明天 9 点，到点自动恢复。被自动暂停的任务会写明原因，比如连续失败或预算用完。

定时要准。调度按你设的时区算（“设置 → 通用”里能搜、能改），夏令时切换那天不会漏跑也不会多跑。笔记本用电池时可以把不急的任务往后放，磁盘快满时不启动新运行、腾出空间后自动恢复；待自动重试、接电后补跑和免打扰 / 暂停定时挂起的任务会直接显示在首页「接下来 24 小时」和任务页里，退出重启也不丢。

通知别太吵。成功通知会带上回答的开头几行，邮件带完整回答；也可以设成“只在回答有变化时才通知”，每天都一样的日报就不来打扰了，工作流任务也一样。定时运行失败后自动重试的话，只在最后一次也失败时发一条，写明重试了几次，正文带上服务商的原话。免打扰时段里攒下的通知（包括桌面横幅）在时段结束时汇总成一条发出来，超预算、熔断暂停这类急事照常马上发。每个通知渠道都显示最近一次发没发出去，连续失败 3 次会提醒你。

快速运行和重跑。不想建任务，就在首页输入框写一句话直接跑，或点「对话」进会话。跑完觉得不对，可以原样重跑，也可以改了提示词再跑，满意了再一键存成定时任务。正在跑的随时能停，排队的能直接移出队列，页面上会显示排在第几个。

花费上限（需要时再加）。一个全局每日上限管所有运行，没设就不限；任务可以再单独设单次 / 每日上限。每次运行前检查一次，排队的运行轮到它时会再查一次（排队期间预算用完就跳过），设了单次上限的运行再用 `--max-budget-usd` 兜底。同时跑的几个运行会先从剩余额度里各自预留，不会一起冲过上限。运行中每 5 秒存一次用量，进程崩了也不会丢账。

按模型算钱。每次运行按实际的 Token 用量、用对应模型的价格算，不再拿 Claude 官方价格一刀切；订阅套餐（比如 Kimi Coding Plan）只记 Token。价格表会每周自动同步一次（签过名的价格目录，来源和更新时间收在“设置 → 价格目录”里），花费页可以按任务、服务商、模型分别看，也能导出 CSV。

数据不会越堆越多。“设置 → 数据与备份”里能看到占了多少空间（会话、Claude Code 转录、扩展、技能仓库和运行临时目录都算在内），日志、运行记录和工作流运行各保留多久可以自己改，清理前先预览会删什么；超过保留期又从没用过的空会话会自动清掉。数据目录所在的盘快满时会提醒你。备份也在这里：列表以备份文件夹为准，不用的备份可以直接删（备份文件夹里的连文件一起删，存到别处的只从列表移除），新建备份从不覆盖已有文件。换机用备份恢复后，如果有任务或工作流的工作目录在新机器上不存在，会列出来提醒一次。

任意模型服务商。只要提供 Anthropic 兼容接口就能用。内置了 Anthropic 官方、Kimi（含 Coding Plan）、DeepSeek、智谱 GLM / Z.AI、通义千问 DashScope，还有本地网关 magpie。密钥只注入到 `claude` 子进程的环境变量里，不进数据库，也不写日志。服务商报错会按类别解释：额度用完、余额不足、模型没权限、内容审查拒绝、对话超出上下文这些重试也没用的，只跑一次就停，并附上服务商的原文；限流和网络问题照常重试。

占用不大。下面是 2026-11-12 在一台 Linux x86_64 机器上实测的数字（`go build -trimpath -ldflags="-s -w"`，即 `make build`；`scripts/measure.sh` 可以自己复现）：

| 项目 | 数值 |
|---|---|
| `agentd` 二进制（已 strip） | 23.8 MB |
| `agentctl` 二进制 | 4.1 MB |
| 空闲内存 RSS（不开 WebUI） | 约 35 MB |
| 空闲内存 RSS（开 WebUI） | 约 43 MB |
| WebUI 前端（JS + CSS，gzip 后） | 约 315 KB，不依赖 CDN 和框架；按内容哈希缓存，第二次打开不用再下载 |

比 10 月底那次测量大了不少：会话、能力包、工作流画布和三档权限都是这一个月加的，二进制多了约 6 MB，前端多了约 110 KB，空闲内存多了 6～12 MB。接下来的优化会盯着这块。接口返回的 JSON 也会压缩，运行列表 100 条从约 70 KB 降到 12 KB。

## 架构

```mermaid
flowchart LR
  subgraph you[你]
    CLI[agentctl]
    Browser[浏览器 WebUI]
  end
  subgraph agentd[agentd 常驻进程]
    IPC[本地 IPC<br/>Unix socket 0600]
    Web[WebUI 服务<br/>127.0.0.1 · 会话 + CSRF]
    Sched[调度器<br/>cron · 调度时区]
    Tasks[任务 / 需求修订]
    Ver[版本库<br/>不可变版本 + 指针]
    Cost[预算检查 + 按模型计价<br/>本地时区零点重置]
    Queue[排队 / 停止]
    Runner[Runner]
    Upd[更新检查<br/>价格目录同步]
    Notify[通知<br/>飞书 / 钉钉 / 企业微信 / Telegram / 邮件 / Webhook]
    DB[(SQLite)]
  end
  Claude[claude -p<br/>stream-json]
  Provider[模型服务商<br/>Anthropic / Kimi / DeepSeek / GLM / Qwen / magpie]
  Rel[tidebot-releases<br/>签名的 latest.json / prices.json]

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
  Runner -- 日志写入即推送 / SSE --> Web
  Upd -- 每天 / 每周 --> Rel
  Upd --> Cost
  Runner -- 完成 / 失败 / 回答摘要 --> Notify
```

## 下载

[![macOS (Apple Silicon / Intel)](https://img.shields.io/badge/macOS-Apple%20Silicon%20%7C%20Intel-black?logo=apple)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-macOS-AppleSilicon-Intel.dmg) [![Windows x64](https://img.shields.io/badge/Windows-x64-0078D6?logo=windows)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-Windows-x64-Setup.exe) [![Linux x64 (AppImage)](https://img.shields.io/badge/Linux-AppImage-FCC624?logo=linux&logoColor=black)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-Linux-x64.AppImage) [![Linux x64 (.deb)](https://img.shields.io/badge/Debian%2FUbuntu-.deb-A81D33?logo=debian)](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-Linux-x64.deb)

点你的系统就行。Mac 不分芯片，M 系列和 Intel 用同一个 .dmg。服务端、ARM 和 Docker 在 [Releases 页面](https://github.com/Zhengmingming1/tidebot-releases/releases/latest)，页面最上面有一张"下载哪个？"的表。
GitHub 的 README 没法自动识别你的系统，所以只能列出来让你挑。从 v0.1.1 起这些链接才有效，v0.1.0 请到 Releases 页面下载。

目前没签名：macOS 第一次打开要右键 → 打开（或 `xattr -dr com.apple.quarantine /Applications/tidebot.app`），Windows 弹 SmartScreen 时点"更多信息 → 仍要运行"。

## 安装

预编译的包在 [Releases](https://github.com/Zhengmingming1/tidebot-releases/releases) 页面，每个文件的 sha256 都在 `checksums.txt` 里。
不管装哪种，真跑任务都需要你自己装好 `claude` CLI。

- **服务端（agentd + agentctl）**：下载 `tidebot-server_<版本>_<系统>_<架构>.tar.gz`（Windows 是 `.zip`），解压后放进 PATH。
  Debian/Ubuntu 可以直接装 `.deb`：`sudo apt install ./tidebot-server_<版本>_amd64.deb`，然后 `systemctl --user enable --now tidebot`。
- **桌面版**：macOS 用 `.dmg`（通用包，Intel 和 Apple 芯片都行），Windows 用 `-Windows-x64-Setup.exe`（装到当前用户，不要管理员权限），
  Linux 用 `.deb` 或 `.AppImage`（AppImage 没打包 WebKitGTK，系统里得有 `libwebkit2gtk-4.1`）。
  没签名的话 macOS 第一次打开要右键 → 打开，Windows 会弹 SmartScreen。
- **Docker**：`docker pull ghcr.io/zhengmingming1/tidebot:latest`（或指定版本号，比如 `0.2.14`）。镜像里没有 `claude` CLI，怎么加见 [docs/release.md](docs/release.md)。

自动更新：桌面版和服务端每天查一次新版本（“设置 → 关于 → 更新”里可以关）。也可以手动 `agentctl update check` / `agentctl update apply`：先验更新清单的签名和安装包的 sha256，再原地替换（旧文件留成 `.prev`），新版本 90 秒内起不来会自动回滚。`.deb`、Docker 这类由包管理器管的安装只提示，不自动替换。国内连 GitHub 慢的话，“设置 → 网络”里可以配代理和下载镜像。

“设置 → 关于”里能看到有没有新版本和这一版的更新说明，点“更新”会先在应用里弹一个确认框，然后下载、校验、替换、重启，进度都显示在这一栏里。

![更新](docs/images/zh-update.png)

**还在用 macOS 桌面版 0.1.7 的话，需要手动装一次。** 0.1.7 的 Mac 版里“更新”按钮点了没反应（WKWebView 不支持 `window.confirm()`，0.1.8 已经改成应用内的确认框）。步骤：点菜单栏的 tidebot 图标 → 退出；下载新的 [.dmg](https://github.com/Zhengmingming1/tidebot-releases/releases/latest/download/tidebot-desktop-macOS-AppleSilicon-Intel.dmg)，把 tidebot.app 拖进“应用程序”替换旧的；第一次打开时右键 → 打开，或者在终端执行 `xattr -dr com.apple.quarantine /Applications/tidebot.app`。数据不受影响。之后的版本在应用里点“更新”就行。

## 快速开始

需要 Go 1.26 以上。真跑任务需要本机装好 `claude` CLI；只想看看的话，仓库里带了一个假的 `claude`，不花钱。

```bash
git clone https://github.com/Zhengmingming1/tidebot.git
cd tidebot
make build                     # 生成 bin/agentd 和 bin/agentctl

export TIDEBOT_HOME=$HOME/.tidebot
./bin/agentd &                 # 启动守护进程
./bin/agentctl status
```

想直接看界面的话，有一个演示脚本，会用假的 claude 起一个独立实例并填好演示数据：

```bash
scripts/demo-webui.sh          # 打开 http://127.0.0.1:17421，密码 demo-pass-99
```

自己的实例要开 WebUI 的话：

```bash
./bin/agentctl auth set-password   # 按提示输入两次（不回显）；脚本里用 --password-env 变量名，或从标准输入传一行
./bin/agentctl webui on        # 默认只监听 127.0.0.1:7420
```

## 配置服务商

最省事的是在 WebUI 的「设置 → 供应商」里加：选一个预设（Anthropic、Kimi、DeepSeek、智谱、Qwen 等），填 Key，点「测试连接」。Key 加密存在本机，页面上只显示「已配置」和后 4 位，保存后就读不回来了。

每个服务商都要填 Key（Anthropic 官方填 API key）。tidebot 的运行不用 Claude Code 的订阅登录（`claude login`），也不会读、复制或转发它：运行以 `--bare` 启动，这时 Claude Code 只认服务商的 Key，不读登录信息和钥匙串。Claude Code 在运行里产生的状态（使用统计、会话记录等）写在 tidebot 自己的数据目录（`CLAUDE_CONFIG_DIR=<数据目录>/claude-config`），所以你本机的 `~/.claude`、`~/.claude.json` 和订阅登录都不受影响。

也可以用环境变量，不要把密钥写进配置文件。变量名是 `TIDEBOT_API_KEY_<服务商 ID>`，Kimi Coding Plan 也认 `KIMI_API_KEY`。

```bash
export TIDEBOT_API_KEY_DEEPSEEK=...      # 你自己的 key
export TIDEBOT_DEFAULT_PROVIDER=deepseek
```

内置的服务商 ID：`anthropic`、`kimi`、`kimi-cn`、`kimi-coding`、`kimi-coding-intl`、`deepseek`、`zhipu`、`zai`、`qwen`、`qwen-coding`、`qwen-coding-intl`、`magpie`。各家的接口地址和出处见 [docs/providers.md](docs/providers.md)。

想加别的服务商，在 `$TIDEBOT_HOME/providers.yaml` 里写：

```yaml
providers:
  - name: my-gateway
    base_url: https://example.com/anthropic
    auth_env: ANTHROPIC_AUTH_TOKEN
    secret_env: MY_GATEWAY_KEY
    model: some-model
```

其他常用配置写在 `$TIDEBOT_HOME/config.yaml`：

```yaml
default_provider: kimi-coding
max_concurrency: 2
timezone: Asia/Shanghai      # 显示时间和每日预算重置都用它，不填就跟随系统
webui_addr: 127.0.0.1:7420
shutdown_grace: 5s           # 退出时等正在跑的任务收尾多久，超时就停下并记为「已停止」
```

任务、技能、按钮、插件和触发器现在都能在 WebUI 里建：技能直接拖 zip 或文件夹进去，任务的定时可以选「每天 / 工作日 / 每周」，会列出接下来几次在本地时区的运行时间。新建任务时写完提示词，名字会自动帮你填一个；提示词里写了时间的话会给出定时建议，点一下才会填上，默认只手动运行；加服务商时直接粘贴 Base URL 或一段环境变量也能认出来。弹窗里有没保存的修改，按 Esc 或点外面会先问你要不要放弃。下面的命令行照样能用。

技能导入支持 `.zip`、`.skill`、`.tar.gz` / `.tgz` 和文件夹。除了直接包含 `SKILL.md` 的技能目录，也能识别插件包里的 `skills/<名称>/SKILL.md`，以及外面再包一层下载目录的结构。预览会显示识别到的目录，只导入该技能及其附属文件；插件 hooks 等配置不会启用。包内有多个技能时会列出候选目录，请分别选择对应的技能子目录导入。导入不会安装脚本依赖或配置外部服务凭据。

## 命令行示例

```bash
# 建一个每天 9 点跑的任务
agentctl tasks create --name "日报" --prompt "总结今天仓库里的提交和 issue" \
  --cron "0 9 * * *" --workspace ~/work/repo
# 默认可执行命令（系统沙箱里）；--mode read|edit 改权限，--effort、--skill <技能ID> [--skill-version <版本>] 与 WebUI 表单一致

# 用大白话改需求，然后整批确认（只生成一个版本）
agentctl amend propose --task <task_id> --text "以后加上同比数据；表格放在最前面"
agentctl amend confirm --batch <amendment_id>
agentctl amend confirm --batch <amendment_id> --only <req_id>   # 只确认其中几条

# 看版本、回滚
agentctl tasks versions --id <task_id>
agentctl tasks rollback --id <task_id> --version <version_id>

# Skill
agentctl skills import --name weekly-report --dir ./skills/weekly-report
agentctl skills pin --task <task_id> --skill <skill_id> --version <version_id>

# 预算
agentctl spend summary
agentctl spend set-budget --scope global --max-usd 5

# 备份：列出 / 新建（--out 存到别处，--with-secrets 从环境变量 TIDEBOT_BACKUP_PASSPHRASE 读口令）/ 删除
agentctl backup ls
agentctl backup create --out /mnt/usb/tidebot.agentbak
agentctl backup delete <backup_id>   # 备份文件夹里的连文件一起删；存到别处的只从列表移除

# 手动跑一次；跑着的或排队的可以停掉
agentctl tasks run --id <task_id>
agentctl runs stop --id <run_id>
```

命令行的提示信息也有中英文，跟随系统语言，或者用 `TIDEBOT_LANG=zh-CN` / `TIDEBOT_LANG=en` 指定。

## 桌面版（试验中）

`cmd/tidebot-desktop` 是个托盘程序，核心直接跑在同一个进程里，窗口通过 webview 的进程内资源服务读 WebUI，不开端口。
窗口最小 1024×655，下次打开还是上次的大小、位置和最大化状态。关掉窗口只是藏到托盘，定时任务照跑。托盘菜单从上到下是：出问题时才出现的问题区（核心没响应、今日预算用完、最近一小时有失败），正在运行几个任务，前 5 个按钮，“暂停全部调度”，局域网访问，打开窗口，退出。
图标有三种状态：空闲、运行中、有问题。核心挂掉的话，托盘大约 3 秒内就会显示出来。
失败、需要确认、超预算、熔断暂停都会弹系统通知；定时运行成功默认不弹，跟着任务的「成功时也通知」走，自己点的运行跑完照常提醒。免打扰时段里不弹，结束时弹一条汇总。菜单语言跟 WebUI 里的语言设置走，没设就跟系统。
导出 CSV、下载日志和技能时走系统自带的保存对话框，存完可以直接“在文件夹中显示”；“设置 → 数据与备份”里能一键打开数据文件夹。浏览器标签页的图标上会带个小角标，有任务在跑或刚失败一眼就能看到。

```bash
scripts/build-desktop.sh linux        # 需要 Go 1.26、libgtk-3-dev、libwebkit2gtk-4.1-dev
bin/tidebot-desktop --autostart enable --hidden   # 登录自启，启动时藏在托盘
```

老实说：我平时在 Linux 和 Apple 芯片的 Mac 上用。Windows 版能在 CI 里编出来、打成安装包、跑完测试，但我没在真机上点过。
它用的是 Wails v3 beta，还会变。内存也不小，WebKit 加起来四五百 MB（核心本身十几 MB），数字在 docs/phase0-results.md。

## 现状

这是一个人维护的个人项目，还在早期。

已经能用的：

- 定时调度（可改调度时区，夏令时安全）、手动运行、快速运行、并发上限、超时；全部或单个任务限时暂停；用电池或磁盘快满时推迟运行；运行可停止，排队可移出；失败重试（退避）、连续失败 3 次熔断、停机后补跑、重叠策略；退出时等正在跑的收尾
- 运行详情和工作流执行页显示最终回答和触发方式，可和上次对比，相同的在列表里打 ✓；一键重跑、改后重跑、存为任务；复制任务；提示词自动存草稿
- 任务标签、最近 10 次运行一览、“失败中”筛选；任务导出导入；运行列表按时间与「有变化」筛选、搜索片段、导出 CSV / JSONL（含回答对比上次）
- 任务的不可变版本和回滚，版本树
- 自然语言修改需求：拆成结构化条目、冲突检测、整批确认；条目攒多了会提议合并
- Skill 导入、版本、钉住、回滚；自动优化（关 / 只建议 / 灰度三种模式），灰度变差会自动撤回
- 全局每日花费上限（没设就不限）加任务级单次 / 每日上限，按本地时区零点重置；按模型价格计费，价格目录每周自动同步；花费导出 CSV
- 执行防护：只读 / 可修改 / 可执行命令三档权限；可执行命令在系统沙箱里跑（macOS Seatbelt、Linux bubblewrap），固定拒绝改 Claude Code 和其他 agent 的配置、读 `~/.ssh` 这类凭据目录、`sudo`、强推和 `curl | sh`；运行后检查 agent 配置有没有被改；外部输入按数据包裹
- 会话：绑定技能来回调，在会话里改技能草稿（可以同时改多个技能）、试跑、保存为版本、手动采用，再存为任务；历史列跟着别的窗口实时更新；每轮可选推理强度，并显示这一轮实际用的服务商和模型；对话超出模型上下文后可以开新上下文接着聊
- 改动记录和撤销：运行和会话每一轮改了哪些文件都记下来，撤销前先预检
- 能力包：安装提议、依赖计划、风险扫描、凭据表单、远程 MCP OAuth、MCP 工具逐个批准，更新 / 回滚 / 卸载
- 插件：独立进程，JSON-RPC 走 stdio，按版本安装，权限逐项批准，崩 3 次熔断；能提供 MCP 工具和触发器
- 触发器：webhook（token 或 HMAC 签名）、文件变动、邮件和 IM（通过插件）；工作流包导入导出
- 通知：邮件、webhook、飞书、钉钉、企业微信、Telegram，在设置页直接添加和测试；带回答摘要、可只在回答有变化时通知；显示每个渠道的发送结果，连续失败会提醒；免打扰时段和每日汇总
- 备份（`.agentbak`，含已安装扩展的各版本文件，带口令才会包含密钥）和恢复（`agentd restore`），设置页或 `agentctl backup` 列出、新建、删除，日志清理、运行概况和 Prometheus `/metrics`
- 沙箱试跑：拷一份工作目录跑，记到 dry_run 预算桶，告诉你改了哪些文件
- WebUI 中英文，CI 里会检查两份词条的 key 是否一致；石墨 / 潮汐 / 午夜三套主题，各有浅色深色，可跟随系统；命令面板和快捷键；通知按“失败 / 需要我确认 / 其他”分组
- 登录可开两步验证（TOTP），带一次性恢复码；连续输错会告诉你还要等多久；可改密码、查看并退出其他已登录设备
- 桌面版（托盘 + 窗口）
- Linux、macOS、Windows 上 CI 每次提交都跑测试；Windows 用命名管道做本地 IPC；命令沙箱在 Linux（bubblewrap）和 macOS（Seatbelt）上用真 Claude Code 跑端到端测试；CI 里还会用 gitleaks 扫一遍完整历史，防止把密钥提交进来
- 自动更新：签名的更新清单 + sha256 校验，失败自动回滚；支持系统代理和下载镜像
- 数据占用一览、保留天数可调、清理预览、磁盘空间不足提醒

还没做好的：

- 需求拆分默认用本地的规则（按分号拆），要用模型来拆需要设 `TIDEBOT_AMEND_AI=1`，效果还在调
- 插件的 CPU 限制没做；内存只在 Linux 上用 rlimit 粗略限制
- 密钥存在本地加密文件里，系统钥匙串还没接
- Windows 没有系统沙箱，「可执行命令」只靠固定拒绝规则和运行后检查兜底；防护规则里的路径判断按 Unix 路径写的，Windows 上写文件越界检查不可靠
- macOS 上的命令沙箱目前只在 CI 里用真 Seatbelt 端到端测过
- Linux 包和 macOS 的 .dmg 我自己装过；Windows 安装包是 CI 打出来的，还没在真机上点开试过
- 默认不签名

## 关于 Anthropic

tidebot 调用的是你本机安装的 Claude Code CLI，用的是你自己的 API key（包括 Kimi Coding Plan 这类套餐的 Key）。它和 Anthropic 没有任何关系，没有得到 Anthropic 的认可或赞助。请按 Anthropic 和你所用模型服务商的使用条款来用。“Claude”和“Claude Code”是 Anthropic 的商标。

## 许可证

tidebot 用 [GNU AGPL-3.0](LICENSE) 发布，只限这一个版本（SPDX: `AGPL-3.0-only`）。随便用、随便改、随便转发都行。只有一个要求：如果你改了它，又通过网络给别人用（比如把 WebUI 开给团队），也得把改过的源码给他们。

源码在 [github.com/Zhengmingming1/tidebot](https://github.com/Zhengmingming1/tidebot)。安装包和自动更新还是走 [tidebot-releases](https://github.com/Zhengmingming1/tidebot-releases)。界面图标来自 Lucide（ISC），依赖的许可证见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。自己从源码编译的版本不会自动替换成官方安装包，只会提示有新版，详见 [docs/building.md](docs/building.md)。安全问题请按 [SECURITY.md](SECURITY.md) 私下报告。欢迎提 issue 和 PR，先看看 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 文档

- [方案设计](docs/final-plan.md)
- [调研报告](docs/report.md)
- [模型服务商说明](docs/providers.md)
- [技能组合与工作流](docs/skills-workflows.md)
- [能力包](docs/capability-implementation.md)
- [任务花费控制](docs/task-cost-control.md)
- [发布和打包](docs/release.md)
- [阶段 0 实测](docs/phase0-results.md)
