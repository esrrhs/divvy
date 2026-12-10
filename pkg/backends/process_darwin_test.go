//go:build darwin

package backends

import "testing"

func TestProcessCandidates(t *testing.T) {
	cases := []struct {
		path string
		want []string
	}{
		{"/Applications/Qoder.app/Contents/MacOS/Qoder", []string{"Qoder", "Qoder"}},
		{"/Applications/Trae CN.app/Contents/MacOS/Electron", []string{"Electron", "Trae CN"}},
		{
			"/Applications/Trae CN.app/Contents/Frameworks/Electron Helper.app/Contents/MacOS/Electron Helper",
			[]string{"Electron Helper", "Trae CN", "Electron Helper"},
		},
		{"/usr/local/bin/divvy", []string{"divvy"}},
		{"", nil},
	}
	for _, c := range cases {
		got := processCandidates(c.path)
		if len(got) != len(c.want) {
			t.Fatalf("processCandidates(%q) = %v, want %v", c.path, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("processCandidates(%q) = %v, want %v", c.path, got, c.want)
			}
		}
	}
}

func TestParseProcessTable(t *testing.T) {
	out := "  501 /Applications/Qoder.app/Contents/MacOS/Qoder\n" +
		"    1 /sbin/launchd\n" +
		"  777 /Applications/Trae CN.app/Contents/MacOS/Electron\n" +
		"garbage line\n" +
		"\n"
	entries := parseProcessTable(out)
	if len(entries) != 2 {
		t.Fatalf("entries = %v, want 2 rows (pid 1 skipped)", entries)
	}
	if entries[0].PID != 501 || entries[1].PID != 777 {
		t.Fatalf("entries = %v", entries)
	}
}

func TestMatchProcess(t *testing.T) {
	e := procEntry{PID: 777, Path: "/Applications/Trae CN.app/Contents/MacOS/Electron"}
	if !matchProcess([]string{"Trae CN", "Trae", "trae"}, e) {
		t.Fatal("bundle name should match")
	}
	if matchProcess([]string{"WorkBuddy"}, e) {
		t.Fatal("other bundle must not match")
	}
	// "Electron" as a configured name matches by base name; that is the
	// user's explicit choice, but the default profiles never use it.
	if !matchProcess([]string{"Electron"}, procEntry{PID: 1, Path: "/Applications/WorkBuddy.app/Contents/MacOS/Electron"}) {
		t.Fatal("explicit base-name match should work")
	}
	helper := procEntry{PID: 778, Path: "/Applications/Trae CN.app/Contents/Frameworks/Electron Helper.app/Contents/MacOS/Electron Helper"}
	if !matchProcess([]string{"Trae CN"}, helper) {
		t.Fatal("helper inside the bundle should match")
	}
	winStyle := procEntry{PID: 10, Path: "/Applications/DoubaoWork.app/Contents/MacOS/DoubaoWork"}
	if !matchProcess([]string{"DoubaoWork.exe"}, winStyle) {
		t.Fatal(".exe suffix from Windows-style config should be tolerated")
	}
}
