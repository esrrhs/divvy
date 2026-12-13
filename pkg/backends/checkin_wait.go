package backends

import "time"

// WaitGone blocks until no process of the app is running and has stayed gone
// for a short settle window, then reports true. Electron apps keep a
// single-instance lock and a few helpers alive for a moment after taskkill, so
// a relaunch started the instant the last PID disappears is forwarded to the
// dying instance and exits immediately - which looks exactly like "the app
// rejects the debug switch".
func WaitGone(names []string, timeout time.Duration) bool {
	if len(names) == 0 {
		return true
	}
	settle := 900 * time.Millisecond
	deadline := time.Now().Add(timeout)
	var quietSince time.Time
	for {
		running, _ := ProcessRunning(names)
		if running {
			quietSince = time.Time{}
		} else {
			if quietSince.IsZero() {
				quietSince = time.Now()
			}
			if time.Since(quietSince) >= settle {
				return true
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}
