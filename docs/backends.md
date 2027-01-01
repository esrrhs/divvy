# 接管其他 Agent 应用

divvy 只做两件事：**持有上层对话**、**操作底层 Agent 应用的窗口**。它不代理这些应用的 API，也没有自己的模型/任务树/工具循环。

```
你在 divvy 里对话
  └─ 当前执行者 qoder：divvy 把请求输入 Qoder 窗口，读取它的输出
       ├─ 手动切换 → workbuddy：下一轮带上会话摘要
       └─ qoder 额度用尽 → 按备选链自动切换到 workbuddy，重试本轮
```

## 快速开始

```bash
./bin/divvy -workdir ./ws -backend qoder -backend-fallback workbuddy,trae
```

桌面窗口里（或 `-web` 浏览器）：

1. 「新对话」选项目目录和执行者（auto / qoder / workbuddy / trae / dumate / minimax / 自定义）。
2. 正常发消息。底层应用在自己的窗口里干活；divvy 只负责输入和读取。
3. 标题栏的「执行者」下拉框可随时切换（执行中禁用；先中止或等完成）。切换后下一轮自动带上会话摘要。
4. 当前应用报告额度/套餐用尽时，divvy 按备选链切换并**重试同一轮**；全部失败才报错，对话保留。
5. 运行中可以点「中止本轮」；外部 Agent 不支持中途插入指令。

## auto 执行者

`auto` 是 divvy 的伪执行者，不是某个应用：

- 新建时按 `workbuddy → trae → dumate → minimax → qoder` 的顺序挑第一个可用的 Agent（Qoder 放最后，避免默认抢占你正在用的编辑器）。
- 把其余 Agent 自动设为备选链；当前 Agent 不可用或额度/套餐用尽时，自动切到下一个可用者，**保留上层全部消息**，并把摘要和同一轮请求交给它重试。
- 手动切到具体 Agent 会关闭 auto；再切回 `auto` 会重新开启。
- 模型不由 divvy 固定：auto 只是“不指定模型”，每个应用继续用它自己的 Auto/默认模型设置。这样不会因为各家模型菜单版本不同而点错。

对话视图里的 `backend_auto: true` 表示自动模式，`backend` 仍是当前真正执行的应用；切换记录在 `backend_switches` 里。

## 两种驱动

| 驱动 | 适用 | 原理 |
|---|---|---|
| `gui` | Qoder（Qoder CN）等暴露 UIA 的应用 | Windows UI Automation：读文本树、ValuePattern/发送按钮/剪贴板输入 |
| `cdp` | WorkBuddy、Trae、DuMate、MiniMax Code | 用 `--remote-debugging-port=<port>` 拉起应用，通过 DevTools Protocol 读写 DOM |

内置执行者：

| 名称 | 驱动 | 端口 | 关键适配 |
|---|---|---|---|
| `qoder` | gui | - | Qoder CN（Qt+Chromium 外壳）；自动以 `Chrome_RenderWidgetHostHWND` 子窗口为 UIA 根；输入框支持 ValuePattern；发送走按钮/Enter |
| `workbuddy` | cdp | 9223 | 助手正文 `.cr-markdown` |
| `trae` | cdp | 9224 | 目标页 `solo-lite.html`；先点“新建任务”；Enter 发送；正文 `core-finish-card__summary` |
| `dumate` | cdp | 9225 | 发送按钮 `title="发送"`；首页示例文案用 `replace_draft` 覆盖；正文 `messageWrapper` 内最后一段 markdown |
| `workbuddy` | cdp | 9223 | 正文根 `[data-assistant-content]`，合并多个 `.cr-markdown`；`iframe.cr-widget-iframe` 图示会截图内联 |
| `minimax` | cdp | 9226 | 无发送按钮，`submit_key: Enter`；正文 `mavis-answer-flow`；首页常驻“升级套餐”不参与额度判断 |
| `doubao` | gui | - | 豆包工作；页面只开放部分 DevTools 协议（可 attach、`Runtime.evaluate` 无响应），改走 UIA；输入区自绘、没有 Edit 控件，按坐标 `click_x/click_y=0.5/0.9` 点击后粘贴；签到卡片在窗口左下角，自绘界面无辅助功能控件，按坐标 `xy=238,110` 点白底「立即签到」按钮，靠前后截图里按钮消失确认 |

CDP 模式仍然是“操作界面”：divvy 在页面里聚焦输入框、`Input.insertText` 写请求、点击应用的发送按钮，再读取助手消息容器的文本（WorkBuddy 是 `.cr-markdown`）。不调用任何业务 API。

