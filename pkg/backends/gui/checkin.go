package gui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// Checkin opens the app, lets its daily check-in happen (clicking a visible
// 签到/打卡 button when one is found), then closes what it launched.
//
// An app that is already open is normally left open: the check-in button is
// pressed in the existing window instead, so the user's session survives.
// With CloseRunning the existing instance is closed first and the check-in
// runs on a fresh launch, which also works for apps whose daily reward is
// only granted at startup.
func (d *Driver) Checkin(ctx context.Context, req backends.CheckinRequest) (res backends.CheckinResult, err error) {
	d.turnMu.Lock()
	defer d.turnMu.Unlock()

	restarted := false
	if win, ok := d.findWindow(ctx); ok {
		if !req.CloseRunning {
			res.Already = true
			if win.Minimized {
				_ = d.auto.Restore(ctx, win.Hwnd)
			}
			res.Clicked = d.clickCheckin(ctx, win.Hwnd, req)
			if res.Clicked {
				res.Note = "已在运行，已点击签到"
			} else {
				res.Note = "已在运行，未发现签到按钮"
			}
			return res, nil
		}
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			return res, fmt.Errorf("关闭正在运行的 %s 失败：%w", d.profile.Name, cerr)
		}
		restarted = true
	} else if running, _ := backends.ProcessRunning(d.profile.ProcessNames); running {
		if !req.CloseRunning {
			return backends.CheckinResult{Already: true, Note: "进程在运行但找不到窗口，跳过"}, nil
		}
		if cerr := backends.StopProcesses(d.profile.ProcessNames); cerr != nil {
			return res, fmt.Errorf("关闭正在运行的 %s 失败：%w", d.profile.Name, cerr)
		}
		restarted = true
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
	deadline := time.Now().Add(wait)
	var win Window
	for {
		if w, ok := d.findWindow(ctx); ok {
			win = w
			break
		}
		if time.Now().After(deadline) {
			return res, fmt.Errorf("%w：启动 %s 后 %s 内没有出现窗口", backends.ErrUnavailable, d.profile.Name, wait)
		}
		if !sleepCtx(ctx, time.Second) {
			return res, ctx.Err()
		}
	}
	if win.Minimized {
		_ = d.auto.Restore(ctx, win.Hwnd)
	}

	if d.clickCheckin(ctx, win.Hwnd, req) {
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

// clickCheckin polls for the configured check-in button; freshly opened apps
// often show their home screen a moment after the frame appears, and some
// reward bubbles pop up much later.
func (d *Driver) clickCheckin(ctx context.Context, hwnd int64, req backends.CheckinRequest) bool {
	pattern := strings.TrimSpace(d.profile.Checkin.Pattern)
	if pattern == "" || hwnd == 0 {
		return false
	}
	wait := time.Duration(d.profile.Checkin.ClickWaitSeconds) * time.Second
	interval := 1200 * time.Millisecond
	if wait > 15*time.Second {
		interval = 1500 * time.Millisecond
	}
	entrance := strings.TrimSpace(d.profile.Checkin.Entrance)
	entered := entrance == ""
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		// Bound each probe so one slow accessibility query cannot eat the
		// whole check-in budget.
		probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		var ok bool
		var err error
		if !entered {
			ok, err = d.auto.ClickName(probeCtx, hwnd, entrance)
			if err == nil && ok {
				entered = true
				if req.Log != nil {
					req.Log.Info("checkin entrance opened", "profile", d.profile.Name)
				}
			}
		} else {
			ok, err = d.auto.ClickName(probeCtx, hwnd, pattern)
			if err == nil && ok {
				if req.Log != nil {
					req.Log.Info("checkin clicked", "profile", d.profile.Name)
				}
				cancel()
				return true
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
