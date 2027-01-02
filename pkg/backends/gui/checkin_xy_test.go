package gui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/esrrhs/divvy/pkg/backends"
)

// fakeXYAuto models 豆包工作: the check-in card is absent until the window
// receives a pointer gesture, then appears, and disappears after the click.
type fakeXYAuto struct {
	*fakeAuto
	poked   bool
	clicked bool
}

func (f *fakeXYAuto) Screenshot(context.Context, int64) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 800))
	dark := color.RGBA{20, 20, 20, 255}
	white := color.RGBA{255, 255, 255, 255}
	for y := 0; y < 800; y++ {
		for x := 0; x < 300; x++ {
			img.Set(x, y, dark)
		}
	}
	if f.poked && !f.clicked {
		for y := 680; y <= 704; y++ {
			for x := 203; x <= 266; x++ {
				img.Set(x, y, white)
			}
		}
	}
	return encodePNG(img), nil
}

func (f *fakeXYAuto) Poke(context.Context, int64, float64, float64) (bool, error) {
	f.poked = true
	return true, nil
}

func (f *fakeXYAuto) ClickXY(context.Context, int64, float64, float64) (bool, error) {
	f.clicked = true
	return true, nil
}

func TestXYCheckinPokesWindowToRevealCard(t *testing.T) {
	auto := &fakeXYAuto{fakeAuto: &fakeAuto{wins: []Window{{Hwnd: 7, Width: 300, Height: 800}}}}
	p := backends.Profile{
		Name: "doubao",
		Kind: "gui",
		Checkin: backends.CheckinProfile{
			Enabled:     true,
			Steps:       []string{"xy=226,102"},
			WaitSeconds: 5,
		},
	}.Normalize()
	d, err := newDriver(p, auto)
	if err != nil {
		t.Fatal(err)
	}
	res := backends.CheckinResult{}
	d.applyXYCheckin(context.Background(), 7, 226, 102, &res)
	if !auto.poked || !auto.clicked {
		t.Fatalf("poked=%v clicked=%v detail=%q", auto.poked, auto.clicked, res.Detail)
	}
	if res.Verified || !strings.Contains(res.Detail, "未检测到积分到账证据") {
		t.Fatalf("card disappearing alone must not verify: %+v", res)
	}
}

func TestCoordinateStepParsing(t *testing.T) {
	d := &Driver{profile: backends.Profile{Checkin: backends.CheckinProfile{
		Steps: []string{"css=ignored", "xy=140,98"},
	}}}
	l, b, ok := d.coordinateStep()
	if !ok || l != 140 || b != 98 {
		t.Fatalf("coordinateStep = %v,%v,%v want 140,98,true", l, b, ok)
	}
	none := &Driver{profile: backends.Profile{Checkin: backends.CheckinProfile{Steps: []string{"^签到$"}}}}
	if _, _, ok := none.coordinateStep(); ok {
		t.Fatal("coordinateStep should report false without an xy step")
	}
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestButtonPresentDetectsBlueButton(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 200))
	dark := color.RGBA{20, 20, 20, 255}
	blue := color.RGBA{61, 144, 252, 255}
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			img.Set(x, y, dark)
		}
	}
	if buttonPresent(img, 100, 100) {
		t.Fatal("buttonPresent flagged a dark window")
	}
	for y := 80; y < 120; y++ {
		for x := 40; x < 160; x++ {
			img.Set(x, y, blue)
		}
	}
	if !buttonPresent(img, 100, 100) {
		t.Fatal("buttonPresent missed the blue button")
	}
}

func TestButtonPresentDetectsWhiteButton(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 200))
	dark := color.RGBA{20, 20, 20, 255}
	white := color.RGBA{245, 245, 245, 255}
	text := color.RGBA{30, 30, 30, 255}
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			img.Set(x, y, dark)
		}
	}
	for y := 80; y < 120; y++ {
		for x := 40; x < 160; x++ {
			img.Set(x, y, white)
		}
	}
	// A few dark glyph pixels inside the button must not hide it.
	for y := 96; y < 104; y++ {
		for x := 70; x < 130; x++ {
			img.Set(x, y, text)
		}
	}
	if !buttonPresent(img, 100, 100) {
		t.Fatal("buttonPresent missed the white button")
	}
}

// The white variant seen on 豆包工作 is a small button whose dark label glyphs
// used to pull a fixed sample grid below the 50% threshold. Its real geometry
// (button x203-266/y680-704, configured point 226,698) must still register.
func TestButtonPresentDetectsOffsetWhiteButtonWithDarkText(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 800))
	dark := color.RGBA{20, 20, 20, 255}
	white := color.RGBA{255, 255, 255, 255}
	text := color.RGBA{30, 30, 30, 255}
	for y := 0; y < 800; y++ {
		for x := 0; x < 300; x++ {
			img.Set(x, y, dark)
		}
	}
	for y := 680; y <= 704; y++ {
		for x := 203; x <= 266; x++ {
			img.Set(x, y, white)
		}
	}
	for y := 688; y <= 698; y++ {
		for x := 214; x <= 254; x++ {
			img.Set(x, y, text)
		}
	}
	if !buttonPresent(img, 226, 698) {
		t.Fatal("buttonPresent missed the white button with dark glyphs")
	}
}

// A line of light text on the dark sidebar must not look like a button.
func TestButtonPresentIgnoresLightText(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 800))
	dark := color.RGBA{20, 20, 20, 255}
	white := color.RGBA{230, 230, 230, 255}
	for y := 0; y < 800; y++ {
		for x := 0; x < 300; x++ {
			img.Set(x, y, dark)
		}
	}
	// Sparse glyph strokes: no solid 40px horizontal run anywhere.
	for y := 688; y <= 704; y += 4 {
		for x := 200; x <= 260; x += 12 {
			for dx := 0; dx < 5; dx++ {
				img.Set(x+dx, y, white)
			}
		}
	}
	if buttonPresent(img, 226, 698) {
		t.Fatal("buttonPresent mistook sidebar text for a button")
	}
}

func TestButtonCenterPxMapsWindowPoint(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2560, 1378)) // 2x of a 1280x689 window
	x, y, ok := buttonCenterPx(img, 1280, 689, 140, 98)
	if !ok || x != 280 || y != 1182 {
		t.Fatalf("buttonCenterPx = %d,%d,%v want 280,1182,true", x, y, ok)
	}
	if _, _, ok := buttonCenterPx(img, 0, 0, 140, 98); ok {
		t.Fatal("buttonCenterPx should fail without window dimensions")
	}
}

func TestDecodeShotRejectsGarbage(t *testing.T) {
	if _, ok := decodeShot(nil); ok {
		t.Fatal("decodeShot accepted nil")
	}
	if _, ok := decodeShot([]byte("not a png")); ok {
		t.Fatal("decodeShot accepted garbage")
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	if _, ok := decodeShot(encodePNG(img)); !ok {
		t.Fatal("decodeShot rejected a valid PNG")
	}
}
