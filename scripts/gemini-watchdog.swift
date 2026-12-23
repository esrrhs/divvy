import Cocoa
import ApplicationServices
import Foundation

// ============================================================================
// Gemini 看门狗
// 监测 /Applications/Gemini.app 的智能体任务；AI 一做完就自动追加 prompt。
//
// 判定信号（全部来自 macOS 辅助功能树，无需截图/OCR）：
//   id=stop_button (desc=停止回答)     存在 -> AI 正在生成；消失 -> 本轮结束
//   侧栏会话 desc="...，进行中"          "进行中"后缀消失 -> 任务完成（二次确认）
//   AXTextArea desc=接下来做什么？       输入框
//
// 性能：AX 跨进程调用很贵，故首次全树扫描后缓存"输入区容器"，
//       后续每轮只读它的十几个直接子节点（毫秒级）。
//
// 用法： gemini-watchdog [--config <path>] [--status] [--dry-run]
// ============================================================================

let kBundleID = "com.google.GeminiMacOS"
let kInputDesc = "接下来做什么？"
let kStopDesc = "停止回答"

struct Config: Codable {
    var prompt: String = "继续review系统玩法设计，然后修复问题"
    var conversationKeyword: String = "游戏玩法设计评审"
    var pollIntervalSec: Double = 2.0
    var idleStableSec: Double = 8.0          // 空闲持续多久才判定"做完了"
    var startTimeoutSec: Double = 60.0       // 发送后多久没出现 stop_button 视为失败
    var minCycleIntervalSec: Double = 20.0   // 两轮发送最小间隔，防抖
    var maxCycles: Int = 20                  // 0 = 不限制
    var dryRun: Bool = false
    var activateApp: Bool = true             // 发送前把 Gemini 切到前台
    var logPath: String = "watchdog.log"
    // 每完成 N 轮，触发一次 Antigravity（0 = 关闭）。nil 时取默认 10。
    var commitEvery: Int? = nil
    var commitPrompt: String? = nil
    var antigravityBundleID: String? = nil
    // 相对 Antigravity 窗口宽高的比例坐标：[x, y]
    var antigravityInputPoint: [Double]? = nil
    var antigravitySendPoint: [Double]? = nil
}

let kDefaultCommitEvery = 10
let kDefaultCommitPrompt = "本地有变更，提交推送git"
let kDefaultAntigravityBundleID = "com.google.antigravity"
// 由 1920x1089 全屏窗口实测：输入框中心 / 发送按钮中心
let kDefaultAgInputPoint: [Double] = [0.469, 0.918]
let kDefaultAgSendPoint: [Double] = [0.754, 0.951]

// ---------------------------------------------------------------------------
// 日志
// ---------------------------------------------------------------------------
var logHandle: FileHandle?
func log(_ msg: String) {
    let df = DateFormatter(); df.dateFormat = "yyyy-MM-dd HH:mm:ss"
    let line = "[\(df.string(from: Date()))] \(msg)\n"
    print(line, terminator: ""); fflush(stdout)
    logHandle?.write(line.data(using: .utf8)!)
    try? logHandle?.synchronize()
}

// ---------------------------------------------------------------------------
// AX 层：一次 IPC 批量读取节点的所有属性
// ---------------------------------------------------------------------------
struct AXNode {
    let el: AXUIElement
    let role, desc, ident, value, title: String
    let pos: CGPoint?
    let size: CGSize?
    let kids: [AXUIElement]
}
let kKeys = [kAXRoleAttribute, kAXDescriptionAttribute, kAXIdentifierAttribute,
             kAXValueAttribute, kAXTitleAttribute, kAXPositionAttribute,
             kAXSizeAttribute, kAXChildrenAttribute]

