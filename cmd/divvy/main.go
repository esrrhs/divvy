// divvy is a single-binary desktop-agent toolbox: one-click daily check-in
// for the configured agent apps and Loop Gemini for driving Gemini.app.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/esrrhs/divvy/pkg/agent"
	"github.com/esrrhs/divvy/pkg/backends"
	"github.com/esrrhs/divvy/pkg/backends/cdp"
	"github.com/esrrhs/divvy/pkg/backends/gui"
	"github.com/esrrhs/divvy/pkg/desktop"
	"github.com/esrrhs/divvy/pkg/server"
)

// version is overridable with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		msg := fmt.Sprintf("divvy 启动失败：%v", err)
		desktop.ShowError("divvy", msg)
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("divvy", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, `divvy — 桌面 Agent 辅助工具（一键签到 / Loop Gemini / Loop DuMate）

用法:
  divvy [flags]

默认打开独立桌面窗口（WebView2）。-web 用系统浏览器打开；
-no-open 只跑本地服务，不创建任何 UI。常用参数:
`)
		fs.PrintDefaults()
	}
	datadir := fs.String("datadir", defaultDataDir(), "数据存储目录")
	port := fs.Int("port", 0, "监听端口（0 = 自动选择）")
	noOpen := fs.Bool("no-open", false, "只跑本地服务/API，不创建任何窗口")
	web := fs.Bool("web", false, "用系统默认浏览器打开 UI（不创建桌面窗口）")
	webviewDebug := fs.Bool("webview-debug", false, "打开 WebView2 调试工具（开发用）")
	uiToken := fs.String("token", "", "固定 UI 访问 token（脚本/自动化用；默认每次随机生成）")
	logLevel := fs.String("log-level", "info", "日志级别：debug / info / warn / error")
	config := fs.String("backends-config", "", "覆盖内置应用描述的 JSON 路径（默认 <datadir>/backends.json）")
	showVersion := fs.Bool("version", false, "打印版本并退出")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Printf("divvy %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("不接受目标参数；用法见 -h")
	}

	desktopMode := !*noOpen && !*web && runtime.GOOS == "windows"
	var logFile *os.File
	if f, err := openAppLog(*datadir); err == nil {
		defer f.Close()
		logFile = f
	}
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(*logLevel)) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	logWriter := io.Writer(os.Stderr)
	if logFile != nil {
		logWriter = &logTee{file: logFile, console: os.Stderr, consoleEnabled: !desktopMode}
	}
	logger := slog.New(slog.NewTextHandler(logWriter, &slog.HandlerOptions{Level: level}))
	out := io.Writer(os.Stdout)
	if desktopMode && logFile != nil {
		out = logFile
	}

	if desktopMode {
		release, already, err := desktop.AcquireSingleInstance(*datadir)
		if err != nil {
			return fmt.Errorf("单实例锁失败：%w", err)
		}
		if already {
			if desktop.WaitActivateExisting("divvy", 6*time.Second) {
				logger.Info("existing divvy window activated")
				return nil
			}
			return fmt.Errorf("divvy 已在运行，但窗口没有响应；请结束旧进程后重试")
		}
		defer release()
		if desktop.ActivateExisting("divvy") {
			logger.Info("existing divvy window activated")
			return nil
		}
	}

	reg, err := buildRegistry(*datadir, *config)
	if err != nil {
		return err
	}

	opts := []server.Option{
		server.WithAgents(reg),
		server.WithLogger(logger),
	}
	if ex, err := reg.Executor("dumate"); err == nil {
		if l, ok := ex.(agent.Looper); ok {
			opts = append(opts, server.WithDuMateLooper(l))
		}
	}
	if t := strings.TrimSpace(*uiToken); t != "" {
		opts = append(opts, server.WithToken(t))
	}
	srv, err := server.New(*datadir, opts...)
	if err != nil {
		return err
	}

	httpSrv, accessURL, err := srv.Start(*port)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "────────────────────────────────────────────────────────")
	fmt.Fprintln(out, "divvy")
	if desktopMode {
		fmt.Fprintf(out, "  UI      http://%s/ (desktop window; token kept out of the log)\n", srv.Addr())
	} else {
		fmt.Fprintf(out, "  URL     %s\n", accessURL)
	}
	fmt.Fprintf(out, "  data    %s\n", *datadir)
	fmt.Fprintf(out, "  agents  %s\n", strings.Join(reg.Names(), ", "))
	fmt.Fprintln(out, "────────────────────────────────────────────────────────")

	mode := "desktop"
	if *noOpen {
		mode = "headless"
	} else if *web || runtime.GOOS != "windows" {
		mode = "browser"
	}
	logger.Info("divvy started",
		"version", version, "mode", mode, "datadir", *datadir,
		"addr", srv.Addr(), "agent_count", len(reg.Names()))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch {
	case *noOpen:
		<-ctx.Done()
	case *web || runtime.GOOS != "windows":
		if err := openBrowser(accessURL); err != nil {
			return fmt.Errorf("打开浏览器失败：%w", err)
		}
		<-ctx.Done()
	default:
		if err := desktop.Run(ctx, accessURL, *datadir, "divvy", *webviewDebug); err != nil {
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	return nil
}

type logTee struct {
	file           *os.File
	console        io.Writer
	consoleEnabled bool
}

func (w *logTee) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	if err != nil {
		return n, err
	}
	if w.consoleEnabled && w.console != nil {
		_, _ = w.console.Write(p)
	}
	return n, nil
}

func openAppLog(dataDir string) (*os.File, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir, "divvy.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > 5<<20 {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}

func buildRegistry(dataDir, configPath string) (*backends.Registry, error) {
	path := strings.TrimSpace(configPath)
	if path == "" {
		path = filepath.Join(dataDir, "backends.json")
	}
	overrides, err := backends.LoadProfilesFile(path)
	if err != nil {
		return nil, err
	}
	reg := backends.NewRegistry(backends.MergeProfiles(backends.DefaultProfiles(), overrides), nil)
	reg.RegisterFactory("gui", gui.New)
	reg.RegisterFactory("cdp", cdp.New)
	return reg, nil
}

func defaultDataDir() string {
	if v := strings.TrimSpace(os.Getenv("DIVVY_DATA")); v != "" {
		return v
	}
	switch runtime.GOOS {
	case "windows":
		if appdata := os.Getenv("APPDATA"); appdata != "" {
			return filepath.Join(appdata, "divvy")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "divvy")
		}
	default:
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "divvy")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".config", "divvy")
		}
	}
	return ".divvy"
}

func openBrowser(url string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name = "open"
		args = []string{url}
	case "windows":
		name = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	default:
		name = "xdg-open"
		args = []string{url}
	}
	return exec.Command(name, args...).Start()
}
