# 应用配置与一键签到

divvy 通过 profile 描述每个桌面 Agent 应用：怎么找到/启动它、走哪种驱动、每日签到入口在哪。内置 profile 在 `pkg/backends/registry.go`，可用 `<datadir>/backends.json` 覆盖。

## 两种驱动

| 驱动 | 适用 | 原理 |
|---|---|---|
| `gui` | Qoder（Qoder CN）等暴露 UIA / 辅助功能的应用；自绘应用（豆包工作）走 OCR | Windows UI Automation；macOS 辅助功能 API；OCR 文案定位 |
| `cdp` | WorkBuddy、Trae、DuMate、MiniMax Code | 用 `--remote-debugging-port=<port>` 拉起应用，通过 DevTools Protocol 读写 DOM |

内置应用：

| 名称 | 驱动 | 端口 | 关键适配 |
|---|---|---|---|
| `qoder` | gui | - | Qoder CN（Qt+Chromium 外壳）；签到依赖窗口控件 |
| `workbuddy` | cdp | 9223 | 每日奖励气泡在固定定位浮层 + 轮播卡片里 |
| `trae` | cdp | 9224 | 左下角账号 → 每日签到 → 侧栏卡片；横幅一天只投递一次 |
| `dumate` | cdp | 9225 | 首页侧栏「每日签到领积分」卡片 |
| `minimax` | cdp | 9226 | 左下角头像 → 每日签到 → 签到浮层；用 `checkin.balance_pattern` 对比签到前后的积分余额 |
| `doubao` | gui | - | 豆包工作；自绘界面，开启 `checkin.visual`，用 OCR 识别「立即签到」文案并点击文字框中心 |

## profile 字段

```json
{
  "backends": {
    "workbuddy": {
      "kind": "cdp",
      "process_names": ["WorkBuddy-app", "WorkBuddy"],
      "window_title": "(?i)work\\s*buddy",
      "launch": ["%LOCALAPPDATA%\\Programs\\WorkBuddy\\versions\\*\\WorkBuddy-app.exe"],
      "launch_args": ["--remote-debugging-port=9223"],
      "cdp": {
        "port": 9223,
        "restart_if_running": true
      },
      "checkin": {
        "enabled": true,
        "pattern": "^(立即领取|领取奖励|签到)$",
        "done": "(今日已领取|已领取|今日已签到)",
        "wait_seconds": 150,
        "hold_seconds": 8,
        "carousel": true
      }
    }
  }
}
```

| 字段 | 作用 |
|---|---|
| `kind` | `gui`（默认）或 `cdp` |
| `process_names` | 进程名（不区分大小写） |
| `window_title` | Go 正则，匹配窗口标题 |
| `launch` | 找不到窗口时依次尝试的可执行文件；支持 `%VAR%` / `$VAR` 和通配符（取最新匹配） |
| `launch_args` | 启动 `launch` 时附加的参数（CDP 模式带调试端口） |
| `cdp.port` | DevTools 调试端口 |
| `cdp.restart_if_running` | 应用已在运行但没有调试端口时，是否自动结束并用调试参数重启；内置 CDP profile 为 `true` |
| `cdp.target_url` | 目标页 URL 正则；只影响页面筛选，签到不要求必须是聊天页 |
| `timing.launch_wait_seconds` | 启动后等待窗口/页面就绪的秒数 |
| `checkin.enabled` | 声明这个应用真的每天有奖励。只有声明过的应用才会出现在「一键签到」里 |
| `checkin.pattern` | 签到按钮名的正则（默认覆盖 签到/打卡/领取 与常见英文写法） |
| `checkin.steps` | 打开签到入口前的点击步骤，按顺序执行；`css=` 前缀表示 CSS 选择器，其余按控件名匹配。只有入口还没出现时才点。`xy=<距左>,<距底>` 仍作为自定义 profile 的坐标兜底保留，内置应用不再使用 |
| `checkin.visual` | GUI 应用改用窗口 OCR 按 `checkin.pattern` 文案定位签到入口（内置只给豆包工作开：自绘界面不暴露 UIA 控件，OCR 识别到文字后点击文字框中心） |
| `checkin.done` | 判定「今日已签到」的文案正则；命中就是“今日已完成”，不再当成找不到入口 |
| `checkin.balance_pattern` | 从页面/窗口文字里提取当前积分余额的正则，第一个捕获组必须是数字（例如 MiniMax 的 `积分\s*\d+\s*[+＋]\s*([\d,，]+)`）。配置后签到前后对比余额，必须增加才算实际积分变化 |
| `checkin.wait_seconds` | 应用打开后轮询签到按钮的最长秒数（默认 20）。WorkBuddy 奖励气泡启动后几十秒才闪显，内置 150；Trae 每日横幅一天只投递一次，内置 360 |
| `checkin.click_wait_seconds` | `checkin.wait_seconds` 的别名（旧写法），同时设置时以 `wait_seconds` 为准 |
| `checkin.entrance` / `checkin.entrance_selector` | 单步入口的别名写法：`entrance_selector`（仅 CDP）先按选择器点开，再按 `entrance` 的文案点菜单项 |
| `checkin.hold_seconds` | 应用就绪后保持打开的秒数，给应用记录签到的时间（默认 4） |
| `checkin.carousel` | 入口在浮动卡片的轮播里（内置只给 WorkBuddy 开）。找不到入口时先点指示圆点逐张翻卡 |