func readNode(_ el: AXUIElement) -> AXNode {
    var vals: CFArray?
    let r = AXUIElementCopyMultipleAttributeValues(el, kKeys as CFArray, [], &vals)
    let a: [AnyObject] = (r == .success) ? (vals as? [AnyObject] ?? []) : []
    func s(_ i: Int) -> String { (a.indices.contains(i) ? a[i] as? String : nil) ?? "" }
    func p(_ i: Int) -> CGPoint? {
        guard a.indices.contains(i), CFGetTypeID(a[i]) == AXValueGetTypeID() else { return nil }
        var x = CGPoint.zero; return AXValueGetValue(a[i] as! AXValue, .cgPoint, &x) ? x : nil
    }
    func z(_ i: Int) -> CGSize? {
        guard a.indices.contains(i), CFGetTypeID(a[i]) == AXValueGetTypeID() else { return nil }
        var x = CGSize.zero; return AXValueGetValue(a[i] as! AXValue, .cgSize, &x) ? x : nil
    }
    let kids: [AXUIElement] = (a.indices.contains(7) ? a[7] as? [AXUIElement] : nil) ?? []
    return AXNode(el: el, role: s(0), desc: s(1), ident: s(2), value: s(3),
                  title: s(4), pos: p(5), size: z(6), kids: kids)
}
func attr(_ el: AXUIElement, _ key: String) -> CFTypeRef? {
    var v: CFTypeRef?
    return AXUIElementCopyAttributeValue(el, key as CFString, &v) == .success ? v : nil
}
func str(_ el: AXUIElement, _ key: String) -> String {
    guard let v = attr(el, key), let s = v as? String else { return "" }
    return s
}
func value(_ el: AXUIElement) -> String { str(el, kAXValueAttribute) }

/// 全树遍历（只在启动时 / 缓存失效时用）
func fullWalk(_ root: AXUIElement, maxNodes: Int = 5000, _ visit: (AXNode, Int) -> Void) {
    var stack: [(AXUIElement, Int)] = [(root, 0)]
    var n = 0
    while let (el, depth) = stack.popLast() {
        n += 1
        if n > maxNodes { break }
        let node = readNode(el)
        visit(node, depth)
        for k in node.kids.reversed() { stack.append((k, depth + 1)) }
    }
}

// ---------------------------------------------------------------------------
// 缓存：输入区容器 + 侧栏会话按钮
// ---------------------------------------------------------------------------
struct AXCache {
    var container: AXUIElement?      // 直接子节点含输入框和 stop/send 按钮
    var inputEl: AXUIElement?
    var conversationButton: AXUIElement?
    var windowEl: AXUIElement?
}
var cache = AXCache()
var cacheBuiltAt: Date?

func buildCache() -> Bool {
    guard let app = NSRunningApplication.runningApplications(withBundleIdentifier: kBundleID).first else { return false }
    let root = AXUIElementCreateApplication(app.processIdentifier)
    var c = AXCache()
    var foundInput = false
    fullWalk(root) { node, _ in
        if node.role == "AXWindow" && c.windowEl == nil { c.windowEl = node.el }
        if node.role == "AXTextArea" && node.desc == kInputDesc {
            c.inputEl = node.el; foundInput = true
        }
        if node.ident.hasPrefix("sidebar.conversation.") && node.desc.contains("游戏玩法设计评审") {
            c.conversationButton = node.el
        }
        // 输入区容器：直接子节点里同时有输入框和底部按钮
        if node.kids.count >= 4, node.role == "AXGroup" {
            var hasInput = false, hasBottomBtn = false
            for k in node.kids {
                let n = readNode(k)
                if n.role == "AXScrollArea" && (n.desc == kInputDesc || n.value == kInputDesc) { hasInput = true }
                if n.role == "AXButton", let p = n.pos, p.y > 1000 && p.x > 1300 { hasBottomBtn = true }
            }
            if hasInput && hasBottomBtn { c.container = node.el }
        }
    }
    if foundInput && c.container != nil {
        cache = c; cacheBuiltAt = Date()
        return true
    }
    return false
}

// ---------------------------------------------------------------------------
// 快照
// ---------------------------------------------------------------------------
struct Snapshot {
    var appRunning = false
    var windowTitle = ""
    var generating = false
    var inputEl: AXUIElement?
    var inputValue = ""
    var sendButton: AXUIElement?
    var conversationState = ""
    var inputAreaButtons: [(String, String)] = []
    var cacheOK = false

    static let hintKeywords = ["用量限额", "已达到", "额度", "上限", "出错", "错误",
                              "无法完成", "已暂停", "需要你", "重试", "失败"]
}

