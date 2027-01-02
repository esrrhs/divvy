package gui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// coordinateStep reports the check-in point configured as "xy=<fromLeft>,
// <fromBottom>" (points from the window's left and bottom edges). Built-in
// apps locate the entry by text/selector; this remains as an explicit fallback
// for custom profiles whose app cannot be matched any other way.
func (d *Driver) coordinateStep() (fromLeft, fromBottom float64, ok bool) {
	for _, raw := range d.profile.Checkin.Steps {
		step := strings.TrimSpace(raw)
		body, isXY := strings.CutPrefix(step, "xy=")
		if !isXY {
			continue
		}
		left, bottom, found := strings.Cut(body, ",")
		if !found {
			continue
		}
		l, lerr := strconv.ParseFloat(strings.TrimSpace(left), 64)
		b, berr := strconv.ParseFloat(strings.TrimSpace(bottom), 64)
		if lerr != nil || berr != nil {
			continue
		}
		return l, b, true
	}
	return 0, 0, false
}

// applyXYCheckin clicks the fixed check-in point. The button's pixels only
// tell it when the card is there to press; success still requires actual
// credit-change proof (new credit-arrival OCR copy or a balance increase),
// never just the card disappearing. It retries within the profile's poll
// window because the card may take a few seconds to render after launch.
func (d *Driver) applyXYCheckin(ctx context.Context, hwnd int64, fromLeft, fromBottom float64, res *backends.CheckinResult) {
	xc, ok := d.auto.(xyClicker)
	if !ok {
		res.Detail = "该平台不支持坐标点击签到"
		res.Note = res.Detail
		return
	}
	shotter, _ := d.auto.(windowShotter)
	if shotter == nil {
		res.Detail = "该平台不支持截图，无法验证坐标签到"
		res.Note = res.Detail
		return
	}
	winW, winH := d.windowSize(ctx, hwnd)
	poker, _ := d.auto.(windowPoker)
	var lastPoke time.Time
	deadline := time.Now().Add(guiClickWaitFor(d.profile))
	for {
		before, _ := shotter.Screenshot(ctx, hwnd)
		if img, ok := decodeShot(before); ok {
			cx, cy, mapped := buttonCenterPx(img, winW, winH, fromLeft, fromBottom)
			if mapped && buttonPresent(img, cx, cy) {
				reader, hasOCR := d.auto.(ocrReader)
				successRe := regexp.MustCompile(compactCJK(backends.CheckinSuccessHint))
				beforeProof := map[string]bool{}
				var beforeBalance int64
				hasBalance := false
				if hasOCR {
					if pre, rerr := reader.OCR(ctx, hwnd); rerr == nil {
						beforeProof = ocrProofLabels(pre.Lines, successRe)
						beforeBalance, hasBalance = backends.ParseCheckinBalance(d.profile.Checkin.BalancePattern, ocrText(pre.Lines))
					}
				}
				clicked, cerr := xc.ClickXY(ctx, hwnd, fromLeft, fromBottom)
				if cerr != nil {
					d.logInfo("checkin xy click failed", "profile", d.profile.Name, "error", cerr)
				}
				if clicked {
					sleepCtx(ctx, 3*time.Second)
					after, _ := shotter.Screenshot(ctx, hwnd)
					res.Clicked = true
					res.ClickedLabel = "立即签到"
					if len(after) > 0 {
						res.Evidence = after
					}
					if hasOCR {
						verifyDeadline := time.Now().Add(guiVerifyWait)
						for time.Now().Before(verifyDeadline) {
							got, rerr := reader.OCR(ctx, hwnd)
							if rerr == nil {
								if hasBalance {
									if bal, ok := backends.ParseCheckinBalance(d.profile.Checkin.BalancePattern, ocrText(got.Lines)); ok && bal > beforeBalance {
										res.Verified = true
										res.Detail = fmt.Sprintf("已点击「立即签到」，积分余额 %d → %d", beforeBalance, bal)
										res.Note = res.Detail
										return
									}
								}
								if msg := ocrNewProof(got.Lines, successRe, beforeProof); msg != "" {
									res.Verified = true
									res.Detail = "已点击「立即签到」，出现确认：「" + backends.Summarize(msg, 60) + "」"
									res.Note = res.Detail
									return
								}
							}
							if !sleepCtx(ctx, 700*time.Millisecond) {
								break
							}
						}
					}
					if aimg, aok := decodeShot(after); aok {
						acx, acy, amapped := buttonCenterPx(aimg, winW, winH, fromLeft, fromBottom)
						if amapped && !buttonPresent(aimg, acx, acy) {
							res.Detail = "已点击「立即签到」，签到卡片消失，但未检测到积分到账证据，未确认成功"
							res.Note = res.Detail
							return
						}
					}
					res.Detail = "已点击「立即签到」，签到卡片仍在，未检测到积分到账证据"
				}
			}
		}
		// 豆包工作 only mounts its check-in card after the page receives a
		// pointer gesture; a fresh background launch otherwise sits on the
		// home screen with no card for the whole poll window. Poke an empty
		// corner (top-right, below the toolbar icons) to wake it.
		if poker != nil && winW > 0 && winH > 0 && (lastPoke.IsZero() || time.Since(lastPoke) >= 8*time.Second) {
			lastPoke = time.Now()
			if ok, err := poker.Poke(ctx, hwnd, float64(winW)*0.92, float64(winH)*0.88); err != nil {
				d.logInfo("checkin xy poke failed", "profile", d.profile.Name, "error", err)
			} else if ok {
				d.logInfo("checkin xy poked", "profile", d.profile.Name)
				if !sleepCtx(ctx, 900*time.Millisecond) || !time.Now().Before(deadline) {
					break
				}
				continue
			}
		}
		if !time.Now().Before(deadline) || !sleepCtx(ctx, 2*time.Second) {
			break
		}
	}
	if !res.Clicked {
		res.Detail = "未找到签到卡片（今日可能已领）"
	}
	res.Note = res.Detail
}

