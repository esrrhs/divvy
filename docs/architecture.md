# 架构

divvy 是一个单二进制的桌面 Agent 辅助工具，提供三个独立功能：**一键签到**、**Loop Gemini** 与 **Loop DuMate**。没有内置模型、任务循环或对话代理。

## 模块

```
cmd/divvy            单 exe 入口：flag、用户数据目录、注册驱动、启动 UI
  └─ pkg/server      本地 HTTP API + 内置静态 UI + 签到/Loop Gemini/Loop DuMate 任务管理
       └─ pkg/backends   平台适配层 + 应用 profile + 签到/驱动实现
            ├─ gui         Windows UI Automation / macOS 辅助功能适配器
            └─ cdp         Chrome DevTools Protocol 适配器
pkg/agent             虚拟 Agent 接口（Supervisor / Executor / Checkiner）
pkg/server/ui/        内置桌面 UI（Go embed 的静态页面）
pkg/desktop           桌面窗口（WebView2）与单实例激活
```

依赖方向：`agent` 是最内层的虚拟接口，`backends` 实现它，`server` 只依赖 `agent`，`cmd` 负责把具体 Registry/驱动注入。`pkg/server/architecture_test.go` 会解析 Server 生产文件，禁止 import `pkg/backends`（含子包），防止以后绕过虚拟接口。

## HTTP API

所有 `/api/*` 请求都需要启动时生成的一次性 token（`Authorization: Bearer` 或 `?token=`），且 Host 只接受 loopback。

| 方法与路径 | 作用 |
|---|---|
| `GET /api/health` | 健康检查 |
| `GET /api/backends` | 列出已注册应用及其可用性、是否支持一键签到 |
| `POST /api/checkin` | 启动一次签到任务（可指定 `backends` 与 `close_running`） |
| `GET /api/checkin` | 读取当前/最近一次签到任务快照 |
| `GET /api/checkin/evidence/{name}` | 读取签到截图证据（PNG） |
| `GET /api/loop-gemini` | 读取 Loop Gemini 任务快照与日志 |
| `POST /api/loop-gemini` | 启动 Loop Gemini |
| `DELETE /api/loop-gemini` | 停止 Loop Gemini |
| `GET /api/loop-dumate` | 读取 Loop DuMate 任务快照与日志 |
| `POST /api/loop-dumate` | 启动 Loop DuMate |
| `DELETE /api/loop-dumate` | 停止 Loop DuMate |
| `POST /api/accessibility-settings` | macOS：打开系统辅助功能设置页 |

其余路径由内置静态 UI 提供，未知路径回退到 `index.html`；未知的 `/api/*` 返回 404 JSON。

## 一键签到

`pkg/server/checkin.go` 负责队列与状态展示：

1. `POST /api/checkin` 校验目标：未指定时按 `Supervisor.AutoOrder()` 顺序取所有声明了 `checkin.enabled` 的应用。
2. 后台 `runCheckin` 逐个调用 `Checkiner.Checkin`，每项完成后更新快照，UI 每 1.2s 轮询。
3. 判定规则：只有点击签到且应用给出确认（或应用直接显示今日已领取）才算成功；仅入口消失不算。具体确认逻辑在各驱动的 `checkin.go` 中实现，共用 `pkg/backends` 的提示文案正则。
4. 确认领取后写入 `<datadir>/checkin/<应用>.claim`，同一天再次签到直接返回今日已签到；未确认的点击不记录，下次重试。
5. 驱动返回的截图存到 `<datadir>/checkin/<任务ID>-<应用>.png`，通过证据接口提供给 UI。

`pkg/backends/registry.go` 提供 `Info.Checkin`：只有 profile 声明了 `checkin.enabled: true` 且驱动实现 `agent.Checkiner` 的应用才会出现在签到列表里。

## Loop Gemini

`pkg/server/loop_gemini.go` 只负责进程生命周期与日志解析：

- 解析并校验请求（提示词、循环次数、提交间隔、新会话间隔、目标会话关键字）。
- 在 `<datadir>/loop-gemini-<时间>/` 下创建控制目录，启动外部 `gemini-watchdog` 助手，传入参数与 `--control-dir`。
- 助手把日志写到 `watchdog.log`；服务端读取日志尾部，并用「第 N 轮」统计已完成轮数。
- 停止时先写 `STOP` 标记让助手自行退出，超时后再结束进程。

实际的 macOS 辅助功能操作由 `scripts/gemini-watchdog.swift` 构建出的助手程序完成。

## Loop DuMate

`pkg/server/loop_dumate.go` 管理进程内的 Loop DuMate 任务，通过 `agent.Looper` 接口调用 CDP 驱动（`pkg/backends/cdp/loop.go`）：

- 解析并校验请求（提示词、循环次数），在 `<datadir>/loop-dumate-<时间>/watchdog.log` 记录日志。
- 连接 DuMate 调试页面后，通过停止按钮判断 AI 是否正在生成；空闲稳定后发送提示词，发送后等待 AI 开始生成，超过等待时间按失败计数，连续失败自动停止。
- 不新开会话，始终在当前 DuMate 会话里重复发送提示词。
- 停止时取消任务 context，驱动退出并释放调试页面；不调用 Antigravity，也不执行 git 提交。

## 单实例与激活

桌面模式按 data 目录持有命名 mutex；已有窗口时新进程只调用 `SwitchToThisWindow` 恢复旧窗口并退出。`SwitchToThisWindow` 绕过了 Windows 前台锁（普通 `SetForegroundWindow` 在后台进程会静默失败）。

## 日志与数据

- 服务端和驱动使用 `log/slog` 文本日志，写到 `<datadir>/divvy.log`（超过 5MB 轮转为 `divvy.log.1`）。默认 `info`，`-log-level debug` 增加轮询细节。日志不记录访问 token。
- 数据目录：签到截图与领取记录在 `<datadir>/checkin/`，Loop Gemini 任务目录在 `<datadir>/loop-gemini-*/`，Loop DuMate 任务目录在 `<datadir>/loop-dumate-*/`。
- 启动默认打开原生 WebView2 桌面窗口；`-web` 退回浏览器，`-no-open` 用于服务器/CI。

## 安全

- 只绑定 `127.0.0.1`，每个进程生成随机 token；`Host` 只接受 loopback。
- 签到证据接口只接受固定命名格式的文件，避免路径穿越。
- 应用操作只通过各驱动的窗口/DevTools 适配层进行，不调用应用业务 API，不绕过登录或锁屏保护。