func takeSnapshot() -> Snapshot {
    var s = Snapshot()
    guard NSRunningApplication.runningApplications(withBundleIdentifier: kBundleID).first != nil else { return s }
    s.appRunning = true
    if cache.container == nil { s.cacheOK = buildCache() } else { s.cacheOK = true }
    guard let cont = cache.container else { return s }

    if let w = cache.windowEl { s.windowTitle = str(w, kAXTitleAttribute) }
    if let cb = cache.conversationButton { s.conversationState = str(cb, kAXDescriptionAttribute) }
    if let inp = cache.inputEl { s.inputEl = inp; s.inputValue = value(inp) }

    // 只读输入区容器的直接子节点 —— 快
    let node = readNode(cont)
    for k in node.kids {
        let n = readNode(k)
        if n.ident == "stop_button" || n.desc == kStopDesc { s.generating = true }
        if n.role == "AXButton" && (n.ident.lowercased().contains("send") || n.desc.contains("发送") || n.desc.contains("提交")) {
            if let p = n.pos, p.y > 900 { s.sendButton = k }
        }
        if n.role == "AXTextArea" && n.desc == kInputDesc { s.inputEl = k; s.inputValue = n.value }
        if n.role == "AXButton", let p = n.pos, p.y > 1000 && p.x > 600 {
            s.inputAreaButtons.append((n.ident, n.desc))
        }
    }
    return s
}

// 补充扫描：只在诊断限额面板 / 错误提示时用（较慢，不进主循环）
func extraHints() -> (Bool, [String]) {
    guard let app = NSRunningApplication.runningApplications(withBundleIdentifier: kBundleID).first else { return (false, []) }
    var panel = false, hints: [String] = []
    fullWalk(AXUIElementCreateApplication(app.processIdentifier), maxNodes: 2500) { node, _ in
        if node.role == "AXStaticText" {
            let v = node.value
            if v == "用量限额" { panel = true }
            for k in Snapshot.hintKeywords where v.contains(k) && v.count < 120 {
                if !hints.contains(v) { hints.append(v) }
            }
        }
    }
    return (panel, hints)
}

// ---------------------------------------------------------------------------
// 输入 / 发送
// ---------------------------------------------------------------------------
func postKey(_ src: CGEventSource?, _ key: CGKeyCode, _ flags: CGEventFlags = []) {
    let d = CGEvent(keyboardEventSource: src, virtualKey: key, keyDown: true); d?.flags = flags
    d?.post(tap: .cghidEventTap)
    let u = CGEvent(keyboardEventSource: src, virtualKey: key, keyDown: false); u?.flags = flags
    u?.post(tap: .cghidEventTap)
}
func typeUnicode(_ src: CGEventSource?, _ text: String) {
    var chars = Array(text.utf16)
    let e = CGEvent(keyboardEventSource: src, virtualKey: 0, keyDown: true)
    e?.keyboardSetUnicodeString(stringLength: chars.count, unicodeString: &chars)
    e?.post(tap: .cghidEventTap)
    let u = CGEvent(keyboardEventSource: src, virtualKey: 0, keyDown: false)
    u?.post(tap: .cghidEventTap)
}
func click(_ p: CGPoint) {
    let d = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: p, mouseButton: .left)
    let u = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: p, mouseButton: .left)
    d?.post(tap: .cghidEventTap); u?.post(tap: .cghidEventTap)
}

/// 返回 (是否成功, 填入方式, 发送方式)
func sendPrompt(_ cfg: Config) -> (Bool, String, String) {
    let snap = takeSnapshot()
    guard let input = snap.inputEl else { return (false, "找不到输入框", "-") }

    if cfg.activateApp {
        NSRunningApplication.runningApplications(withBundleIdentifier: kBundleID).first?
            .activate(options: [])
        usleep(350_000)
    }
    let src = CGEventSource(stateID: .hidSystemState)

    // 1) 优先 AX 直接赋值
    var fillMethod = ""
    if AXUIElementSetAttributeValue(input, kAXValueAttribute as CFString, cfg.prompt as CFTypeRef) == .success,
       value(input) == cfg.prompt {
        fillMethod = "AXSetValue"
    }
    // 2) 降级：点击输入框 + ⌘A + Unicode 注入（中文安全）
    if fillMethod.isEmpty {
        let n = readNode(input)
        if let p = n.pos, let z = n.size {
            click(CGPoint(x: p.x + z.width / 2, y: p.y + z.height / 2))
            usleep(200_000)
            postKey(src, 0x00, [.maskCommand])
            usleep(100_000)
            typeUnicode(src, cfg.prompt)
            usleep(300_000)
            if value(input).contains("继续review") { fillMethod = "CGEvent-Unicode" }
        }
    }
    guard !fillMethod.isEmpty else { return (false, "填入失败", "-") }
    usleep(300_000)

    // 3) 触发发送：填入后 mic_button 会变成 send_button
    var sendMethod = ""
    let after = takeSnapshot()
    if let btn = after.sendButton,
       AXUIElementPerformAction(btn, kAXPressAction as CFString) == .success {
        sendMethod = "AXPress(send_button)"
    } else {
        postKey(src, 0x24)  // Return
        sendMethod = "Return"
    }
    return (true, fillMethod, sendMethod)
}

