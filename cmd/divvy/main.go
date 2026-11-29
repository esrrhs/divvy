// divvy is a single-binary agent proxy: it owns the upper conversation and
// drives other agent apps (Qoder, WorkBuddy, Trae, …) through their own
// windows. It never reverse-proxies their APIs.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
	"github.com/esrrhs/divvy/pkg/backends/cdp"
	"github.com/esrrhs/divvy/pkg/backends/gui"
	"github.com/esrrhs/divvy/pkg/desktop"
	"github.com/esrrhs/divvy/pkg/server"
	webui "github.com/esrrhs/divvy/web"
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
		fmt.Fprint(os.Stderr, `divvy — 上层会话代理，底层由其它 Agent 应用执行

用法:
  divvy [flags]

默认打开独立桌面窗口（WebView2）。-web 用系统浏览器打开；
-no-open 只跑本地服务，不创建任何 UI。常用参数:
`)
		fs.PrintDefaults()
	}
	workdir := fs.String("workdir", "", "默认项目目录（默认当前目录）")
	datadir := fs.String("datadir", defaultDataDir(), "对话存储目录")
	port := fs.Int("port", 0, "监听端口（0 = 自动选择）")
	noOpen := fs.Bool("no-open", false, "只跑本地服务/API，不创建任何窗口")
	web := fs.Bool("web", false, "用系统默认浏览器打开 UI（不创建桌面窗口）")
	webviewDebug := fs.Bool("webview-debug", false, "打开 WebView2 调试工具（开发用）")
	backend := fs.String("backend", "", "新对话的默认执行者（auto / qoder / workbuddy / trae / dumate / minimax / backends.json 里的名字）")
	fallback := fs.String("backend-fallback", "", "额度用尽时按顺序切换的执行者，逗号分隔")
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
		return fmt.Errorf("不再接受目标参数：启动后在窗口里对话；用法见 -h")
	}

	wd := strings.TrimSpace(*workdir)
	if wd == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		wd = cwd
	}
	if abs, err := filepath.Abs(wd); err == nil {
		wd = abs
	}

	desktopMode := !*noOpen && !*web && runtime.GOOS == "windows"
	out := io.Writer(os.Stdout)
	if desktopMode {
		if f, err := openAppLog(*datadir); err == nil {
			defer f.Close()
			out = f
		} else {
			out = os.Stderr
		}
	}

	reg, err := buildRegistry(*datadir, *config)
	if err != nil {
		return err
	}
	if def := strings.ToLower(strings.TrimSpace(*backend)); def != "" && !strings.EqualFold(def, "auto") && !reg.Has(def) {
		return fmt.Errorf("未知的 -backend %q（可用: %s 或 auto）", *backend, strings.Join(reg.Names(), ", "))
	}
	for _, name := range splitList(*fallback) {
		if !reg.Has(name) {
			return fmt.Errorf("未知的 -backend-fallback %q（可用: %s）", name, strings.Join(reg.Names(), ", "))
		}
	}

	opts := []server.Option{
		server.WithWorkdir(wd),
		server.WithBackends(reg, *backend, splitList(*fallback)),
		server.WithLogger(func(format string, args ...any) {
			fmt.Fprintf(out, format+"\n", args...)
		}),
	}
	if dist, ok := webui.DistFS(); ok {
		opts = append(opts, server.WithStatic(dist))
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
	fmt.Fprintf(out, "  workdir %s\n", wd)
	fmt.Fprintf(out, "  data    %s\n", *datadir)
	def := strings.TrimSpace(*backend)
	if def == "" {
		def = "(在界面里选择)"
	}
	fmt.Fprintf(out, "  agents  %s  default=%s\n", strings.Join(reg.Names(), ", "), def)
	fmt.Fprintln(out, "────────────────────────────────────────────────────────")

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

func openAppLog(dataDir string) (*os.File, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dataDir, "divvy.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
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

func splitList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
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
