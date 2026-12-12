package cdp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// Checkin opens the app, lets its daily check-in happen (clicking a visible
// 签到/打卡 control when the page has one), then closes what it launched.
//
// An app that is already running is never closed: when divvy can reach its
// devtools page the check-in control is clicked there, otherwise the app is
// skipped. This keeps a window the user may be working in untouched.
func (d *Driver) Checkin(ctx context.Context, req backends.CheckinRequest) (res backends.CheckinResult, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.log = req.Log

	running, _ := backends.ProcessRunning(d.profile.ProcessNames)
	var livePage page
	if list, lerr := d.listTargets(ctx); lerr == nil {
		if target, perr := d.pickTarget(list); perr == nil {
			if pg, _, derr := d.dial(ctx, target); derr == nil {
				livePage = pg
			}
		}
	}
	restarted := false
	if req.CloseRunning && (livePage != nil || running) {
		if livePage != nil {
			_ = livePage.Close()
			livePage = nil
		}
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			return res, fmt.Errorf("关闭正在运行的 %s 失败：%w", d.profile.Name, cerr)
		}
		running = false
		restarted = true
	}
	if livePage != nil {
		res.Already = true
		if d.clickCheckin(ctx, livePage) {
			res.Clicked = true
			res.Note = "已在运行，已点击签到"
		} else {
			res.Note = "已在运行，未发现签到按钮"
		}
		_ = livePage.Close()
		return res, nil
	}
	if running {
		return backends.CheckinResult{Already: true, Note: "已在运行且未开调试端口，跳过；勾选“已运行也关闭”可重启后签到"}, nil
	}

	launched, lerr := d.launch()
	if lerr != nil {
		return res, lerr
	}
	if !launched {
		return res, fmt.Errorf("%w：%s 没有可用的启动路径，请在 backends.json 配置 launch", backends.ErrUnavailable, d.profile.Name)
	}
	res.Launched = true
	defer func() {
		// The check-in already happened at this point, so a slow close is
		// reported as a note instead of failing the whole item.
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			res.Note = backends.AppendNote(res.Note, "应用未能关闭："+cerr.Error())
		}
	}()

	wait := req.Wait
	if wait <= 0 {
		wait = time.Duration(d.profile.Timing.LaunchWaitSeconds) * time.Second
		if wait < 45*time.Second {
			wait = 45 * time.Second
		}
	}
	// Probe the debug page for a bounded window. Launchers that reject
	// Chromium switches (some VS Code forks) exit at once; there is no point
	// waiting the full budget for them, and a plain relaunch still lets the
	// app record its daily check-in. Cold starts on slow machines can take
	// a minute, so the cap is generous.
	probe := wait
	if probe > 60*time.Second {
		probe = 60 * time.Second
	}
	launchedAt := time.Now()
	deadline := launchedAt.Add(probe)
	var pg page
	var connected Target
	for time.Now().Before(deadline) {
		if target, ferr := d.findTarget(ctx); ferr == nil {
			if p, _, derr := d.dial(ctx, target); derr == nil {
				pg = p
				connected = target
				break
			}
		}
		if time.Since(launchedAt) > 6*time.Second {
			if alive, _ := backends.ProcessRunning(d.profile.ProcessNames); !alive {
				break
			}
		}
		if !sleepCtx(ctx, 1200*time.Millisecond) {
			return res, ctx.Err()
		}
	}
	if pg == nil {
		return d.checkinWithoutPage(ctx, res, restarted)
	}
	defer func() { _ = pg.Close() }()
	if d.log != nil {
		d.log.Info("checkin page connected", "profile", d.profile.Name, "title", connected.Title, "url", connected.URL)
	}

	if d.clickCheckin(ctx, pg) {
		res.Clicked = true
		res.Note = "已点击签到"
	} else {
		res.Note = "已打开应用完成登录签到"
	}
	if restarted {
		res.Note = "已关闭原实例，" + res.Note
	}
	hold := req.Hold
	if hold <= 0 {
		hold = time.Duration(d.profile.Checkin.HoldSeconds) * time.Second
	}
	if !sleepCtx(ctx, hold) {
		return res, ctx.Err()
	}
	return res, nil
}

// checkinWithoutPage handles apps the debug protocol cannot reach: it keeps
// whatever process is running (relaunching plainly when the debug launch
// exited), lets it stay open long enough to record the daily check-in, and
// leaves the actual closing to the caller's deferred StopProcesses.
func (d *Driver) checkinWithoutPage(ctx context.Context, res backends.CheckinResult, restarted bool) (backends.CheckinResult, error) {
	alive, _ := backends.ProcessRunning(d.profile.ProcessNames)
	if !alive {
		ok, err := d.launchWith(nil)
		if err != nil {
			return res, err
		}
		if !ok {
			return res, fmt.Errorf("%w：%s 没有可用的启动路径", backends.ErrUnavailable, d.profile.Name)
		}
		if !sleepCtx(ctx, 3*time.Second) {
			return res, ctx.Err()
		}
		alive, _ = backends.ProcessRunning(d.profile.ProcessNames)
		if !alive {
			return res, fmt.Errorf("%w：启动 %s 后进程立即退出（应用可能不接受调试参数）", backends.ErrUnavailable, d.profile.Name)
		}
		res.Note = "已按普通方式启动完成登录签到（未能连接调试页面，未点击签到）"
	} else {
		res.Note = "已启动应用完成登录签到（未能连接调试页面，未点击签到）"
	}
	if restarted {
		res.Note = "已关闭原实例，" + res.Note
	}
	if d.log != nil {
		d.log.Info("checkin without debug page", "profile", d.profile.Name)
	}
	hold := time.Duration(d.profile.Checkin.HoldSeconds) * time.Second
	if hold < 12*time.Second {
		hold = 12 * time.Second
	}
	if !sleepCtx(ctx, hold) {
		return res, ctx.Err()
	}
	return res, nil
}

// clickCheckin polls for the configured check-in control; pages often render
// the composer before the daily-reward banner, and some bubbles pop up a
// minute or more after launch.
func (d *Driver) clickCheckin(ctx context.Context, pg page) bool {
	pattern := strings.TrimSpace(d.profile.Checkin.Pattern)
	if pattern == "" || pg == nil {
		return false
	}
	wait := time.Duration(d.profile.Checkin.ClickWaitSeconds) * time.Second
	interval := 1200 * time.Millisecond
	if wait > 15*time.Second {
		interval = 1500 * time.Millisecond
	}
	entrance := strings.TrimSpace(d.profile.Checkin.Entrance)
	selector := strings.TrimSpace(d.profile.Checkin.EntranceSelector)
	entered := entrance == ""
	opened := selector == ""
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		// Bound each probe: on a loaded machine a single evaluate can hang
		// for minutes and would otherwise eat the whole check-in budget.
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		// The claim control may already be visible (auto-delivered banner).
		if ok, err := pg.ClickText(probeCtx, pattern); err == nil && ok {
			if d.log != nil {
				d.log.Info("checkin clicked", "profile", d.profile.Name)
			}
			cancel()
			return true
		}
		if !opened {
			if ok, err := pg.Click(probeCtx, selector); err == nil && ok {
				opened = true
				if d.log != nil {
					d.log.Info("checkin entrance selector clicked", "profile", d.profile.Name, "selector", selector)
				}
			}
		} else if !entered {
			if ok, err := pg.ClickText(probeCtx, entrance); err == nil && ok {
				entered = true
				if d.log != nil {
					d.log.Info("checkin entrance opened", "profile", d.profile.Name)
				}
			}
		}
		cancel()
		if !sleepCtx(ctx, interval) {
			return false
		}
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