## 一键签到流程

界面「一键签到」会按顺序对选中的执行者做同一件事：启动应用 → 等窗口/页面就绪 → 按 `checkin.steps` 打开签到面板 → 点签到按钮 → 保持 `checkin.hold_seconds` 秒 → 关闭这次启动的进程。一个应用处理完再处理下一个，进度在弹窗里实时刷新。

**各应用的真实入口不一样**，内置 profile 已按实测配置：

| 应用 | 入口路径 | 按钮文案 |
| --- | --- | --- |
| WorkBuddy | 页面边缘的每日奖励气泡（`position: fixed`，在 open shadow root 里，启动后几秒挂载）；气泡是 4 张卡片的轮播，奖励和「成长计划做任务赢好礼」共用，重开时停在上次看的那张 → 先点圆点翻卡 | `立即领取`，点完变 `待领取` |
| Trae CN | 左下角账号（`button[class*="accountTrigger"]`）→ `每日签到` → 侧栏卡片 | `签到`，点完变 `已领取` |
| DuMate | 首页侧栏 `每日签到领积分` 卡片 | `立即签到`（领完当天卡片整块消失） |
| MiniMax Code | 左下角头像菜单（`[data-testid="sidebar-user-menu-trigger"]`）→ `每日签到` → 弹出签到浮层 | `签到得 400`，点完变 `今日已签到` |
| 豆包工作 | 自绘界面不暴露 UIA 控件，`checkin.visual` 用 OCR 读出窗口里的「立即签到」文案并点击其文字框中心（必要时先轻点窗口唤醒卡片） | `立即签到`，点击后必须有新的积分到账/成功文案或余额增加才算成功；入口消失或「今日已签到」不算 |

「一键签到」只列出 `checkin.enabled: true` 的应用。Qoder 这类没有每日奖励的应用不会出现，也不会被自动顺序顺带拉进去。

**每日浮层一天只弹一次**：当天已经领过的应用，冷启动后不会再弹签到卡片。这时结果会是「未确认」并附截图，而不是签到失败——这是应用的状态，不是点击没生效。要确认当天是否真的领过，看 `checkin.done` 命中的「今日已签到」，或直接看应用里的积分/余额。

**轮播里的卡片不是当前那张**：WorkBuddy 的每日奖励和推广卡在同一个 4 卡轮播里，应用重开时停在上次看的那张。`checkin.carousel` 打开时，找不到入口会先点下面的指示圆点逐张翻，翻到有「立即领取」的那张再点。

**同一天不重复领**：divvy 会把「确认领到」的时间记在 `<datadir>/checkin/<应用>.claim`（点了且应用确认，或页面直接显示已领取），同一天再点「一键签到」时直接显示 `今日已签到（今天已经领过 HH:MM 确认，无需重复）`，不会为了找一个已经消失的卡片去重启应用。没确认的点击不记录，下次照常重试；跨天自然失效。

