package backends

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// BuildHandoff renders the brief that lets a different app take over an
// in-flight upper conversation. It is sent together with the user's next
// request (drivers append the request after a "本轮请求" separator), so the
// new app starts with the same decisions, constraints, and work log instead
// of a blank chat.
//
// The brief deliberately tells the receiver to verify against the workspace:
// the summary is lossy, while the files are the source of truth.
func BuildHandoff(from, to, workdir, memory, worklog, transcript string) string {
	var b strings.Builder
	b.WriteString("【divvy 会话接管说明】\n")
	if from != "" && to != "" && !strings.EqualFold(from, to) {
		fmt.Fprintf(&b, "你正在接手一个原先由 %s 执行的进行中会话，现在由你（%s）继续。divvy 保留着上层对话，因此上下文不会丢。\n", from, to)
	} else {
		b.WriteString("你正在接手一个已经在 divvy 中进行中的会话。divvy 保留着上层对话，因此上下文不会丢。\n")
	}
	if workdir != "" {
		fmt.Fprintf(&b, "工作目录：%s\n", workdir)
	}
	memory = strings.TrimSpace(memory)
	if memory != "" {
		b.WriteString("\n上层对话摘要（近期轮次较完整，更早的已压缩；摘要可能有损）：\n")
		b.WriteString(memory)
		b.WriteByte('\n')
	}
	worklog = strings.TrimSpace(worklog)
	if worklog != "" {
		b.WriteString("\n最近工作日志：\n")
		b.WriteString(worklog)
		b.WriteByte('\n')
	}
	transcript = strings.TrimSpace(transcript)
	if transcript != "" {
		b.WriteString("\n完整上层对话记录（只读）：")
		b.WriteString(transcript)
		b.WriteString("\n摘要省略或压缩的细节以该文件为准；需要较早上下文时直接读取它。\n")
	}
	b.WriteString("\n接手要求：\n")
	b.WriteString("1. 工作区里的文件才是事实来源；摘要只用于定位，不要盲信。先检查相关文件和当前状态再动手。\n")
	b.WriteString("2. 延续摘要里的约束、已做出的决定和未完成事项，不要重复已完成的工作。\n")
	b.WriteString("3. 摘要不足以覆盖当前任务时，读取上面的完整对话记录文件，不要凭猜测继续。\n")
	b.WriteString("4. 不要复述本说明，直接处理随后给出的本轮请求。\n")
	return b.String()
}

// ComposePrompt joins a handoff brief and the actual request into one
// message. One message (instead of an intro plus a task) avoids apps that
// treat the intro as the task and start working before the request arrives.
func ComposePrompt(handoff, prompt string) string {
	handoff = strings.TrimSpace(handoff)
	prompt = strings.TrimSpace(prompt)
	if handoff == "" {
		return prompt
	}
	if prompt == "" {
		return handoff
	}
	return handoff + "\n\n---\n本轮请求：\n" + prompt
}

// Summarize collapses whitespace and truncates text for notices/logs.
func Summarize(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if max <= 0 || len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
