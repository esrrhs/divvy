package cdp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// Loop drives the app in a repeated-prompt loop: every time the assistant
// finishes a round, the same prompt is sent again until Loops rounds have been
// sent. It is exposed to the server through backends.Looper.
func (d *Driver) Loop(ctx context.Context, req backends.LoopRequest, onLog func(string)) error {
	log := func(format string, args ...any) {
		if onLog != nil {
			onLog(fmt.Sprintf(format, args...))
		}
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return fmt.Errorf("prompt 不能为空")
	}
	if req.Loops <= 0 {
		return fmt.Errorf("循环次数必须大于 0")
	}

	d.mu.Lock()
	d.log = req.Log
	pg, targetID, err := d.connect(ctx)
	d.mu.Unlock()
	if err != nil {
		return err
	}
	defer func() { _ = pg.Close() }()
	if err := d.waitComposer(ctx, pg); err != nil {
		return err
	}

	cfg := d.loop
	log("🚀 启动 | 上限=%d 轮 | 空闲稳定=%.0fs | 轮询=%.1fs",
		req.Loops, cfg.idleStable.Seconds(), cfg.pollInterval.Seconds())

	var (
		cycles              int
		idleSince           time.Time
		lastSentAt          time.Time
		awaitingStart       bool
		awaitSince          time.Time
		consecutiveFailures int
		haveBusy            bool
		lastBusy            bool
	)

	for {
		if err := ctx.Err(); err != nil {
			log("🛑 已停止")
			return err
		}
		st, err := pg.LoopState(ctx)
		if err != nil {
			if ctx.Err() != nil {
				log("🛑 已停止")
				return ctx.Err()
			}
			log("⚠️ 读取 DuMate 页面失败：%v", err)
			if !loopSleep(ctx, cfg.pollInterval) {
				log("🛑 已停止")
				return ctx.Err()
			}
			continue
		}
		if !haveBusy || lastBusy != st.Busy {
			if st.Busy {
				log("🟢 AI 开始生成")
			} else {
				log("🔵 AI 本轮结束（停止按钮消失）")
			}
			haveBusy, lastBusy = true, st.Busy
		}

		if st.Busy {
			idleSince = time.Time{}
			if awaitingStart {
				log("✅ 第 %d 轮已成功接上（AI 开始生成）", cycles)
				awaitingStart = false
				consecutiveFailures = 0
			}
		} else if awaitingStart {
			if time.Since(awaitSince) > cfg.startTimeout {
				awaitingStart = false
				consecutiveFailures++
				log("❌ 第 %d 轮发送后 %.0fs 内 AI 未开始生成，判定失败", cycles, cfg.startTimeout.Seconds())
				if consecutiveFailures >= 2 {
					log("🛑 连续 2 次发送未生效，自动停止以免空转")
					return fmt.Errorf("连续 2 次发送未生效，已自动停止")
				}
			}
		} else {
			if idleSince.IsZero() {
				idleSince = time.Now()
			}
			idleFor := time.Since(idleSince)
			if idleFor >= cfg.idleStable {
				if cycles >= req.Loops {
					log("🏁 已达最大轮数 %d，正常收工", req.Loops)
					return nil
				}
				if lastSentAt.IsZero() || time.Since(lastSentAt) >= cfg.minCycleInterval {
					round := cycles + 1
					log("📤 第 %d 轮：AI 已空闲 %.0fs，发送「%s」", round, idleFor.Seconds(), excerpt(prompt, 80))
					if err := d.loopSendPrompt(ctx, pg, targetID, prompt, req.Log); err != nil {
						if ctx.Err() != nil {
							log("🛑 已停止")
							return ctx.Err()
						}
						log("   ❌ 发送失败：%v", err)
						consecutiveFailures++
						if consecutiveFailures >= 2 {
							log("🛑 连续发送失败，停止")
							return fmt.Errorf("连续发送失败，已停止")
						}
					} else {
						cycles = round
						lastSentAt = time.Now()
						awaitingStart = true
						awaitSince = time.Now()
					}
					idleSince = time.Time{}
				}
			}
		}

		if !loopSleep(ctx, cfg.pollInterval) {
			log("🛑 已停止")
			return ctx.Err()
		}
	}
}

// loopSendPrompt writes the prompt into the composer and submits it.
func (d *Driver) loopSendPrompt(ctx context.Context, pg page, targetID, prompt string, log *slog.Logger) error {
	surf := &cdpSurface{driver: d, pg: pg, targetID: targetID, log: log}
	if err := surf.Write(ctx, prompt); err != nil {
		return err
	}
	for attempt := 0; attempt < 20; attempt++ {
		ok, err := surf.Submit(ctx)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if !loopSleep(ctx, 250*time.Millisecond) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("找不到发送按钮")
}

func loopSleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
