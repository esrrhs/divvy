# 架构

divvy 是一个单二进制的 Agent 代理层：它持有上层对话，并直接操作其他 Agent 应用的窗口。没有内置模型、任务树、叶子、工具循环，也不反向代理外部应用的 API。

## 模块

```
cmd/divvy            单 exe 入口：flag、用户数据目录、注册驱动、启动 UI
  └─ pkg/server      对话存储、delegate 执行、切换/交接、额度备选链、静态 UI
       └─ pkg/backends   平台适配层 + 共享轮次策略
            ├─ Surface / RunTurn   动作接口与轮次策略（surface.go）
            ├─ gui                 Windows UI Automation 适配器
            └─ cdp                 Chrome DevTools Protocol 适配器
pkg/server/ui/           内置桌面 UI（Go embed 的静态页面）
```

依赖方向：`agent` 是最内层的虚拟接口，`backends` 实现它，`server` 只依赖 `agent`，`cmd` 负责把具体 Registry/驱动注入。平台适配器只实现 `Surface` 的原子动作（Open/Begin/Draft/Write/Submit/Observe/Close），交接、轮询、稳定、实时输出、额度、截断都在 `RunTurn` 里；接新平台不需要改 server/UI。

## 虚拟 Agent 边界

`pkg/agent` 定义 `Supervisor`、`Executor`、`Info`、`Request`、`Reply` 和 sentinel errors。`pkg/server` 的生产代码只 import 这个包：

- Server 通过 `Supervisor.List/Has/AutoOrder/Executor` 使用虚拟 Agent，不 import CDP/GUI、Profile 或具体应用名。
- auto 优先级放在 `pkg/backends.Registry.AutoOrder`，Server 只消费顺序，不硬编码 workbuddy/qoder 等名字。
- `pkg/backends` 的 `Info` 只向 API 暴露 name/available/launchable/reason；进程名、窗口标题、驱动 kind、CDP 选择器等都属于适配层内部。
- `pkg/server/architecture_test.go` 会解析 Server 生产文件，禁止 import `pkg/backends`（含子包），防止以后绕过虚拟接口。
- UI 只通过 loopback HTTP API 操作；不会直接调用任何 Agent 的窗口、CDP 或 API。

## 一次对话的生命周期

```
GET /api/settings                 读取 divvy 设置（目前是 Goal 最大轮数）
PUT /api/settings                 更新设置（goal_max_rounds，1..200）
POST /api/directories             确保工作目录存在（不存在则创建，父目录需存在）
POST /api/conversations           创建对话：workdir + 执行者 + 备选链（目录必须存在）
POST /api/conversations/{id}/messages
  └─ startDelegateTurn
       ├─ 校验执行者可用
       ├─ 组装 prompt：工作目录 + 用户请求
       ├─ 组合 handoff（切换后/应用无活动线程时）
       ├─ 占用工作目录锁（同一目录只允许一个执行对话）
       ├─ 先把用户消息落盘（崩溃不丢请求）
       └─ go runDelegateLoop
            └─ backends.Driver.Turn
                 ├─ 找/启动窗口
                 ├─ 读 UI 快照，检查忙/额度
                 ├─ 输入请求（ValuePattern / 发送按钮 / 剪贴板+Enter 回退）
                 └─ 轮询文本，稳定且不在生成中才算完成
            └─ finishDelegateTurn
                 ├─ assistant 消息 + run_finished + 工作日志
                 ├─ 成功则清除 NeedsHandoff
                 └─ 释放工作目录锁，移除 live run
```

`GET /api/conversations/{id}` 在运行中会带上 `run_phase=running`、`backend_stage`、`live_assistant`，UI 每 1.5s 轮询刷新。

## 单实例与激活

桌面模式按 data 目录持有命名 mutex；已有窗口时新进程只调用 `SwitchToThisWindow` 恢复旧窗口并退出。`SwitchToThisWindow` 绕过了 Windows 前台锁（普通 `SetForegroundWindow` 在后台进程会静默失败）。

## 日志

服务端和驱动使用 `log/slog` 文本日志，写到 `<datadir>/divvy.log`（超过 5MB 轮转为 `divvy.log.1`）。默认 `info`，`-log-level debug` 增加轮询/读取细节。日志不记录邀请 token，但包含对话 ID、执行者、工作目录、长度、耗时和错误；API 变更请求、认证失败、panic、每次 delegate 的开始/结束、Setup 的新任务/工作区/权限、输入方式、Goal 验收结果都会记录。失败时先看日志里同一个 `conv=` 的最后一个错误。