WorkBuddy 的要求：

- divvy 启动它时会自动带 `--remote-debugging-port=9223`；
- 如果它已经在运行但不是 divvy 拉起的（没有调试端口），divvy 会**自动结束该进程并带调试参数重启**（内置 profile 默认 `restart_if_running: true`）。应用里未完成的任务会保留在它自己的历史里；
- 不想让 divvy 重启正在运行的应用时，把 profile 的 `cdp.restart_if_running` 设为 `false`，此时需要自己先退出应用；
- 调试端口只监听 `127.0.0.1`，但本机进程能连上它；这是 CDP 驱动的前提；
- **WorkBuddy 5.14.2 起正式包会主动剥掉 `--remote-debugging-port`**（启动时 `stripBlockedDebugLaunchArgs` 移除 remote-debugging-* / inspect-* / debug-* 全部开关，正式包里只剩 `NODE_ENV=development` 这一个口子，而 dev 模式会切换到独立的登录存储，等于未登录）。因此对话驱动（CDP）在这些版本上不可用；**一键签到不受影响**：拿不到调试页面时 divvy 改走窗口 OCR——截图放大 3 倍后用 Windows 自带 OCR 读出 `checkin.pattern` 匹配的按钮文字，按坐标点击，再读一次确认（成功提示或入口消失）。日志里对应 `checkin port never opened` → `checkin ocr entry` → `checkin outcome mode=ocr`。

## 适配一个新平台（Surface 接口）

轮次策略（交接摘要、发送、轮询、稳定判定、实时输出、额度、截断）全部在 `pkg/backends/surface.go` 的 `RunTurn` 里；平台只需要实现“操作界面”的原子动作：

```go
type Surface interface {
    Open(ctx) error                                  // 启动/连接/等输入框就绪
    Begin(ctx) (fresh bool, initial Observation, error) // 拍基线；fresh 表示应用没有活动线程
    Draft(ctx) (string, error)                       // 输入框里尚未发送的文本（读不到返回 ""）
    Write(ctx, text) error                           // 把完整提示词放进输入框，不提交
    Submit(ctx) (bool, error)                        // 发送；false = 界面还没准备好，RunTurn 会重试
    Observe(ctx) (Observation, error)                // 最新回复 / 是否生成中 / UI chrome
    Close() error
}
type Observation struct {
    Reply  string // 本轮最新的助手文本（Surface 负责剥掉用户 prompt 回显）
    Busy   bool   // 仍在生成
    Chrome string // 标题/按钮/aria，用于额度判断
}
```

`Begin` 返回的 `initial` 只使用 `Busy`/`Chrome`，用于发送前检查；`Reply` 会被忽略。`RunTurn` 负责：

- 切换/重启时把 `Handoff` 和请求合成一条消息；
- `Write` 后 `Submit`，发送按钮未就绪会重试 5 次；
- 按 `poll_millis` 轮询，`settle_seconds` 稳定且 `Busy=false` 才结束；
- 每次文本变化推 `onUpdate`（上层 UI 的实时输出）；
- 用 `quota.patterns` 扫“新增回复 + Chrome”，命中就交给服务端切换备选 Agent；
- 按 `output.max_chars` 截断。

新增平台只需三步：

1. 在 `pkg/backends/<platform>` 实现 `Surface`（可参考 `gui` 的 UI Automation 版和 `cdp` 的 DevTools 版）；
2. 在 profile 里选一个 `kind`，配置 `launch` / 选择器 / `timing` / `quota`；
3. 在 `cmd/divvy/main.go` 注册这个 kind 的工厂。

server、Web UI、切换/额度逻辑都不用改。

## 它怎么“操作 app”

`pkg/backends/gui` 在 Windows 上通过 **UI Automation** 驱动窗口，PowerShell 仅作为免 CGO 的 UIA 客户端：