每次签到都会给出**证据**：

- 每一项记录「点了哪个按钮」（`clicked`），以及应用有没有确认（`verified`）：所有应用都必须检测到**实际积分变化证据**才算成功——点击后新出现的积分到账/成功文案（`领取成功`、`今日礼包已到账`、`获得 N 积分/Credits/额度`、`+N ✓` 等，且不能是点击前卡片上已有的静态文案），或 `checkin.balance_pattern` 读到的积分余额增加。仅入口消失、按钮变「已领取」或显示「今日已签到」都不算成功，只报「未确认」。界面显示「领取中…」时不算确认，divvy 会继续等。
- 点完立刻截一张图，存到 `<datadir>/checkin/<任务ID>-<应用>.png`，弹窗里按行显示缩略图，点开看大图。CDP 应用用 `Page.captureScreenshot`；GUI 应用用 `PrintWindow`，抓不到内容时自动切前台后真实截屏。
- 状态分五档：`已签到`（点击 + 确认）、`今日已签到`（应用自己显示已领取，不重复点，附截图）、`未确认`（没找到入口，或点了但应用没给确认，附截图）、`跳过`（已在运行且没勾选关闭 / 已在运行但连不上）、`失败`（硬错误）。
- 没找到入口时会附上「页面上相近的控件」，方便判断是文案变了还是页面没加载完。只收短标签（≤8 字、单行），不会把侧栏任务标题混进提示。
- 如果 DOM 的 `.click()` 没生效（shadow DOM 里的 web component 常见），会再按控件中心补一次真实鼠标点击。

**关闭与重启行为**：

- 弹窗里的「已在运行的应用也关闭，重新启动后再签到」默认勾选：已经在运行的执行者会先被关闭，再重新启动走完整签到流程。不想关掉某个正在使用的应用，在列表里取消勾选它即可。
- 不勾选该选项时，已运行的应用不会被关闭：GUI 应用会尝试点一次签到按钮（Windows 用 UIA `Invoke`，macOS 用辅助功能 `AXPress`，不抢焦点），CDP 应用只在调试端口可连时通过页面点击；连不上就跳过。
- CDP 应用由 divvy 带 `--remote-debugging-port` 拉起，签到结束后会结束这些进程。
- CDP 找页面时不要求是聊天页：签到会挑应用任意一个页面，避免冷启动时聊天页还没开就判定“没有调试页面”。
- 可见性用 `getBoundingClientRect` + 计算样式判断，而不是 `offsetParent`（`position: fixed` 的 `offsetParent` 恒为 null）。open shadow DOM 也会一起扫。
- 图标按钮也能点：控件文案为空时会读 `aria-label / title / alt`。
- 关闭旧实例后会等它真的退干净（连续 900ms 看不到进程）再启动；启动后 6 秒内进程就没了的，会等实例锁释放后再重启一次。
- 启动路径支持通配符：`versions\*\WorkBuddy-app.exe` 会取最新的版本目录。
- 启动失败会带上退出码：`exit status 5`＝访问被拒（应用以管理员运行或被安全软件拦截），`exit status 9`＝启动参数被拒。
- 启动子进程的环境变量使用白名单，不再把启动 divvy 的 shell 的 `ELECTRON_*`、`NODE_*` 传给目标应用。
- Windows 上关闭阶段最多等 25 秒，按 PID 逐个结束并反复核对；真的关不掉时消息会列出仍在运行的 PID 和原因。

## WorkBuddy 的特别说明

- divvy 启动它时会自动带 `--remote-debugging-port=9223`；如果它已经在运行但没有调试端口，默认会结束进程并带调试参数重启。
- 调试端口只监听 `127.0.0.1`，但本机进程能连上它；这是 CDP 驱动的前提。
- **WorkBuddy 5.14.2 起正式包会主动剥掉 `--remote-debugging-port`**（启动时移除 remote-debugging-* / inspect-* / debug-* 开关）。拿不到调试页面时，一键签到自动改走窗口 OCR：截图放大 3 倍后用 Windows 自带 OCR 读出 `checkin.pattern` 匹配的按钮文字，按坐标点击，再读一次确认。日志里对应 `checkin port never opened` → `checkin ocr entry` → `checkin outcome mode=ocr`。