## /goal 循环

`/goal <目标>` 由 divvy 自己驱动，不使用底层应用的 goal/自动继续功能；最大轮数来自全局设置（默认 30）：

1. 把目标作为普通 worker 请求发给当前 Agent。
2. 本轮结束后，用同一 Agent 发一条**验收提示**，要求只读核验并输出固定标记：
   `GOAL_VERDICT: PASS/FAIL`、`GOAL_REASON: ...`。
3. `PASS` → 标记 Goal 已达成；`FAIL` 且未到上限 → 把原因附到继续提示里，执行下一轮；到上限 → 标记未达成。
4. Judge 的原始回复不写入上层 assistant 消息，只把验收结论/原因写成 system notice；worker 每轮回复正常保留。
5. Goal 状态持久化在 `Conversation.Goal`；`/goal status`、`/goal stop` 和中止按钮都可停止循环。

验收调用仍然走底层 Agent 的窗口，但判定协议和循环由 divvy 掌控；因此可以在不同 Agent 之间保留同一套验收语义。

## 为什么切换不会丢上下文

`Conversation` 是唯一事实源，包含消息、工作日志、当前执行者、`BackendAuto`、切换记录和 `NeedsHandoff`：

- 手动切换：`POST /api/conversations/{id}/backend` 只改 `Backend` 并置 `NeedsHandoff`，不触碰消息。目标为 `auto` 时先解析成当前可用 Agent，并写入 `BackendAuto=true` 和全量备选链。
- `auto` 失败切换：`runDelegateLoop` 命中 `ErrQuotaExceeded` 或 `ErrUnavailable` 时，按 `BackendFallback` 找下一个可用驱动，记录切换、重建摘要、重试同一轮；`BackendAuto` 保留，直到用户手动选具体 Agent。
- 下一轮：`BuildHandoff` 用 `conversationMemory` 把最近 6 轮展开、更早轮次按 32KB 预算从近到远压缩，随请求一起交给新应用。切换时另写一份完整 Markdown 到工作区 `.divvy/handoffs/`，交接说明带绝对路径，供长会话按需读全文。
- 同一应用连续对话时只发新请求（应用自己保留线程）；divvy 重启、窗口更换、`always_handoff` 时自动补摘要。

## Windows 驱动

`pkg/backends/gui` 用 PowerShell 作为 UI Automation 客户端（无需 CGO/COM 依赖）：

- 窗口列表、UIA 文本树、输入/提交都在 `uia.ps1` 中完成；结果 Base64(UTF-8) 回传，避免编码问题。
- 输入优先 `ValuePattern`（不抢焦点），其次发送按钮 `Invoke`，最后才是前台 + 剪贴板 + Enter；前台守卫保证按键不会落到别的窗口。
- 完成判定是“新增文本稳定 + 没有 Stop/停止类按钮”；额度判定只扫新增文本与 UI 控件，避免历史对话里的“额度”字样造成误切换。
- 只支持 Windows；其他平台注册的驱动会在 `Available()` 明确报不可用。

## 单 exe 与数据

- 窗口显示内置桌面 UI（`pkg/server/ui`，Go embed）；运行时不带任何外部前端文件，也不再依赖已删除的 `web/` 构建树。
- 对话存在用户数据目录：Windows `%APPDATA%\divvy`，macOS `~/Library/Application Support/divvy`，Linux `~/.config/divvy`（`DIVVY_DATA` 可覆盖）。
- 启动默认打开原生 WebView2 桌面窗口；`-web` 退回浏览器，`-no-open` 用于服务器/CI。loopback + 一次性 token + Host allowlist 防止别的页面调用 API。

## 安全与并发

- 只绑定 `127.0.0.1`，每个进程生成随机 token；`Host` 只接受 loopback。
- 工作目录锁防止两个对话让不同应用同时写同一目录。
- 同一执行者同时只允许一个对话占用其窗口；另一个对话会收到明确错误。先后共用同一窗口时强制交接并写入隔离说明。
- 驱动发送按键前验证目标窗口在前台；抢不到前台就失败，不盲目注入。最小化窗口会先尝试还原；锁屏或未登录时直接失败，不会绕过会话保护。
- 额度检测会把应用的原生对话框（标题、正文、按钮）并进 chrome，与页面内文案走同一条备选切换路径。
