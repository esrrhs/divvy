package server

import (
	"testing"

	"github.com/esrrhs/divvy/pkg/agent"
)

func TestConversationViewIncludesLiveAssistantHTML(t *testing.T) {
	s, _ := newTestServer(t)
	run := &backendRun{done: make(chan struct{})}
	run.apply(agent.Update{Kind: agent.UpdateDelta, Text: "plain", HTML: "<p><b>rich</b></p>"})
	s.mu.Lock()
	if s.runs == nil {
		s.runs = map[string]*backendRun{}
	}
	s.runs["conv_live"] = run
	s.mu.Unlock()

	view := s.viewConversation(&Conversation{ID: "conv_live", Backend: "alpha"})
	if view.LiveAssistant != "plain" {
		t.Fatalf("live text = %q", view.LiveAssistant)
	}
	if view.LiveAssistantHTML != "<p><b>rich</b></p>" {
		t.Fatalf("live html = %q", view.LiveAssistantHTML)
	}
	if view.RunPhase != "running" {
		t.Fatalf("run_phase = %q", view.RunPhase)
	}
}