## 平台与边界

- 一键签到：Windows 10/11 支持 GUI 与 CDP 应用；macOS 支持 GUI（系统辅助功能 API，需授权）与 CDP 应用；Linux 可使用 CDP 应用。
- macOS 上打开「一键签到」时，如果检测到缺少辅助功能权限，会自动弹出「隐私与安全性 → 辅助功能」。请授权实际运行 divvy 的程序：独立 app 即 `divvy`，从终端启动则是终端；也可以手动添加 `/usr/bin/osascript`。
- 应用需要已登录且窗口可操作。锁屏或尚未登录时会检测并直接报错，不会尝试注入按键或绕过会话保护。
- Loop Gemini 仅支持 macOS，需要 Gemini.app 与辅助功能权限。
- Loop DuMate 通过 CDP 驱动 DuMate（`--remote-debugging-port=9225`），Windows / macOS / Linux 均可使用；需要 DuMate 已登录。未开启调试端口时 divvy 会自动带参数重启 DuMate。

## 排障

| 现象 | 处理 |
|---|---|
| “不可用：未找到 powershell.exe” | Windows 自带 PowerShell 被裁剪；安装 Windows PowerShell 5.1 |
| macOS 报“需要辅助功能权限” | 打开“一键签到”会自动进入系统设置；勾选 `divvy` 或启动它的终端，也可点 `+` 后按 ⌘⇧G 输入 `/usr/bin/osascript` 添加，完成后重开签到面板 |
| “没有找到 xxx 的窗口” | 先启动应用，或把 `launch` 路径写对；`process_names` 用任务管理器里的进程名 |
| 签到日志出现 `checkin ocr failed` / “no Windows OCR language is installed” | 窗口 OCR 依赖 Windows 自带 OCR 引擎：在「设置 → 时间和语言 → 语言」里安装界面语言对应的语言包（简体中文系统已有 `zh-Hans-CN`） |
| 签到显示“未确认 / 未找到签到入口” | 该项附有截图和「相近的控件」列表：看截图判断是页面没加载完、活动入口换了文案，还是当日已领取。入口藏在菜单里的，把路径写进 `checkin.steps`；文案变了就改 `checkin.pattern`；加载慢就加大 `checkin.wait_seconds` |
| 签到显示“已点击…但未检测到积分到账证据” | 点到了，但没有看到新的积分到账/成功文案，余额也没有增加。看截图确认按钮是否已变「已领取/待领取」；若应用确实显示了别的到账文案，补进 `backends.CheckinSuccessHint`；若界面能读到积分余额，配置 `checkin.balance_pattern` |
| 签到报“进程立即退出（exit status 5）” | 退出码 5＝访问被拒：应用以管理员身份运行、或被安全软件/沙箱拦截了 divvy 拉起的子进程。用普通权限退出该应用后重试 |
| 签到提示“无法关闭 / 仍有 N 个进程未退出” | 消息里的 PID 和原因说明卡在哪；手动退出该应用后重试，或在签到弹窗里取消勾选它 |
| WorkBuddy 报“调试端口没有出现” | WorkBuddy ≥ 5.14.2 正式包剥掉了调试开关，签到会自动改走窗口 OCR；若 OCR 也失败，确认系统已安装 OCR 语言包并查看日志 |
| 应用启动后立刻退出，或报 `bad option: --remote-debugging-port` | 启动 divvy 的终端里带了 `ELECTRON_RUN_AS_NODE=1` / `NODE_OPTIONS`；检查 `backends.json` 里的 `launch` 是否指到了应用自己的启动器 |
| 签到显示“已启动（未能连接调试页面）” | 该应用的启动器拒绝调试参数，且窗口读不出文字（没有 OCR 引擎或找不到窗口）；签到会正常打开并关闭应用，但不点击签到按钮 |