1. **找窗口**：枚举可见顶层窗口，按 `process_names` / `window_title` 匹配；找不到时按 `launch` 里第一个存在的可执行文件启动，最多等 `launch_wait_seconds`。
2. **读快照**：遍历 UIA 树，收集 Text/Document 可见文本、可编辑控件、按钮名。结果以 Base64(UTF-8) 传回，避免 PowerShell 管道弄乱中文。
3. **发送前检查**：还有「Stop/停止」按钮就拒绝输入（避免两轮交错）；UI 控件/标题命中额度模式就直接返回额度用尽（不会先往死掉的输入框里打字）。历史对话文字不参与额度判断。
4. **输入**：优先用 `ValuePattern.SetValue` 直接写输入框——不抢焦点、不碰剪贴板；不支持时回退到“写临时文件 → 剪贴板 → Ctrl+V”，发送前校验前台窗口，抢不到就报错（绝不把按键发给别的窗口）。
5. **提交**：优先找应用自己的发送按钮（`input.send_button` 正则），用 `InvokePattern` 触发；找不到才按 `{ENTER}`（需要前台）。
6. **等完成**：每隔 `poll_millis` 读一次文本；新增文本连续 `settle_seconds` 不变、且没有生成中按钮，才算结束。
7. **取回复**：与发送前快照做最长公共前缀比较，只取新增部分，剥掉用户消息回显；截断到 `max_chars` 后写回上层对话。
8. **额度检测**：新增文本/标题/按钮命中 `quota.patterns` 就返回 `ErrQuotaExceeded`，由服务端切换备选 Agent。

上层对话始终由 divvy 保存；应用只是执行者，所以切换不会丢上下文。

## 交接

切换（手动或额度自动）后，下一轮发给新应用的提示词是一整条消息：

```
【divvy 会话接管说明】
你正在接手一个原先由 qoder 执行的进行中会话，现在由你（workbuddy）继续……
工作目录：/path/to/ws
上层对话摘要：……（最近 6 轮完整；更早压缩；按 32KB 预算从近到远保留）
最近工作日志：……
完整上层对话记录（只读）：<workdir>/.divvy/handoffs/<conv>.md
接手要求：工作区里的文件才是事实来源；先检查再动手；不要重复已完成的工作；摘要不够时读完整记录；直接处理本轮请求。
---
本轮请求：
<你刚发的那句话>
```

交接摘要来自 divvy 自己的消息记录（`pkg/backends/handoff.go` + `conversationMemory`）。长会话不会把最近内容截掉：最近 6 轮永久保留，更早轮次按预算从近到远填充，超出后明确写“最早的 N 轮已省略”。

同时会把**完整未压缩**的上层对话写成 Markdown 到 `<workdir>/.divvy/handoffs/<conv>.md`，并在交接说明里给出绝对路径；该目录自带 `.gitignore`，不会进项目提交。这样摘要被截断、或早期关键决定被省略时，新 Agent 仍能读全文。工作区不可写时回退到 `<datadir>/handoffs/`。

同一个应用连续对话时只发新请求；divvy 重启、窗口换了、或 profile 设了 `always_handoff` 时会重新带上摘要和完整记录路径。


## 工作区与权限预置

每个新会话第一次交给某个底层应用时，divvy 会先在该应用里建立干净任务，再设置工作区和完全访问权限，然后才输入本轮请求。同一会话后续轮次复用该任务；切换到别的应用/会话时重新准备。权限每一项都会复查，发现被改回非完全访问会自动改回。

CDP 应用在 `cdp.setup` 里配置（按钮字段可以是 CSS 选择器，其余是可见文本正则）；GUI/Qoder 在顶层 `setup` 里配置，字段一律按 UIA 控件名正则匹配：

| 字段 | 含义 |
|---|---|
| `new_task_button` / `new_task_text` | 新建任务按钮 |
| `workspace_button` / `workspace_button_text` | 当前工作区/项目选择器 |
| `workspace_option` | 菜单里的“新建项目/选择本地文件夹”等入口 |
| `workspace_input` | 自定义创建项目弹窗里的名称输入框 |
| `workspace_pick_button` / `workspace_confirm` / `workspace_trust` | 弹窗里的“添加本地文件夹/创建项目/信任文件夹”等步骤 |
| `permission_button` / `permission_button_text` | 权限下拉入口 |
| `permission_full` | 完全访问选项文本（WorkBuddy“允许完全访问”、DuMate“完全访问”、MiniMax“始终授权”、Trae“完全访问”） |

原生文件夹选择由 `folder_pick.ps1` 通过 Win32 消息完成：找到系统目录框里的路径 Edit → `WM_SETTEXT` 写入工作目录 → 点击“选择文件夹”，不使用键盘/剪贴板，因此中文输入法不会劫持输入。已验证 DuMate / MiniMax / Trae / WorkBuddy 能从零创建/切换工作区并完成一轮对话。

WorkBuddy 首页 composer 是 Slate；profile 开启 `editor_input`，直接调用页面里的 Slate editor 插入文本，绕过输入法、隐藏窗口和合成事件限制。已真机验证新任务/工作区/完全访问和对话回复。Qoder 走 GUI/UIA 驱动：profile 顶层 `setup` 用控件名正则做对等预置（新对话、打开文件夹、完全访问/始终允许）；失败策略与 CDP 一致——工作区失败只记 warning，权限失败仍是硬错误。默认正则按常见 Qoder CN 文案配置，真机控件名不同时用 `backends.json` 覆盖；本仓库的 GUI setup 测试用假 UIA 对象覆盖，未在真实桌面验证。

