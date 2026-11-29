package server

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestConversationMemoryLongKeepsNewestAndValidUTF8(t *testing.T) {
	c := &Conversation{}
	for i := 1; i <= 80; i++ {
		c.Messages = append(c.Messages, ConvMessage{
			Kind: kindUser,
			Text: fmt.Sprintf("第%d轮 决定-%03d：%s", i, i, strings.Repeat("长中文内容", 400)),
		})
		c.Messages = append(c.Messages, ConvMessage{
			Kind: kindModelReply,
			Text: fmt.Sprintf("已完成第%d轮，文件 feature_%03d.go 已更新 %s", i, i, strings.Repeat("结果说明", 400)),
		})
		c.Messages = append(c.Messages, ConvMessage{Kind: kindRunFinished, Outcome: "completed", Text: "ok"})
	}

	mem := conversationMemory(c)
	if !utf8.ValidString(mem) {
		t.Fatal("handoff memory is not valid UTF-8")
	}
	if len(mem) > memMaxBytes+256 {
		t.Fatalf("memory size = %d, budget = %d", len(mem), memMaxBytes)
	}
	for _, want := range []string{"共 80 轮", "最近 6 轮为完整记录", "第80轮", "第75轮", "第40轮", "最早的"} {
		if !strings.Contains(mem, want) {
			t.Fatalf("memory missing %q:\n%.500s", want, mem)
		}
	}
	if strings.Contains(mem, "决定-001") {
		t.Fatal("the earliest turn should be omitted once the budget is exhausted")
	}
	if i40, i75 := strings.Index(mem, "第40轮"), strings.Index(mem, "第75轮"); i40 < 0 || i75 < 0 || i40 > i75 {
		t.Fatalf("old/new turns are out of order: old=%d new=%d", i40, i75)
	}
}

func TestHandoffTranscriptIsLosslessForLongConversation(t *testing.T) {
	s, _ := newTestServer(t)
	c := &Conversation{
		ID:      "conv_test_handoff_001",
		Title:   "long migration",
		WorkDir: t.TempDir(),
	}
	for i := 1; i <= 80; i++ {
		c.Messages = append(c.Messages, ConvMessage{
			Kind: kindUser,
			Text: fmt.Sprintf("决定-%03d：开头 %s 结尾标记 END-%03d", i, strings.Repeat("长内容", 400), i),
		})
		c.Messages = append(c.Messages, ConvMessage{
			Kind: kindModelReply,
			Text: fmt.Sprintf("完成决定-%03d %s", i, strings.Repeat("结果", 300)),
		})
		c.Messages = append(c.Messages, ConvMessage{Kind: kindRunFinished, Outcome: "completed", Text: "ok"})
	}

	path, err := s.writeHandoffTranscript(c)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.Valid(data) {
		t.Fatal("transcript is not valid UTF-8")
	}
	for _, want := range []string{"# divvy 上层会话完整记录", "总轮次：80", "决定-001", "结尾标记 END-001", "决定-080"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("transcript missing %q", want)
		}
	}
	mem := conversationMemory(c)
	if strings.Contains(mem, "结尾标记 END-001") {
		t.Fatal("test setup is wrong: compressed memory should have dropped the early full text")
	}
}