// ---------------------------------------------------------------------------
// Antigravity 触发（每 N 轮完成后提交推送）
// ---------------------------------------------------------------------------
func antigravityWindowRect(bundleID: String, ownerHint: String) -> CGRect? {
    let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
    var best: CGRect? = nil
    for w in list {
        let owner = w[kCGWindowOwnerName as String] as? String ?? ""
        let layer = w[kCGWindowLayer as String] as? Int ?? -1
        guard layer == 0, owner == ownerHint else { continue }
        guard let b = w[kCGWindowBounds as String] as? [String: Any],
              let x = b["X"] as? CGFloat, let y = b["Y"] as? CGFloat,
              let ww = b["Width"] as? CGFloat, let hh = b["Height"] as? CGFloat,
              ww > 200, hh > 200 else { continue }
        let r = CGRect(x: x, y: y, width: ww, height: hh)
        if best == nil || r.width * r.height > best!.width * best!.height { best = r }
    }
    return best
}

/// 在当前 Antigravity 窗口里输入 prompt 并发送。
/// Antigravity 是 Electron 应用，AX 树读不到主区域，因此走"激活窗口 → 点击输入框 →
/// Unicode 注入 → 点击发送按钮"的坐标方案（坐标按窗口宽高的比例，可配置）。
func triggerAntigravity(_ cfg: Config, prompt: String) -> Bool {
    let bundleID = cfg.antigravityBundleID ?? kDefaultAntigravityBundleID
    guard let app = NSRunningApplication.runningApplications(withBundleIdentifier: bundleID).first else {
        log("⚠️ Antigravity 未运行（\(bundleID)），跳过触发")
        return false
    }
    guard let rect = antigravityWindowRect(bundleID: bundleID, ownerHint: "Antigravity") else {
        log("⚠️ 找不到 Antigravity 窗口，跳过触发")
        return false
    }
    app.activate(options: [])
    usleep(700_000)

    let src = CGEventSource(stateID: .hidSystemState)
    let inRatio = cfg.antigravityInputPoint ?? kDefaultAgInputPoint
    let sendRatio = cfg.antigravitySendPoint ?? kDefaultAgSendPoint
    let inputPoint = CGPoint(x: rect.minX + rect.width * CGFloat(inRatio[0]),
                             y: rect.minY + rect.height * CGFloat(inRatio[1]))
    click(inputPoint)
    usleep(300_000)
    typeUnicode(src, prompt)
    usleep(400_000)
    let sendPoint = CGPoint(x: rect.minX + rect.width * CGFloat(sendRatio[0]),
                            y: rect.minY + rect.height * CGFloat(sendRatio[1]))
    click(sendPoint)
    usleep(300_000)
    log("📦 已向 Antigravity 发送：「\(prompt)」")
    return true
}