## 内置应用

内置的 `qoder` / `workbuddy` / `trae` / `dumate` / `minimax` 只是常见进程名、窗口标题和安装路径的起点；窗口不存在时 divvy 会按 `launch` 自动启动应用。不同版本/汉化/企业定制可能不同，用配置文件覆盖（`<datadir>/backends.json` 或 `-backends-config`）：

```json
{
  "backends": {
    "qoder": {
      "process_names": ["Qoder"],
      "window_title": "(?i)qoder",
      "launch": ["%LOCALAPPDATA%\\Programs\\Qoder CN\\Qoder CN.exe"],
      "input": { "strategy": "auto", "click_x": 0.5, "click_y": 0.9 },
      "output": { "max_chars": 20000 },
      "timing": {
        "poll_millis": 1500,
        "settle_seconds": 8,
        "min_wait_seconds": 3,
        "timeout_seconds": 2400
      },
      "busy_patterns": ["^(停止|取消|Stop|Cancel)$"],
      "quota": { "patterns": ["(?i)额度.{0,12}(用完|不足|耗尽)", "(?i)usage limit"] }
    },
    "my-agent": {
      "process_names": ["MyAgent"],
      "window_title": "(?i)my agent",
      "launch": ["C:\\Tools\\MyAgent\\MyAgent.exe"],
      "input": { "strategy": "automation_id", "automation_id": "prompt-input" }
    },
    "workbuddy": {
      "kind": "cdp",
      "process_names": ["WorkBuddy-app"],
      "window_title": "(?i)work\\s*buddy",
      "launch": ["D:\\Program Files\\wb\\WorkBuddy\\WorkBuddy.exe"],
      "launch_args": ["--remote-debugging-port=9223"],
      "cdp": {
        "port": 9223,
        "composer": "[contenteditable=\"true\"]",
        "send_button": "button[aria-label=\"发送\"]",
        "assistant": ".cr-markdown"
      }
    }
  }
}
```

