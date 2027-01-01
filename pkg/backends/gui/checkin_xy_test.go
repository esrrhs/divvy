package gui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/esrrhs/divvy/pkg/backends"
)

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

func TestParseCoordinateStepRejectsInvalidValues(t *testing.T) {
	for _, step := range []string{"xy=29", "x=29,73", "xy=no,73", "xy=29,no"} {
		if _, _, ok := parseCoordinateStep(step); ok {
			t.Fatalf("parseCoordinateStep(%q) unexpectedly succeeded", step)
		}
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