// ---------------------------------------------------------------------------
// 状态诊断输出
// ---------------------------------------------------------------------------
func printStatus(_ s: Snapshot, _ cfg: Config) {
    let (panel, hints) = extraHints()
    print("""

    ── Gemini 看门狗 · 状态诊断 ──────────────────────────
    应用运行      : \(s.appRunning ? "✅ 是" : "❌ 否")
    缓存          : \(s.cacheOK ? "✅ 输入区容器已缓存（快速模式）" : "❌ 未建立")
    窗口标题      : \(s.windowTitle)
    目标会话      : \(cfg.conversationKeyword)
    会话状态      : \(s.conversationState.isEmpty ? "(未读到)" : s.conversationState)
    AI 生成中     : \(s.generating ? "✅ 是（stop_button 存在）" : "❌ 否 → 判定为空闲/已完成")
    输入框        : \(s.inputEl != nil ? "✅ 找到" : "❌ 未找到")  当前内容="\(s.inputValue.prefix(60))"
    发送按钮      : \(s.sendButton != nil ? "✅ 找到" : "（空闲且输入框为空时该位置是 mic_button，填入后变 send_button）")
    设置/限额面板 : \(panel ? "⚠️ 打开中" : "无")
    提示文案      : \(hints.isEmpty ? "无" : hints.joined(separator: " | "))
    输入区按钮    : \(s.inputAreaButtons.map { "\($0.0):\($0.1)" }.joined(separator: ", "))
    待发 prompt   : \(cfg.prompt)
    ──────────────────────────────────────────────────────

    """)
}

// ---------------------------------------------------------------------------
// 配置 / main
// ---------------------------------------------------------------------------
var wantTestAg = false

func loadConfig(_ args: [String]) -> (Config, String, Bool, String?) {
    let base = NSString(string: CommandLine.arguments[0]).deletingLastPathComponent
    var path = base + "/config.json"
    var wantStatus = false, cliDry = false
    var cliPrompt: String?, cliMaxCycles: Int?, cliLogPath: String?, cliConversation: String?, cliControlDir: String?
    var cliCommitEvery: Int?, cliCommitPrompt: String?
    var i = 1
    while i < args.count {
        switch args[i] {
        case "--config": if i + 1 < args.count { path = args[i + 1]; i += 1 }
        case "--status": wantStatus = true
        case "--dry-run": cliDry = true
        case "--prompt": if i + 1 < args.count { cliPrompt = args[i + 1]; i += 1 }
        case "--max-cycles": if i + 1 < args.count { cliMaxCycles = Int(args[i + 1]); i += 1 }
        case "--log-path": if i + 1 < args.count { cliLogPath = args[i + 1]; i += 1 }
        case "--conversation": if i + 1 < args.count { cliConversation = args[i + 1]; i += 1 }
        case "--control-dir": if i + 1 < args.count { cliControlDir = args[i + 1]; i += 1 }
        case "--commit-every": if i + 1 < args.count { cliCommitEvery = Int(args[i + 1]); i += 1 }
        case "--commit-prompt": if i + 1 < args.count { cliCommitPrompt = args[i + 1]; i += 1 }
        case "--test-antigravity": wantTestAg = true
        case "--help", "-h":
            print("""
            用法: gemini-watchdog [--config <path>] [--status] [--dry-run]
                                 [--prompt <text>] [--max-cycles <n>] [--log-path <path>]

              --status      打印一次 AX 状态诊断后退出（不发任何东西）
              --dry-run     完整运行状态机，但只记录不实际发送
              --prompt      覆盖 config.json 里的 prompt
              --max-cycles  覆盖最多循环轮数（0 = 不限）
              --log-path    覆盖日志路径
              --conversation 覆盖目标会话关键字（空串 = 不限窗口）
              --control-dir  PAUSE/STOP 控制文件所在目录（默认程序目录）
              --commit-every 每完成 N 轮触发一次 Antigravity（0 = 关闭，默认 10）
              --commit-prompt 触发 Antigravity 时发送的 prompt（默认「本地有变更，提交推送git」）
              --test-antigravity 立即向 Antigravity 发送一次 commitPrompt 后退出（测试用）
              (无参数)       正常运行：AI 一做完就自动发送 prompt

            控制文件（放在程序同目录）：
              PAUSE  存在时暂停自动发送
              STOP   存在时优雅退出
            """)
            exit(0)
        default: break
        }
        i += 1
    }
    var cfg = Config()
    if let d = try? Data(contentsOf: URL(fileURLWithPath: path)),
       let c = try? JSONDecoder().decode(Config.self, from: d) { cfg = c }
    if cliDry { cfg.dryRun = true }
    if let p = cliPrompt, !p.isEmpty { cfg.prompt = p }
    if let n = cliMaxCycles, n >= 0 { cfg.maxCycles = n }
    if let l = cliLogPath, !l.isEmpty { cfg.logPath = l }
    if let c = cliConversation { cfg.conversationKeyword = c }
    if let every = cliCommitEvery { cfg.commitEvery = every }
    if let p = cliCommitPrompt { cfg.commitPrompt = p }
    if !cfg.logPath.hasPrefix("/") { cfg.logPath = base + "/" + cfg.logPath }
    return (cfg, base, wantStatus, cliControlDir)
}

