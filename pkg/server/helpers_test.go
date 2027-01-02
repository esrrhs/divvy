package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/esrrhs/divvy/pkg/backends"
)

func newTestServer(t *testing.T, opts ...Option) (*Server, *httptest.Server) {
	t.Helper()
	if len(opts) == 0 {
		opts = []Option{WithToken("test-token")}
	}
	s, err := New(t.TempDir(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func apiBase(ts *httptest.Server) string { return ts.URL + "/api" }

func apiDo(t *testing.T, method, url string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m
}

func scriptedRegistry(drivers map[string]*backends.Scripted) *backends.Registry {
	names := make([]string, 0, len(drivers))
	for name := range drivers {
		names = append(names, name)
	}
	sort.Strings(names)
	profiles := make([]backends.Profile, 0, len(names))
	for _, name := range names {
		// A check-in entry has to be declared, exactly like a real app: the
		// driver type alone no longer advertises the capability.
		profiles = append(profiles, backends.Profile{
			Name:    name,
			Kind:    "fake",
			Checkin: backends.CheckinProfile{Enabled: true},
		})
	}
	return backends.NewRegistry(profiles, map[string]backends.Factory{
		"fake": func(p backends.Profile) (backends.Driver, error) {
			if d, ok := drivers[p.Name]; ok {
				return d, nil
			}
			return nil, fmt.Errorf("no scripted driver %q", p.Name)
		},
	})
}

func backendServer(t *testing.T, drivers map[string]*backends.Scripted) (*Server, *httptest.Server) {
	t.Helper()
	reg := scriptedRegistry(drivers)
	return newTestServer(t, WithToken("test-token"), WithAgents(reg))
}
