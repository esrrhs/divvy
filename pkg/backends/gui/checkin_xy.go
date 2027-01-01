package gui

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strconv"
	"strings"
	"time"

	"github.com/esrrhs/divvy/pkg/backends"
)

// coordinateStep reports the check-in point configured as "xy=<fromLeft>,
// <fromBottom>" (points from the window's left and bottom edges). Some apps
// (豆包工作) draw their own UI and expose no accessibility controls, so the
// daily button can only be reached by its fixed position.
func (d *Driver) coordinateStep() (fromLeft, fromBottom float64, ok bool) {
	for _, raw := range d.profile.Checkin.Steps {
		if left, bottom, found := parseCoordinateStep(raw); found {
			return left, bottom, true
		}
	}
	return 0, 0, false
}

func parseCoordinateStep(raw string) (fromLeft, fromBottom float64, ok bool) {
	body, isXY := strings.CutPrefix(strings.TrimSpace(raw), "xy=")
	if !isXY {
		return 0, 0, false
	}
	left, bottom, found := strings.Cut(body, ",")
	if !found {
		return 0, 0, false
	}
	l, lerr := strconv.ParseFloat(strings.TrimSpace(left), 64)
	b, berr := strconv.ParseFloat(strings.TrimSpace(bottom), 64)
	if lerr != nil || berr != nil {
		return 0, 0, false
	}
	return l, b, true
}

// applyXYCheckin clicks the fixed check-in point and proves the claim by the
// blue daily button being present before the click and gone after it. A
// self-drawn app gives no text tree, so the button's pixels are the only proof;
// comparing "did anything change" would mistake the app's own loading animation
// for a successful claim. It retries within the profile's poll window because
// the card may take a few seconds to render after launch.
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
	deadline := time.Now().Add(guiClickWaitFor(d.profile))
	for {
		before, _ := shotter.Screenshot(ctx, hwnd)
		if img, ok := decodeShot(before); ok {
			cx, cy, mapped := buttonCenterPx(img, winW, winH, fromLeft, fromBottom)
			if mapped && buttonPresent(img, cx, cy) {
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
					if aimg, aok := decodeShot(after); aok {
						acx, acy, amapped := buttonCenterPx(aimg, winW, winH, fromLeft, fromBottom)
						if amapped && !buttonPresent(aimg, acx, acy) {
							res.Verified = true
							res.Detail = "已点击「立即签到」，签到卡片消失（附截图）"
							res.Note = res.Detail
							return
						}
					}
					res.Detail = "已点击「立即签到」，但签到卡片仍在"
				}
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
// and a white one, so a box around the center must be mostly blue or mostly
// white; a stray bright pixel elsewhere does not count.
func buttonPresent(img image.Image, cx, cy int) bool {
	hit, total := 0, 0
	for y := cy - 12; y <= cy+12; y += 4 {
		for x := cx - 30; x <= cx+30; x += 6 {
			r, g, b, _ := img.At(x, y).RGBA()
			r8, g8, b8 := r>>8, g>>8, b>>8
			total++
			blue := b8 > 200 && r8 < 120 && g8 > 100 && g8 < 200 && b8-r8 > 100
			white := r8 > 200 && g8 > 200 && b8 > 200
			if blue || white {
				hit++
			}
		}
	}
	return total > 0 && hit*2 > total
}