let (cfg, baseDir, wantStatus, controlOverride) = loadConfig(CommandLine.arguments)
let controlDir = controlOverride ?? baseDir

if !AXIsProcessTrusted() {
    print("❌ 缺少「辅助功能」权限。请到 系统设置 → 隐私与安全性 → 辅助功能 勾选本程序后重试。")
    exit(2)
}

let fm = FileManager.default
if let fh = FileHandle(forWritingAtPath: cfg.logPath) { fh.seekToEndOfFile(); logHandle = fh }
else { fm.createFile(atPath: cfg.logPath, contents: nil); logHandle = FileHandle(forWritingAtPath: cfg.logPath) }

if wantStatus {
    printStatus(takeSnapshot(), cfg)
    exit(0)
}

if wantTestAg {
    let cp = cfg.commitPrompt ?? kDefaultCommitPrompt
    log("🧪 测试模式：向 Antigravity 发送「\(cp)」")
    let ok = triggerAntigravity(cfg, prompt: cp)
    log(ok ? "🧪 测试完成" : "🧪 测试失败")
    exit(ok ? 0 : 1)
}

let pauseFile = controlDir + "/PAUSE"
let stopFile  = controlDir + "/STOP"
log("🚀 启动 | prompt=\(cfg.prompt) | 轮询=\(cfg.pollIntervalSec)s 空闲稳定=\(cfg.idleStableSec)s 上限=\(cfg.maxCycles == 0 ? "不限" : "\(cfg.maxCycles)轮") | 每\(cfg.commitEvery ?? kDefaultCommitEvery)轮提交→Antigravity:\(cfg.commitEvery == 0 ? "关" : "开") | dryRun=\(cfg.dryRun)")

var idleSince: Date? = nil
var cycles = 0
var lastSentAt: Date? = nil
var awaitingStart = false
var awaitSince: Date? = nil
var consecutiveFailures = 0
var lastGenerating: Bool? = nil
var lastCacheRefresh = Date()
var lastCommitCycle = 0
let commitEvery = cfg.commitEvery ?? kDefaultCommitEvery
let commitPrompt = cfg.commitPrompt ?? kDefaultCommitPrompt

signal(SIGINT)  { _ in log("🛑 收到 SIGINT，退出"); exit(0) }
signal(SIGTERM) { _ in log("🛑 收到 SIGTERM，退出"); exit(0) }

