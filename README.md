# divvy

**桌面 Agent 辅助工具，单 exe。** 内置原生桌面窗口（WebView2），双击即用，不弹控制台、不拉起浏览器、不需要 Node。

目前包含三个独立辅助功能：

- **一键签到**：按顺序启动选中的 Agent 应用，完成每日签到后自动关闭。
- **Loop Gemini**：监测 Gemini.app 的智能体任务，每做完一轮自动发送指定提示词，直到跑满轮数。
- **Loop DuMate**：监测 DuMate（百度搭子）的任务，每做完一轮自动发送指定提示词，直到跑满轮数。

## 一键签到

在界面里打开「一键签到」，勾选要签到的应用后开始。divvy 会逐个启动应用 → 等窗口/页面就绪 → 找到并点击签到入口 → 保持片刻 → 关闭本次启动的进程，并在弹窗里实时显示每一项的结果和截图证据。

- 只列出 `checkin.enabled: true` 的应用（内置：WorkBuddy、Trae、DuMate、MiniMax Code、豆包工作）。
- **所有应用都必须检测到实际积分变化证据**才判定为签到成功：点击后新出现的积分到账/成功文案，或积分余额实际增加；仅入口消失、按钮变「已领取」或显示「今日已签到」都不算成功，避免误报。
- 点完立刻截图存证，状态分为：`已签到`、`今日已签到`、`未确认`、`跳过`、`失败`。
- 同一天已确认领取的应用会记录在 `<datadir>/checkin/<应用>.claim`，再次签到直接显示今日已签到，不会为了找一张已经消失的卡片去重启应用。
- 默认会把已在运行的应用也关闭后重新签到；不想关掉正在使用的应用，可在列表里取消勾选，或取消「已在运行的应用也关闭」。
- WorkBuddy ≥ 5.14.2 正式包会剥掉 `--remote-debugging-port`，签到自动改走窗口 OCR：截图放大后用 Windows 自带 OCR 读出按钮文字再按坐标点击，并以明确的积分到账文案确认。
- 豆包工作自绘界面不暴露辅助功能控件，签到通过窗口 OCR 识别「立即签到」文案并点击文字框中心，不再依赖固定坐标。

细节、profile 字段、排障见 [docs/backends.md](docs/backends.md)。

## Loop Gemini

在界面里打开「Loop Gemini」，填写提示词、循环次数等参数后开始。divvy 调用 `gemini-watchdog` 助手监测 Gemini.app：AI 每做完一轮就自动发送一次提示词，支持：

- 每 N 轮触发一次 Antigravity（默认提示词「本地有变更，提交推送git」，0 = 关闭）；
- 每 N 轮新开一个 Gemini 会话（0 = 不新开）；
- 指定目标会话关键字（留空 = 不限制窗口）。

Loop Gemini 仅支持 macOS，需要已打开目标 Gemini 会话并授予辅助功能权限。助手程序按以下顺序查找：`DIVVY_GEMINI_LOOP_BIN`、`~/Library/Application Support/divvy/bin/gemini-watchdog`、divvy 可执行文件同目录、`PATH`。

## Loop DuMate

在界面里打开「Loop DuMate」，填写提示词、循环次数后开始。divvy 通过 CDP 监测 DuMate（百度搭子）的任务：AI 每做完一轮就自动发送一次提示词，直到跑满轮数。默认提示词为「继续迭代这个项目，目标是完整实现JavaScript」，不新开会话，也不需要 Antigravity/agy，不会自动提交 git。

Loop DuMate 通过 `--remote-debugging-port=9225` 驱动 DuMate，需要 DuMate 已登录且窗口可操作；如果 DuMate 正在运行但没有开启调试端口，divvy 会自动带调试端口重启它。Windows / macOS / Linux 均可使用（依赖 CDP 驱动）。

## 快速开始

从源码构建单 exe（Go 1.27+）：

```bash
make build            # 产出 bin/divvy（Windows 为 bin/divvy.exe）
# 或
go build -trimpath -ldflags "-s -w -H=windowsgui" -o bin/divvy.exe ./cmd/divvy
```

运行：

```bash
./bin/divvy                                  # 打开独立桌面窗口
./bin/divvy -web                             # 用系统浏览器打开
./bin/divvy -no-open -port 8787              # 无窗口，只跑本地服务/API
```

常用参数：

| 参数 | 含义 |
|---|---|
| `-datadir` | 数据存储目录（默认 `%APPDATA%\divvy`、`~/Library/Application Support/divvy` 或 `~/.config/divvy`） |
| `-port` | 监听端口，0 = 自动 |
| `-no-open` | 不创建任何窗口，只跑本地服务/API |
| `-web` | 用系统默认浏览器打开 UI |
| `-webview-debug` | 打开 WebView2 调试工具（开发用） |
| `-token` | 固定 UI 访问 token（脚本/自动化用；默认每次随机生成） |
| `-log-level` | 日志级别：`debug` / `info`（默认）/ `warn` / `error` |
| `-backends-config` | 覆盖内置应用描述的 JSON（默认 `<datadir>/backends.json`） |
| `-version` | 打印版本 |

环境变量 `DIVVY_DATA` 可覆盖数据目录。

## 执行者配置

内置 `qoder` / `workbuddy` / `trae` / `dumate` / `minimax` / `doubao` 是常见安装位置和窗口名的起点；不同版本/汉化/企业定制可能不同，用 `<datadir>/backends.json` 覆盖：

```json
{
  "backends": {
    "workbuddy": {
      "launch": ["%LOCALAPPDATA%\\Programs\\WorkBuddy\\versions\\*\\WorkBuddy-app.exe"],
      "checkin": {
        "enabled": true,
        "pattern": "^(立即领取|领取奖励|签到)$",
        "wait_seconds": 150
      }
    }
  }
}
```

完整字段见 [docs/backends.md](docs/backends.md)。

## 单 exe

- 窗口显示内置桌面 UI（一键签到、Loop Gemini、Loop DuMate），由 Go 嵌入的静态页面提供，不依赖 Node、外部浏览器或 sidecar。桌面窗口用系统 WebView2 运行时（Windows 10/11 自带）。运行日志在 `<datadir>/divvy.log`。
- 签到截图、领取记录、Loop Gemini 与 Loop DuMate 日志存在用户数据目录；`-datadir` 可改。
- 跨平台构建：`GOOS=windows GOARCH=amd64 go build ./cmd/divvy`（UI 与 Windows 驱动可编译；窗口驱动目前仅 Windows 生效）。
- `make build-windows` 直接产出 `bin/divvy.exe`。

## 平台边界

- 一键签到：Windows 10/11 支持 GUI/CDP 应用；macOS 支持 GUI 应用（走系统辅助功能 API，需授权）与 CDP 应用；Linux 可使用 CDP 应用，应用路径需自行配置。
- Loop Gemini 仅支持 macOS。
- Loop DuMate 通过 CDP 驱动 DuMate，Windows / macOS / Linux 均可使用；需要 DuMate 已登录。
- 如果启动时报“无法创建桌面窗口”，安装 Microsoft Edge WebView2 Runtime，或临时用 `-web` 打开。
- 应用需要已登录且窗口可操作。锁屏或尚未登录时会检测并直接报错，不会尝试绕过会话保护。

## 开发

```bash
make test                                        # Go 测试
make vet                                         # go vet
make build                                       # 单 exe 到 bin/
```

CI 会校验跨平台编译、`go vet`、Go 测试、race 与 lint。

## License

MIT。见 [LICENSE](LICENSE)。
