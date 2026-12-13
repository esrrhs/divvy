//go:build windows

package backends

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestProcessImageNamesDedupesAndNormalizes(t *testing.T) {
	got := processImageNames([]string{"DoubaoWork", "DoubaoWork.exe", " Doubaowork.EXE ", "", "ttdaemon"})
	want := []string{"doubaowork", "ttdaemon"}
	if len(got) != len(want) {
		t.Fatalf("processImageNames = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("processImageNames = %v, want %v", got, want)
		}
	}
}

func TestParseTasklistKeepsPIDAndSkipsNoise(t *testing.T) {
	out := `"DoubaoWork.exe","1234","Console","1","230,236 K"
"chrome.exe","5678","Console","1","10 K"
"","bad","Console","1","1 K"
"notepad.exe","x","Console","1","1 K"
`
	entries, err := parseTasklist(out)
	if err != nil {
		t.Fatalf("parseTasklist: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want 2 valid rows", entries)
	}
	if entries[0].PID != 1234 || entries[0].Name != "doubaowork" {
		t.Fatalf("first entry = %+v", entries[0])
	}
	if pids := matchProcessIDs(entries, []string{"doubaowork"}); len(pids) != 1 || pids[0] != 1234 {
		t.Fatalf("matchProcessIDs = %v, want [1234]", pids)
	}
}

func TestStillRunningErrorMentionsAccessDenied(t *testing.T) {
	err := stillRunningError([]string{"doubaowork"}, []int{1234, 5678}, errAccessDenied)
	msg := err.Error()
	for _, want := range []string{"2 个进程", "doubaowork", "1234", "5678", "管理员"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q missing %q", msg, want)
		}
	}
}

func TestProcessGone(t *testing.T) {
	if !processGone(errInvalidParameter) {
		t.Fatal("ERROR_INVALID_PARAMETER should count as gone")
	}
	if processGone(errors.New("Access is denied.")) {
		t.Fatal("access denied is not gone")
	}
}

// The native snapshot must see the current process; the tasklist fallback used
// to fail with "access denied" in the packaged GUI app, which looked like
// "nothing is running".
func TestListProcessesSeesSelf(t *testing.T) {
	entries, err := listProcesses()
	if err != nil {
		t.Fatalf("listProcesses: %v", err)
	}
	if len(entries) < 5 {
		t.Fatalf("snapshot looks empty: %d entries", len(entries))
	}
	self := os.Getpid()
	for _, e := range entries {
		if e.PID == self {
			return
		}
	}
	t.Fatalf("current pid %d missing from snapshot", self)
}