while true {
    autoreleasepool {
        if fm.fileExists(atPath: stopFile) { log("🛑 检测到 STOP 文件，退出"); exit(0) }
        if fm.fileExists(atPath: pauseFile) {
            if lastGenerating != nil { log("⏸ PAUSE：暂停中"); lastGenerating = nil }
            usleep(UInt32(cfg.pollIntervalSec * 1_000_000)); return
        }

        let s = takeSnapshot()
        guard s.appRunning else { log("⚠️ Gemini 未运行，等待…"); usleep(2_000_000); return }
        guard s.cacheOK, s.inputEl != nil else {
            log("⚠️ 输入区缓存失效（界面可能变化），重建中…")
            cache = AXCache(); _ = buildCache()
            usleep(UInt32(cfg.pollIntervalSec * 1_000_000)); return
        }
        // 定期重建缓存，避免 UI 重排后拿到旧引用
        if Date().timeIntervalSince(lastCacheRefresh) > 600 {
            cache = AXCache(); _ = buildCache(); lastCacheRefresh = Date()
            log("🔄 缓存已定期重建")
        }

        // 只盯目标会话，避免发到别的对话
        if !cfg.conversationKeyword.isEmpty && !s.windowTitle.contains(cfg.conversationKeyword) {
            if lastGenerating != true { log("⚠️ 当前窗口非目标会话「\(cfg.conversationKeyword)」（\(s.windowTitle)），暂停自动发送") }
            lastGenerating = true; idleSince = nil
            usleep(UInt32(cfg.pollIntervalSec * 1_000_000)); return
        }

        if lastGenerating != s.generating {
            log("\(s.generating ? "🟢 AI 开始生成" : "🔵 AI 本轮结束（stop_button 消失）") | 会话状态=\(s.conversationState)")
            let justEnded = (lastGenerating == true && !s.generating)
            lastGenerating = s.generating
            // 每完成 commitEvery 轮，在窗口里给 Antigravity 发一次提交推送 prompt
            if justEnded, commitEvery > 0, cycles > 0, cycles % commitEvery == 0, cycles != lastCommitCycle {
                lastCommitCycle = cycles
                log("📦 第 \(cycles) 轮完成（每 \(commitEvery) 轮触发）→ 触发 Antigravity：「\(commitPrompt)」")
                _ = triggerAntigravity(cfg, prompt: commitPrompt)
                // 触发后把焦点还给 Gemini，免得影响后续轮次
                if cfg.activateApp {
                    NSRunningApplication.runningApplications(withBundleIdentifier: kBundleID).first?
                        .activate(options: [])
                    usleep(300_000)
                }
            }
        }

        // 发送后确认：必须看到 stop_button 出现，否则视为发送失败（限额/报错）
        if awaitingStart {
            if s.generating {
                log("✅ 第 \(cycles) 轮已成功接上（AI 开始生成）")
                awaitingStart = false; awaitSince = nil; consecutiveFailures = 0; idleSince = nil
            } else if let t = awaitSince, Date().timeIntervalSince(t) > cfg.startTimeoutSec {
                consecutiveFailures += 1
                awaitingStart = false; awaitSince = nil
                let (panel, hints) = extraHints()
                log("❌ 第 \(cycles) 轮发送后 \(Int(cfg.startTimeoutSec))s 内 AI 未开始生成，判定失败\(hints.isEmpty ? "" : " | 提示: \(hints.joined(separator: " / "))")")
                if panel { log("   ⚠️ 检测到「用量限额」面板，可能命中额度限制") }
                if consecutiveFailures >= 2 {
                    log("🛑 连续 2 次发送未生效，自动停止以免空转烧额度")
                    try? "auto-stopped: consecutive failures".write(toFile: stopFile, atomically: true, encoding: .utf8)
                    exit(1)
                }
            }
            usleep(UInt32(cfg.pollIntervalSec * 1_000_000)); return
        }

        if s.generating {
            idleSince = nil
        } else {
            if idleSince == nil { idleSince = Date() }
            let idleFor = Date().timeIntervalSince(idleSince!)
            if idleFor >= cfg.idleStableSec {
                if cfg.maxCycles > 0 && cycles >= cfg.maxCycles { log("🏁 已达最大轮数 \(cfg.maxCycles)，正常收工"); exit(0) }
                if let last = lastSentAt, Date().timeIntervalSince(last) < cfg.minCycleIntervalSec {
                    usleep(UInt32(cfg.pollIntervalSec * 1_000_000)); return
                }
                if !s.inputValue.isEmpty {
                    log("⚠️ 输入框有未发送内容「\(s.inputValue.prefix(40))」，跳过以免覆盖")
                    idleSince = nil; usleep(UInt32(cfg.pollIntervalSec * 1_000_000)); return
                }
                let round = cycles + 1
                if cfg.dryRun {
                    log("🧪 [DRY-RUN] 第 \(round) 轮：AI 已空闲 \(Int(idleFor))s，将发送「\(cfg.prompt)」（未实际发送）")
                    cycles = round; lastSentAt = Date(); idleSince = nil
                } else {
                    log("📤 第 \(round) 轮：AI 已空闲 \(Int(idleFor))s，发送「\(cfg.prompt)」")
                    let (ok, fill, send) = sendPrompt(cfg)
                    if ok {
                        log("   填入=\(fill) 发送=\(send)")
                        cycles = round; lastSentAt = Date()
                        awaitingStart = true; awaitSince = Date()
                    } else {
                        log("   ❌ 发送失败：\(fill)")
                        consecutiveFailures += 1
                        if consecutiveFailures >= 2 { log("🛑 连续失败，停止"); exit(1) }
                    }
                    idleSince = nil
                }
            }
        }
        usleep(UInt32(cfg.pollIntervalSec * 1_000_000))
    }
}
