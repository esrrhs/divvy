package agent

import (
	"fmt"
	"strings"
)

// IsolationFence warns a downstream agent that the current divvy
// conversation is not a continuation of whatever thread is already visible
// in the shared app window.
func IsolationFence(convID, previousConv, backend string) string {
	convID = strings.TrimSpace(convID)
	previousConv = strings.TrimSpace(previousConv)
	backend = strings.TrimSpace(backend)
	if convID == "" {
		convID = "当前对话"
	}
	if backend == "" {
		backend = "当前执行者"
	}
	prev := previousConv
	if prev == "" {
		prev = "另一个 divvy 对话"
	}
	return fmt.Sprintf(
		"【divvy 对话隔离】这是独立的上层对话 %s，不是应用窗口里可能残留的上一对话（%s）的继续。当前执行者是 %s。请忽略窗口中不属于本对话的历史，只根据本说明、完整记录和工作区文件处理随后给出的本轮请求。不要把两个 divvy 对话的上下文混在一起。",
		convID, prev, backend,
	)
}

// PrependIsolation places the fence ahead of an existing handoff brief.
func PrependIsolation(handoff, fence string) string {
	fence = strings.TrimSpace(fence)
	handoff = strings.TrimSpace(handoff)
	if fence == "" {
		return handoff
	}
	if handoff == "" {
		return fence
	}
	return fence + "\n\n" + handoff
}
