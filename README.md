# divvy

**Agent 的上层操控者，单 exe 的代理层。** 你只跟 divvy 对话；底层由 Qoder、WorkBuddy、Trae、DuMate、MiniMax Code 等桌面 Agent 应用在自己的窗口里干活。divvy 直接操作它们的窗口——输入请求、读取输出——**不反向代理它们的 API**。上层对话由 divvy 持有，所以可以随时换执行者；某个应用额度用完，当前对话无缝迁移到下一个。

> 一个可执行文件，内置原生桌面窗口（WebView2）；双击即用，不弹控制台、不拉起浏览器、不需要 Node。

## 它做什么

```
你在 divvy 里说：把 /health 的测试补上
  ├─ 执行者 qoder：divvy 把请求输入 Qoder 窗口，等它写完，读回结果
  ├─ qoder 额度用完 → 自动切到 workbuddy，带上会话摘要重试同一轮
  └─ 你继续在同一个 divvy 对话里追问，消息一条不丢
```

- **目录优先**：先建/选项目目录，再在目录下开展工作；侧栏按目录分组，每个目录可独立新建对话。底层 Agent 启动新任务时会自动打开同一工作区，并把权限设为完全访问（不同应用叫“完全访问/始终授权”）。
- **纯代理**：没有内置模型、没有任务树、没有工具循环。真正改代码的是外部 Agent 应用。
- **统一虚拟接口**：上层会话/UI 只依赖 `pkg/agent` 的 Supervisor/Executor，具体 WorkBuddy/Qoder/CDP/GUI 适配器在 `pkg/backends` 内；架构测试禁止 Server 直接 import 适配层。
- **直接操作应用**：Windows UI Automation / macOS 辅助功能 API 找窗口/输入框/发送按钮；不调用应用 API，不需要它的 token。
- **上层会话是事实源**：消息、工作日志、切换记录都在 divvy；切换执行者只换“谁来干”。
- **auto 执行者**：新建/切换时可选 `auto`，divvy 按 workbuddy → trae → dumate → minimax → qoder → doubao 挑一个可用 Agent；不可用或额度用尽自动换下一个。模型不固定，由当前 Agent 的 Auto/默认设置决定。
- **额度迁移**：识别“额度/套餐用尽”后按备选链切换，并把本轮连同摘要重交给新 Agent。
- **一键签到**：侧栏「一键签到」按顺序启动选中的 Agent，等它完成每日签到（发现签到按钮会点一下）后自动关闭；默认会把已经在运行的执行者也关闭后重新签到，不想关掉某个正在用的应用就在列表里取消勾选它。应用既不开调试端口、也不暴露窗口辅助功能文字时（WorkBuddy ≥ 5.14.2 会剥掉 `--remote-debugging-port`），Windows 签到走系统 OCR，macOS 签到走 Apple Vision：读出按钮文字再按坐标点击。
- **长会话也能迁**：最近 6 轮完整保留，更早轮次在 32KB 预算内从近到远压缩；同时把完整对话写到工作区 `.divvy/handoffs/`，交接说明带路径，摘要不够时新 Agent 可读全文。
- **富回复**：WorkBuddy 等 CDP 应用会抓取整条消息的 HTML，保留标题/列表/表格；消息里的架构图等 iframe 会截图内联，divvy 侧做安全清洗后渲染。
- **/goal 自动验收**：输入 `/goal <目标>`，divvy 每轮结束后自己调用 Agent 按固定格式验收；未通过就带原因继续，通过或到设置里的最大轮数停止，不依赖任何底层应用的内置 goal 功能。
- **单实例**：再次双击或点任务栏图标会恢复已有窗口，不会重复启动实例、抢占 WebView2 数据目录。
- **可追溯日志**：所有模式都会写 `<datadir>/divvy.log`（超过 5MB 轮转为 `.1`），记录 API 操作、会话执行、工作区/权限预置、Agent 输入/发送/读取、Goal 验收和错误；`-log-level debug` 打开轮询等细节。