// windowSize returns the window's point dimensions, used to map the click point
// into screenshot pixels.
func (d *Driver) windowSize(ctx context.Context, hwnd int64) (w, h int) {
	wins, err := d.auto.ListWindows(ctx)
	if err != nil {
		return 0, 0
	}
	for _, win := range wins {
		if win.Hwnd == hwnd {
			return win.Width, win.Height
		}
	}
	return 0, 0
}

func decodeShot(b []byte) (image.Image, bool) {
	if len(b) == 0 {
		return nil, false
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, false
	}
	return img, true
}

// buttonCenterPx maps the check-in point (points from the window's left and
// bottom edges) into the screenshot's pixel coordinates.
func buttonCenterPx(img image.Image, winW, winH int, fromLeft, fromBottom float64) (x, y int, ok bool) {
	if winW <= 0 || winH <= 0 {
		return 0, 0, false
	}
	b := img.Bounds()
	scale := float64(b.Dx()) / float64(winW)
	x = b.Min.X + int(fromLeft*scale)
	y = b.Min.Y + int((float64(winH)-fromBottom)*scale)
	if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
		return 0, 0, false
	}
	return x, y, true
}

// buttonPresent reports whether the daily check-in button covers the point.
// The 豆包工作 "立即签到" button has been both a blue button (RGB≈(61,144,252))
// and a white one with dark label glyphs, and its exact rectangle shifts a few
// pixels between app versions. A fixed grid around the point used to count
// the dark glyph pixels as misses and reject the white button (41% < 50%).
// A button is instead recognized by a wide horizontal run of its fill color:
// a label glyph or a line of sidebar text never forms a 40px solid band.
func buttonPresent(img image.Image, cx, cy int) bool {
	b := img.Bounds()
	const (
		minRun   = 40 // a button is wider than any single glyph
		minRows  = 6  // a real button has several solid rows above/below the text
		scanHalf = 40
	)
	rows := 0
	for y := cy - 16; y <= cy+16; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		best, run := 0, 0
		for x := cx - scanHalf; x <= cx+scanHalf; x++ {
			if x < b.Min.X || x >= b.Max.X {
				run = 0
				continue
			}
			if buttonPixel(img, x, y) {
				run++
				if run > best {
					best = run
				}
			} else {
				run = 0
			}
		}
		if best >= minRun {
			rows++
		}
	}
	return rows >= minRows
}

// buttonPixel reports whether a pixel looks like the blue or white fill of the
// check-in button.
func buttonPixel(img image.Image, x, y int) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	r8, g8, b8 := r>>8, g>>8, b>>8
	blue := b8 > 200 && r8 < 120 && g8 > 100 && g8 < 200 && b8-r8 > 100
	white := r8 > 200 && g8 > 200 && b8 > 200
	return blue || white
}