| 字段 | 作用 |
|---|---|
| `kind` | `gui`（UI Automation，默认）或 `cdp`（DevTools Protocol） |
| `process_names` | 进程名（不区分大小写） |
| `window_title` | Go 正则，匹配窗口标题（与进程名是“或”关系） |
| `launch` | 找不到窗口时依次尝试的可执行文件；支持 `%VAR%` / `$VAR` |
| `launch_args` | 启动 `launch` 时附加的参数（CDP 模式必须带调试端口） |
| `cdp.restart_if_running` | 应用已在运行但没有调试端口时，是否自动结束并用调试参数重启；内置 CDP profile 为 `true` |
| `always_handoff` | 每轮都带会话摘要（应用经常丢线程时用） |
| `reply_root` | 整个助手消息的 CSS 选择器；设置后合并其中所有 `assistant` 文本块，避免只取最后一段 |
| `reply_widget` | 消息里的 iframe/widget 选择器；完成时滚动到可见位置截图并内联为图片，失败则保留文本 |
| `input.strategy` | `auto`（UIA 找可编辑控件）/ `automation_id` / `click` |
| `input.automation_id` / `name_regex` | 缩小输入控件范围 |
| `input.click_x` / `click_y` | 窗口比例坐标（0~1），UIA 找不到输入框时的兜底 |
| `input.submit_keys` | 键盘回退时发送的按键，默认 `{ENTER}` |
| `input.send_button` | 发送按钮名正则；命中则用 UIA `Invoke`，不需要前台 |
| `cdp.port` | DevTools 调试端口 |
| `cdp.composer` | 输入框 CSS 选择器（默认 `[contenteditable="true"], textarea`） |
| `cdp.send_button` | 发送按钮 CSS 选择器 |
| `cdp.assistant` | 助手消息 CSS 选择器；留空则退化为整页文本差分 |
| `cdp.target_url` | 目标页 URL 正则（应用暴露悬浮按钮等辅助页时用这个锁定真正页面） |
| `cdp.new_chat_button` | 输入框不可见时先点击的“新建任务”按钮选择器 |
| `cdp.replace_draft` | 发送前全选并覆盖输入框已有内容（应用预填示例文案时用） |
| `cdp.submit_key` | 没有发送按钮时用于提交的按键（如 `Enter`） |
| `output.max_chars` | 写回上层对话的回复上限（默认 20000） |
| `timing.*` | 轮询 / 稳定判定 / 最短等待 / 单轮超时 / 等应用启动 |
| `busy_patterns` | 仍处于生成中的按钮名（正则） |
| `quota.patterns` | 判定“额度用尽”的正则 |
| `checkin.enabled` | 声明这个应用真的每天有奖励。只有声明过的应用才会出现在「一键签到」里：驱动类型本身对所有同类应用都支持签到流程，不声明的话普通对话窗口也会被拉进去，结果只能是“找不到入口” |
| `checkin.pattern` | 签到按钮名的正则（默认覆盖 签到/打卡/领取 与常见英文写法） |
| `checkin.steps` | 打开签到入口前的点击步骤，按顺序执行；`css=` 前缀表示 CSS 选择器，其余按控件名匹配。只有入口还没出现时才点，所以“启动即弹面板”的应用不用配，也不会把已打开的面板点没了 |
| `checkin.done` | 判定「今日已签到」的文案正则（默认覆盖 已签到/已领取/今日已签到/明天再来 等）；命中就是“今日已完成”，不再当成找不到入口 |
| `checkin.wait_seconds` | 应用打开后轮询签到按钮的最长秒数（默认 20）。WorkBuddy 的奖励气泡启动后几十秒才闪显、还会自动收，内置给 120；Trae 的每日横幅一天只投递一次，内置 60 |
| `checkin.click_wait_seconds` | `checkin.wait_seconds` 的别名（旧写法），同时设置时以 `wait_seconds` 为准 |
| `checkin.steps` | 打开签到入口前的点击步骤，按顺序执行；`css=` 前缀表示 CSS 选择器，其余按控件名匹配。只有入口还没出现时才点，所以“启动即弹面板”的应用不用配，也不会把已打开的面板点没了 |
| `checkin.entrance` / `checkin.entrance_selector` | 单步入口的别名写法：`entrance_selector`（仅 CDP）先按选择器点开，再按 `entrance` 的文案点菜单项；等同于把它们依次写进 `checkin.steps` |
| `checkin.hold_seconds` | 应用就绪后保持打开的秒数，给应用记录签到的时间（默认 4） |
| `checkin.carousel` | 入口在浮动卡片的轮播里（内置只给 WorkBuddy 开）。找不到入口时先点指示圆点逐张翻卡，翻到有签到按钮的那张再点；圆点只认「固定定位浮层里、同一父节点下尺寸相同的一排小圆点」，不会误点卡片正文或页面里的滚动圆点 |

## 一键签到

侧栏「一键签到」会按顺序对选中的执行者做同一件事：启动应用 → 等窗口/页面就绪 → 按 `checkin.steps` 打开签到面板 → 点签到按钮 → 保持 `checkin.hold_seconds` 秒 → 关闭这次启动的进程。一个应用处理完再处理下一个，进度在弹窗里实时刷新。

**各应用的真实入口不一样**，内置 profile 已按实测配置：

| 应用 | 入口路径 | 按钮文案 |
| --- | --- | --- |
| WorkBuddy | 页面边缘的每日奖励气泡（`position: fixed`，在 open shadow root 里，启动后几秒挂载）；气泡是 4 张卡片的轮播，奖励和「成长计划做任务赢好礼」共用，重开时停在上次看的那张 → 先点圆点翻卡 | `立即领取`，点完变 `待领取` |
| Trae CN | 左下角账号（`button[class*="accountTrigger"]`）→ `每日签到` → 侧栏卡片 | `签到`，点完变 `已领取` |
| DuMate | 首页侧栏 `每日签到领积分` 卡片 | `立即签到`（领完当天卡片整块消失） |
| MiniMax Code | 左下角头像菜单（`[data-testid="sidebar-user-menu-trigger"]`）→ `每日签到` → 弹出签到浮层（用量环打开的是套餐/积分面板，没有签到入口） | `签到得 400`，点完变 `今日已签到` |

「一键签到」只列出 `checkin.enabled: true` 的应用。Qoder 这类没有每日奖励的应用不会出现，也不会被自动顺序顺带拉进去。豆包工作自绘界面、不暴露辅助功能控件，签到走坐标步骤（`checkin.steps` 里的 `xy=<距左>,<距底>`，单位点）：点击窗口左下角固定的「立即签到」按钮（蓝底或白底都认），靠点击前后截图里按钮的出现/消失来确认，并附截图凭证。