## 快速开始

从源码构建单 exe（Go 1.27+）：

```bash
make build            # 产出 bin/divvy（Windows 为 bin/divvy.exe）
# 或
go build -trimpath -ldflags "-s -w -H=windowsgui" -o bin/divvy.exe ./cmd/divvy
```

运行：

```bash
./bin/divvy                                  # 打开独立桌面窗口，默认当前目录
./bin/divvy -workdir N:/project/demo         # 默认项目目录
./bin/divvy -web                             # 旧模式：用系统浏览器打开
./bin/divvy -backend auto                    # 自动挑可用 Agent
./bin/divvy -backend qoder -backend-fallback workbuddy,trae
./bin/divvy -no-open -port 8787              # 无窗口，只跑本地服务/API
```

常用命令：`/goal <目标>` 启动自动验收循环（轮数在左下角设置里配置，默认 30，最多 200）；`/goal status` 查看；`/goal stop` 停止。

启动后直接出现 divvy 桌面窗口；UI 仍由内置的 loopback 服务和一次性 token 承载，但不会拉起浏览器。先在界面里创建或选择项目目录，再在目录下建对话——目录是侧栏的组织单位，同一目录的会话归在一起。输入不存在的路径会先创建目录（父目录需存在），目录选择器里也可以直接新建文件夹。执行者选 `auto` 时，divvy 会按 workbuddy → trae → dumate → minimax → qoder → doubao 的顺序挑一个可用应用，并在它不可用/额度用尽时自动换下一个；模型不由 divvy 固定，仍用当前应用自己的 Auto/默认模型。

常用参数：

| 参数 | 含义 |
|---|---|
| `-workdir` | 默认项目目录（默认当前目录） |
| `-datadir` | 对话存储目录（默认 `%APPDATA%\divvy`、`~/Library/Application Support/divvy` 或 `~/.config/divvy`） |
| `-port` | 监听端口，0 = 自动 |
| `-no-open` | 不创建任何窗口，只跑本地服务/API |
| `-web` | 用系统默认浏览器打开 UI（旧模式） |
| `-webview-debug` | 打开 WebView2 调试工具（开发用） |
| `-log-level` | 日志级别：`debug` / `info`（默认）/ `warn` / `error` |
| `-backend` | 新对话的默认执行者（auto / qoder / workbuddy / trae / dumate / minimax / doubao / 自定义） |
| `-backend-fallback` | 额度用尽时按顺序切换的执行者，逗号分隔 |
| `-backends-config` | 覆盖内置应用描述的 JSON（默认 `<datadir>/backends.json`） |
| `-version` | 打印版本 |

环境变量 `DIVVY_DATA` 可覆盖数据目录。

## 怎么操作别的 Agent

1. 按 profile 的进程名/窗口标题找到应用窗口；找不到时按 `launch` 路径启动。
2. 读一次 UI Automation 文本快照（当前聊天内容），并检查是否仍在生成/已额度用尽。
3. 找最靠下的可编辑输入框，优先用 `ValuePattern` 直接写入（不抢焦点、不碰剪贴板）；否则回退到“聚焦/点击 + 剪贴板 + Enter”，发送前校验前台窗口。
4. 优先调用应用自己的发送按钮（UIA `Invoke`），找不到才按 `{ENTER}`。
5. 轮询新文本，稳定 `settle_seconds` 且不在生成中才算完成；与旧快照对比只取新增部分，剥掉用户消息回显。
6. 把结果写回 divvy 的 assistant 消息；额度命中则切换备选 Agent 重试。

细节、profile 字段、排障见 [docs/backends.md](docs/backends.md)；内部结构见 [docs/architecture.md](docs/architecture.md)。平台适配层是 `pkg/backends/surface.go`：新平台只需实现 `Surface` 的 Open / Begin / Write / Submit / Observe 等动作，交接、轮询、稳定、额度逻辑由 `RunTurn` 共享。

