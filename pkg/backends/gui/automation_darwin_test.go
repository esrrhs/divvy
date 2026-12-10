//go:build darwin

package gui

import "testing"

func TestHwndRoundTrip(t *testing.T) {
	cases := [][2]int{{501, 1}, {777, 3}, {99998, 12}}
	for _, c := range cases {
		hwnd := encodeHwnd(c[0], c[1])
		pid, idx := decodeHwnd(hwnd)
		if pid != c[0] || idx != c[1] {
			t.Fatalf("round trip of (%d,%d) gave (%d,%d)", c[0], c[1], pid, idx)
		}
	}
}