**每日浮层一天只弹一次**：当天已经领过的应用，冷启动后不会再弹签到卡片（WorkBuddy 的气泡换成「成长计划」这类推广卡、Trae 换成会员推广卡、DuMate 卡片整块消失、MiniMax 不弹浮层）。这时结果会是「未确认」并注明“启动后没看到每日奖励卡片，今天可能已经领过了（自己手动领的也算）”，而不是签到失败——这是应用的状态，不是点击没生效。要确认当天是否真的领过，看 `checkin.done` 命中的「今日已签到」，或直接看应用里的积分/余额。

**轮播里的卡片不是当前那张**：WorkBuddy 的每日奖励和推广卡在同一个 4 卡轮播里，应用重开时停在上次看的那张，所以“屏幕上只有推广卡”很常见。`checkin.carousel` 打开时，找不到入口会先点下面的指示圆点逐张翻（日志 `checkin carousel cards` → `checkin carousel card index=N`），翻到有「立即领取」的那张再点。

**同一天不重复领**：divvy 会把「确认领到」的时间记在 `<data>/checkin/<应用>.claim`（点了且应用确认，或页面直接显示已领取），同一天再点「一键签到」时直接显示 `今日已签到（今天已经领过 HH:MM 确认，无需重复）`，不会为了找一个已经消失的卡片去重启应用。没确认的点击不记录，下次照常重试；跨天自然失效。

每次签到都会给出**证据**，而不是只说“已打开应用”：

- 每一项记录「点了哪个按钮」（`clicked`），以及应用有没有确认（`verified`）：按钮点完消失，或界面出现「签到成功 / 领取成功 / 已领取 / +N 积分」这类提示，才算确认。界面显示「领取中…」时不算确认——那说明请求还在提交，divvy 会继续等，并且至少在点完之后再留 8 秒才关应用，避免把还没到账的领取掐断。
- 点完立刻截一张图，存到 `<data>/checkin/<任务ID>-<应用>.png`，弹窗里按行显示缩略图，点开看大图。CDP 应用用 `Page.captureScreenshot`；GUI 应用用 `PrintWindow`，抓不到内容时自动切前台后真实截屏。
- 状态分四档：`已签到`（点击 + 确认）、`今日已签到`（应用自己显示已领取，不重复点，附截图）、`未确认`（没找到入口，或点了但应用没给确认，附截图）、`跳过`（正在跑对话 / 已在运行且没勾选关闭 / 已在运行但连不上），硬错误才是 `失败`。
- 没找到入口时会附上「页面上相近的控件」，例如 `签到有礼、每日任务`，方便判断是文案变了还是页面没加载完 —— 不会再把手动都点不到的启动当成签到成功。只收短标签（≤8 字、单行）：侧栏里带「签到」二字的任务标题（`一键签到失败问题排查`）属于正文，不是控件，不会混进提示。
- 如果 DOM 的 `.click()` 没生效（shadow DOM 里的 web component 常见），会再按控件中心补一次真实鼠标点击。