> **WorkBuddy / Trae / DuMate / MiniMax Code 走 CDP**：它们的 Chromium 不暴露（或不可靠暴露）UI Automation 文本，divvy 用各自的 `--remote-debugging-port` 拉起，再通过 DOM 读写聊天区（仍是操作界面，不是调它们的 API）。如果应用已经在运行但不是 divvy 拉起的（调试端口没开），divvy 会自动结束它并带调试参数重启；设 `restart_if_running: false` 可关闭该行为。Qoder 走 UI Automation。
>
> **WorkBuddy ≥ 5.14.2 的限制**：正式包启动时会主动剥掉调试开关，对话驱动在这些版本上不可用；签到不受影响（自动改走窗口 OCR，见上）。

## 执行者配置

内置 `qoder` / `workbuddy` / `trae` / `dumate` / `minimax` / `doubao` 是常见安装位置和窗口名的起点；找不到窗口时会按 `launch` 路径自动拉起。不同版本/汉化/企业定制可能不同，用 `<datadir>/backends.json` 覆盖：

```json
{
  "backends": {
    "qoder": {
      "process_names": ["Qoder"],
      "window_title": "(?i)qoder",
      "launch": ["%LOCALAPPDATA%\\Programs\\Qoder CN\\Qoder CN.exe"],
      "input": { "strategy": "auto", "click_x": 0.5, "click_y": 0.9 },
      "timing": { "poll_millis": 1500, "settle_seconds": 8, "min_wait_seconds": 3 },
      "quota": { "patterns": ["(?i)额度.{0,12}(用完|不足|耗尽)"] }
    }
  }
}
```

完整字段见 [docs/backends.md](docs/backends.md)。

## 单 exe

- 窗口显示内置桌面 UI（目录侧栏、对话、执行者切换、/goal 与设置），由 Go 嵌入的静态页面提供，不依赖 Node、外部浏览器或 sidecar。桌面窗口用系统 WebView2 运行时（Windows 10/11 自带）。运行日志在 `<datadir>/divvy.log`。
- 数据（对话 JSON）在用户数据目录；`-datadir` 可改。
- 跨平台构建：`GOOS=windows GOARCH=amd64 go build ./cmd/divvy`（UI 与 Windows 驱动可编译；窗口驱动目前仅 Windows 生效）。
- `make build-windows` 直接产出 `bin/divvy.exe`。

## 平台边界

- GUI 对话驱动和桌面窗口目前仅 Windows 10/11；macOS 上 GUI 执行者支持一键签到（走系统辅助功能 API 和 Apple Vision OCR，需授权），对话驱动暂不可用。macOS/Linux 用 `-web` 或 `-no-open` 启动 UI。
- 如果启动时报“无法创建桌面窗口”，安装 Microsoft Edge WebView2 Runtime，或临时用 `-web` 打开。
- 应用需要已登录且聊天窗口可操作。最小化窗口会尝试自动还原；如果仍还原不了（例如缩到托盘），会给出明确错误而不是空读。锁屏或尚未登录时会检测并直接报错，不会尝试注入按键或绕过会话保护。
- 读回的是“屏幕上新增的文本”，应用自己画的工具日志也会进入回复。
- 一个应用窗口就是一条底层聊天线程。两个 divvy 对话不能同时操作同一执行者：并发会直接拒绝；先后使用同一窗口时会强制交接并附上隔离说明，避免上下文被悄悄串在一起。无法在同一窗口里做到完全隔离。
- 同一工作目录同一时间只允许一个对话执行（divvy 会拒绝并发），避免两个应用同时改文件。

## 开发

```bash
make test                                        # Go 测试
make vet                                         # go vet
make build                                       # 单 exe 到 bin/
```

CI 会校验跨平台编译、`go vet`、Go 测试、race 与 lint。

## License

MIT。见 [LICENSE](LICENSE)。