- 弹窗里的「已在运行的应用也关闭，重新启动后再签到」默认勾选：已经在运行的执行者会先被关闭，再重新启动走完整签到流程（适合只在启动时发放每日奖励的应用）。不想关掉某个正在使用的应用（例如正在里面工作的窗口），在列表里取消勾选它即可。
- 不勾选该选项时，已运行的应用不会被关闭：GUI 应用会尝试点一次签到按钮（Windows 用 UIA `Invoke`，macOS 用辅助功能 `AXPress`，不抢焦点），CDP 应用只在调试端口可连时通过页面点击；连不上就跳过。
- 某个执行者正在跑对话时，签到会跳过它；签到进行中，该执行者也会被占用，新的对话轮次会被拒绝，避免两边同时操作同一窗口。
- CDP 应用由 divvy 带 `--remote-debugging-port` 拉起，签到结束后会结束这些进程；下次执行对话时会正常重新拉起。
- CDP 找页面时**不再要求是聊天页**：`cdp.target_url`（如 Trae 的 `solo-lite.html`）只用于对话；签到会挑应用任意一个页面，避免冷启动时聊天页还没开就判定“没有调试页面”。
- 可见性用 `getBoundingClientRect` + 计算样式判断，而不是 `offsetParent`：WorkBuddy 的每日奖励气泡是 `position: fixed`，`offsetParent` 恒为 null，以前的实现永远扫不到它。shadow DOM（open）也会一起扫。
- 图标按钮也能点了：控件文案为空时会读 `aria-label / title / alt`。MiniMax 的 `用量` 是个 32×32 图标按钮，文字全在 aria-label 里，以前永远匹配不到。
- 关闭旧实例后会等它真的退干净（连续 900ms 看不到进程）再启动；启动后 6 秒内进程就没了的，会等实例锁释放后再重启一次 —— 否则新进程会被正在退出的旧实例“转发”掉，看起来像“应用不接受调试参数”。
- 启动路径支持通配符：`versions\*\WorkBuddy-app.exe` 会取最新的版本目录。WorkBuddy 顶层的 `WorkBuddy.exe` 是个 stub 启动器，会吞掉 `--remote-debugging-port`，真正的 Electron 本体在 `versions\<版本>\` 下；版本一升级，写死的路径就失效（5.12.3 → 5.13.1 这次就是这样）。
- 启动失败会带上退出码：`exit status 5`＝访问被拒（应用以管理员运行或被安全软件拦截），`exit status 9`＝启动参数被拒。
- 启动子进程的环境变量改成**白名单**：只带 PATH/TEMP/APPDATA 等系统变量和代理变量，不再把启动 divvy 的那个 shell 的 `ELECTRON_*`、`NODE_*` 一股脑传给目标应用。
- Windows 上关闭阶段最多等 25 秒，按 PID 逐个结束并反复核对（Electron 的 helper、自带的 repair/守护进程退出慢，12 秒会把“正在退出”误报成“无法关闭”）。真的关不掉时，消息会列出仍在运行的 PID 和原因；如果签到本身已经完成、只是应用没关掉，会显示“应用未能关闭：…”的附注，不再把整项判为失败。
- **对已在运行、且不是 divvy 启动的应用（没有调试端口）无法“原地”签到**：Electron 不接受事后打开调试端口，这类窗口的 UIA 树通常也是空的。要么退出它，要么让它随签到一起重启。
- 单项超时 210 秒（关旧实例 + 冷启动 + 等气泡 + 保持），跑满一项不会拖垮后面的项。

## 平台与边界

- **GUI 对话驱动只支持 Windows 10/11**（Windows PowerShell + UI Automation）。**macOS 的 GUI 执行者支持一键签到**：通过 osascript/JXA 调系统辅助功能 API 列窗口、点签到按钮。打开“一键签到”时 divvy 会自动弹出“隐私与安全性 → 辅助功能”，请授权实际运行 divvy 的程序：独立 app 即 `divvy`，从终端启动则是终端；也可以手动添加 `/usr/bin/osascript`。读文本树/输入/发送等对话能力暂不实现。内置 profile 已带 `/Applications/*.app` 启动路径；进程匹配按可执行文件名和 .app bundle 名（Trae CN、WorkBuddy 的可执行文件叫 `Electron`，按 bundle 名识别，不会误伤其它 Electron 应用）。Linux 可以打开 UI、使用 CDP 执行者，应用路径需要自行配置。
- 应用需要已登录且聊天窗口可操作。最小化窗口会尝试自动还原；还原失败（例如缩到托盘）会给出明确错误。锁屏、未登录或远程会话断开时会检测并直接报错，不会尝试注入按键或绕过会话保护。
- 一个应用窗口 = 一条底层聊天线程。两个 divvy 对话不能同时操作同一执行者（并发会被拒绝）。先后共用同一窗口时会强制交接并附上隔离说明，避免上下文被悄悄串在一起；无法在同一窗口里做到完全隔离。需要更强隔离时，使用不同应用实例或分批执行。
- 应用把自己的工具日志、思考过程也画在窗口里时，读回来的回复会包含这些文本；这是“直接读屏”的代价。
- 同一工作目录同一时间只允许一个对话执行，divvy 在启动一轮时占用目录锁；另一轮会被拒绝。

## 排障

| 现象 | 处理 |
|---|---|
| “不可用：未找到 powershell.exe” | Windows 自带 PowerShell 被裁剪；安装 Windows PowerShell 5.1 |
| macOS 报“需要辅助功能权限” | 打开“一键签到”会自动进入系统设置；勾选 `divvy` 或启动它的终端，也可点 `+` 后按 ⌘⇧G 输入 `/usr/bin/osascript` 添加，完成后重开签到面板 |
| “没有找到 xxx 的窗口” | 先启动应用，或把 `launch` 路径写对；`process_names` 用任务管理器里的进程名 |
| 回复为空 / 一直不结束 | 调大 `settle_seconds`；确认应用完成时没有持续动画文本；`input` 是否点进了聊天框 |
| 回复把用户消息也带回来 | 默认会剥掉完全一致的回显；应用截断/改写回显时可在 issue 里给出控件树样例 |
| 额度切换没触发 | 原生对话框现在会随主窗口一起扫描（标题/正文/按钮进入额度 chrome）。若仍漏检，把对话框标题或按钮文字加进 `quota.patterns` |
| 每轮都被判定额度用尽 | 应用里有常驻的“升级套餐”按钮；把它从 `quota.patterns` 去掉，改成只匹配弹窗文案 |
| WorkBuddy 报“调试端口没有出现” | 它已在运行但没开调试端口：内置 profile 会自动重启；若关掉了 `restart_if_running`，手动退出 WorkBuddy 后再发消息。WorkBuddy ≥ 5.14.2 重启也不会有端口（正式包剥掉了调试开关），对话驱动不可用，签到走窗口 OCR |
| 签到日志出现 `checkin ocr failed` / “no Windows OCR language is installed” | Windows 窗口 OCR 依赖系统 OCR 引擎：在「设置 → 时间和语言 → 语言」里安装界面语言对应的语言包（简体中文系统已有 `zh-Hans-CN`）；没有识别语言时签到只能报“未能连接调试页面” |
| macOS 签到日志出现 `Vision OCR failed` | 窗口截图必须允许屏幕录制，Apple Vision 必须可用；在「系统设置 → 隐私与安全性 → 屏幕录制」中允许启动 divvy 的程序后重试 |
| 工作区/权限预置失败但对话继续 | 新任务或工作区切换失败只记 warning（本轮仍会带 workdir 继续）；权限预置失败仍是硬错误。日志里搜 `cdp setup` / `gui setup` 看具体哪一步 |
| 应用启动后立刻退出，或报 `bad option: --remote-debugging-port` | 启动 divvy 的终端里带了 `ELECTRON_RUN_AS_NODE=1` / `NODE_OPTIONS`，Electron 会退化成 Node。divvy 在启动应用时会自动过滤这两个变量；若仍有问题，检查 `backends.json` 里的 `launch` 是否指到了应用自己的启动器 |
| 签到显示“未确认 / 未找到签到入口” | 该项附有截图和「相近的控件」列表：看截图判断是页面没加载完、活动入口换了文案，还是当日已领取。入口藏在菜单里的，把路径写进 `checkin.steps`（先 `css=...` 再按钮名）；文案变了就改 `checkin.pattern`；加载慢就加大 `checkin.wait_seconds` |
| 签到报“进程立即退出（exit status 5）” | 退出码 5＝访问被拒：应用以管理员身份运行、或被安全软件/沙箱拦截了 divvy 拉起的子进程。用普通权限退出该应用后重试，或直接在应用里手动签到一次 |
| 签到显示“已点击…但未检测到确认提示” | 点到了但应用没回确认（有时只是没有 toast）。看截图确认按钮是否已变「已领取/待领取」；也可以把确认文案补进 `backends.CheckinSuccessHint` |
| 签到显示“已启动（未能连接调试页面）” | 该应用的启动器拒绝调试参数，且窗口读不出文字（Windows 没有 OCR 语言、macOS 没有屏幕录制权限，或找不到窗口）；签到会正常打开并关闭应用，但不点击签到按钮。能读到文字时结果会写明是 OCR 点击（「已点击「立即领取」，入口已消失」）还是“未找到签到入口（已识别 N 行文字）”，后者附的截图能看出卡片是否已换走 |
| 签到提示“无法关闭 / 仍有 N 个进程未退出” | 消息里的 PID 和原因说明卡在哪：拒绝访问通常是应用以管理员身份运行；否则多是应用自带的守护/修复进程把它又拉起来了。手动退出该应用后重试，或在签到弹窗里取消勾选它（勾选“已运行也关闭”时才会走到这一步） |
| Qoder 报“could not bring the window to the foreground” | divvy 现在先 `ShowWindow` + `SwitchToThisWindow` 再 `SetForegroundWindow`；仍失败时先点一下 Qoder 窗口再重试 |
| CDP 找不到发送按钮 | 应用版本改了 DOM；用开发者工具确认选择器，改 `cdp.send_button` / `cdp.assistant`，或设 `cdp.submit_key: Enter` |
| 打开的是任务列表/空白页 | 应用先显示列表；配置 `cdp.new_chat_button`（内置 Trae 已配） |
| 输入框里有示例文案 | 设 `cdp.replace_draft: true`（内置 DuMate/MiniMax 已配） |
| Qoder 的 UIA 树为空 | divvy 会自动切到 `Chrome_RenderWidgetHostHWND` 渲染子窗口；若仍为空，重启 Qoder 再试 |
