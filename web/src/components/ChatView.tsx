import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import DOMPurify from 'dompurify'
import { useStore } from '../store'
import { isRunning } from '../lib/format'
import type { Conversation, ConvMessage } from '../types'
import { BrandMark } from './Brand'
import { ArrowUpIcon, BotIcon, ChevronDownIcon, SpinnerIcon, SquareIcon } from './icons'

function toneOf(outcome?: string): string {
  switch (outcome) {
    case 'failed':
      return 'bg-rose-400/80'
    case 'aborted':
      return 'bg-amber-400/80'
    default:
      return 'bg-emerald-400/70'
  }
}

function InlineCode({ text }: { text: string }) {
  const parts = text.split('`')
  return (
    <>
      {parts.map((part, i) =>
        i % 2 === 1 ? (
          <code
            key={i}
            className="rounded bg-ink-800 px-1 py-0.5 font-mono text-[11.5px] text-[#e0e0e0]"
          >
            {part}
          </code>
        ) : (
          <span key={i}>{part}</span>
        ),
      )}
    </>
  )
}

function GoalBanner({ goal, onStop }: { goal: NonNullable<Conversation['goal']>; onStop: () => void }) {
  const label =
    goal.status === 'running' ? `第 ${goal.round}/${goal.max_rounds} 轮` : goal.status === 'passed' ? '已达成' : goal.status === 'failed' ? '未达成' : '已停止'
  return (
    <div className="shrink-0 border-b border-line bg-ink-850/70">
      <div className="mx-auto flex max-w-[760px] items-center gap-2 px-5 py-2">
        <span className="shrink-0 rounded border border-amber-400/30 bg-amber-400/10 px-1.5 py-px font-mono text-[10px] text-amber-200/80">
          GOAL
        </span>
        <span className="min-w-0 flex-1 truncate text-[12px] text-[#d6d6d6]" title={goal.objective}>
          {goal.objective}
        </span>
        <span className="shrink-0 font-mono text-[10px] text-[#8a8a8a]">{label}</span>
        {goal.active && (
          <button
            type="button"
            onClick={onStop}
            className="shrink-0 rounded border border-line px-1.5 py-0.5 text-[10px] text-[#a8a8a8] hover:bg-ink-800 hover:text-[#e6e6e6]"
          >
            停止
          </button>
        )}
      </div>
      {goal.last_reason && (
        <div className="mx-auto max-w-[760px] truncate px-5 pb-1.5 text-[10.5px] text-[#7a7a7a]" title={goal.last_reason}>
          最近验收：{goal.last_reason}
        </div>
      )}
    </div>
  )
}

function RichHTML({ html }: { html: string }) {
  const clean = useMemo(
    () =>
      DOMPurify.sanitize(html, {
        USE_PROFILES: { html: true },
        FORBID_ATTR: ['style'],
        ADD_DATA_URI_TAGS: ['img'],
      }),
    [html],
  )
  if (!clean) return null
  return <div className="divvy-rich" dangerouslySetInnerHTML={{ __html: clean }} />
}

function RichText({ text }: { text: string }) {
  const parts = text.split('```')
  return (
    <div className="text-[13px] leading-[1.7] text-[#d6d6d6]">
      {parts.map((part, i) =>
        i % 2 === 1 ? (
          <pre
            key={i}
            className="my-2 overflow-x-auto rounded-md border border-line bg-ink-950 p-3 font-mono text-[12px] leading-relaxed text-[#cccccc]"
          >
            {part.replace(/^[a-zA-Z0-9_-]+\n/, '')}
          </pre>
        ) : (
          <span key={i} className="whitespace-pre-wrap break-words">
            <InlineCode text={part} />
          </span>
        ),
      )}
    </div>
  )
}

function MessageRow({ m, backend }: { m: ConvMessage; backend: string }) {
  if (m.kind === 'user') {
    return (
      <div className="flex justify-end">
        <div className="max-w-[86%] whitespace-pre-wrap break-words rounded-2xl rounded-br-md bg-ink-750 px-3.5 py-2 text-[13px] leading-[1.65] text-[#ececec]">
          {m.text}
        </div>
      </div>
    )
  }
  if (m.kind === 'model_reply') {
    return (
      <div className="flex gap-3">
        <BrandMark size={20} className="mt-0.5" />
        <div className="min-w-0 flex-1">
          <div className="mb-1 text-[10.5px] font-medium text-[#7a7a7a]">{backend}</div>
          {m.html ? <RichHTML html={m.html} /> : <RichText text={m.text} />}
        </div>
      </div>
    )
  }
  if (m.kind === 'run_finished') {
    return (
      <div className="flex items-center gap-2 pl-[32px] text-[11px] text-[#7f7f7f]">
        <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${toneOf(m.outcome)}`} />
        <span className="min-w-0">{m.text}</span>
      </div>
    )
  }
  if (m.kind === 'notice') {
    return <p className="pl-[32px] text-[11px] leading-relaxed text-amber-200/70">{m.text}</p>
  }
  if (m.kind === 'run_started') {
    return null
  }
  return <p className="text-[11px] text-[#6f6f6f]">{m.text}</p>
}

const suggestions = [
  '读一遍这个项目，给我一份改进清单',
  '把当前测试跑一遍，并修复失败',
  '实现一个小功能，补上测试',
  '/goal 修复并跑通全部测试',
]

export function ChatView() {
  const conv = useStore((s) => s.current)
  const backends = useStore((s) => s.backends)
  const busy = useStore((s) => s.busy)
  const send = useStore((s) => s.send)
  const abort = useStore((s) => s.abort)
  const switchBackend = useStore((s) => s.switchBackend)
  const refreshCurrent = useStore((s) => s.refreshCurrent)

  const [text, setText] = useState('')
  const scroller = useRef<HTMLDivElement>(null)
  const area = useRef<HTMLTextAreaElement>(null)
  const running = isRunning(conv)

  useEffect(() => {
    if (!running || !conv) return
    const t = setInterval(() => void refreshCurrent(), 1500)
    return () => clearInterval(t)
  }, [running, conv?.id, refreshCurrent])

  useEffect(() => {
    const el = scroller.current
    if (el) el.scrollTop = el.scrollHeight
  }, [conv?.messages?.length, conv?.live_assistant, conv?.backend_stage])

  if (!conv) return null

  const messages = conv.messages ?? []
  const autoAvailable = backends.some((b) => b.available)
  const autoOption = { name: 'auto', kind: 'auto', available: autoAvailable, launchable: true }
  const baseOptions = backends.some((b) => b.name === conv.backend)
    ? backends
    : [{ name: conv.backend, kind: 'gui', available: true, launchable: true }, ...backends]
  const options = [autoOption, ...baseOptions]
  const currentValue = conv.backend_auto ? 'auto' : conv.backend
  const fallback = conv.backend_fallback ?? []

  function grow() {
    const el = area.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(200, Math.max(64, el.scrollHeight))}px`
  }

  async function submit() {
    if (!text.trim() || running || busy) return
    if (await send(text)) {
      setText('')
      requestAnimationFrame(grow)
    }
  }

  function onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
      e.preventDefault()
      void submit()
    }
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {conv.goal && (conv.goal.active || running) && (
        <GoalBanner goal={conv.goal} onStop={() => void abort()} />
      )}
      <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto">
        {messages.length === 0 && !running ? (
          <div className="mx-auto flex min-h-full w-full max-w-[760px] flex-col items-center justify-center px-5 py-10">
            <BrandMark size={40} />
            <h1 className="mt-4 text-[19px] font-medium tracking-tight text-[#ededed]">
              想让 {conv.backend} 做什么？
            </h1>
            <p className="mt-1.5 max-w-[440px] text-center text-[12px] leading-relaxed text-[#7a7a7a]">
              divvy 会把请求输入它的窗口、读回结果；上层对话始终保存在本机。切换执行者不会丢上下文。
            </p>
            <div className="mt-5 flex flex-wrap justify-center gap-2">
              {suggestions.map((s) => (
                <button
                  key={s}
                  type="button"
                  onClick={() => {
                    setText(s)
                    area.current?.focus()
                    requestAnimationFrame(grow)
                  }}
                  className="rounded-full border border-line bg-ink-850 px-3 py-1.5 text-[11.5px] text-[#a8a8a8] transition hover:bg-ink-800 hover:text-[#e6e6e6]"
                >
                  {s}
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="mx-auto w-full max-w-[760px] space-y-5 px-5 py-6">
            {messages.map((m) => (
              <MessageRow key={m.id} m={m} backend={conv.backend} />
            ))}
            {running && (
              <div className="flex gap-3">
                <BrandMark size={20} className="mt-0.5" />
                <div className="min-w-0 flex-1">
                  <div className="mb-1 flex items-center gap-2 text-[10.5px] text-[#7a7a7a]">
                    <span className="font-medium">{conv.backend}</span>
                    <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-emerald-400/70" />
                    <span>正在工作</span>
                  </div>
                  <p className="whitespace-pre-wrap break-words text-[13px] leading-[1.7] text-[#d6d6d6]">
                    {conv.live_assistant || conv.backend_stage || '正在读取窗口输出…'}
                  </p>
                </div>
              </div>
            )}
          </div>
        )}
      </div>

      <div className="shrink-0 px-4 pb-3 pt-1">
        <div className="mx-auto w-full max-w-[760px]">
          <div className="rounded-xl border border-line bg-ink-850 shadow-[0_10px_36px_rgba(0,0,0,0.5)] transition focus-within:border-ink-600">
            <textarea
              ref={area}
              rows={2}
              value={text}
              onChange={(e) => {
                setText(e.target.value)
                grow()
              }}
              onKeyDown={onKeyDown}
              disabled={running}
              placeholder={running ? `${conv.backend} 正在工作${conv.goal?.active ? '（Goal 循环）' : ''}…` : `给 ${conv.backend} 安排任务，或 /goal <目标> 自动验收…`}
              className="block max-h-[200px] min-h-[64px] w-full resize-none bg-transparent px-3.5 pt-3 text-[13px] leading-6 text-[#e8e8e8] outline-none placeholder:text-[#5c5c5c] disabled:opacity-60"
            />
            <div className="flex items-center gap-1.5 px-2 pb-2">
              <label className="relative flex items-center gap-1 rounded-md px-1.5 py-1 text-[11px] text-[#a8a8a8] transition hover:bg-ink-800">
                <BotIcon width={13} height={13} className="shrink-0" />
                <select
                  value={currentValue}
                  disabled={running || busy}
                  onChange={(e) => {
                    const next = e.target.value
                    if (next && next !== currentValue) void switchBackend(next)
                  }}
                  title={running ? '执行中不能切换；先中止本轮' : '切换底层 Agent；选 auto 会让 divvy 自动挑可用 Agent 并自动换人'}
                  className="cursor-pointer appearance-none bg-transparent pr-4 text-[11px] text-[#c9c9c9] outline-none disabled:cursor-not-allowed disabled:opacity-60"
                >
                  {options.map((b) => (
                    <option key={b.name} value={b.name} disabled={!b.available} className="bg-ink-850">
                      {b.name === 'auto' ? 'auto（自动选）' : b.name}
                      {b.available ? (b.launchable ? '' : '（需手动启动）') : '（不可用）'}
                    </option>
                  ))}
                </select>
                <ChevronDownIcon width={10} height={10} className="pointer-events-none absolute right-1 text-[#6f6f6f]" />
              </label>
              {fallback.length > 0 && (
                <span className="max-w-[220px] truncate text-[10px] text-[#666666]" title={`额度用尽后备选：${fallback.join(' → ')}`}>
                  备选 {fallback.join(' → ')}
                </span>
              )}
              <span className="ml-auto" />
              {running ? (
                <button
                  type="button"
                  onClick={() => void abort()}
                  disabled={busy}
                  title="中止本轮"
                  className="flex h-7 w-7 items-center justify-center rounded-full bg-[#e6e6e6] text-[#141414] transition hover:bg-white disabled:opacity-50"
                >
                  {busy ? <SpinnerIcon width={12} height={12} /> : <SquareIcon width={11} height={11} />}
                </button>
              ) : (
                <button
                  type="button"
                  onClick={() => void submit()}
                  disabled={busy || !text.trim()}
                  title="发送 (⌘/Ctrl + Enter)"
                  className="flex h-7 w-7 items-center justify-center rounded-full bg-[#e6e6e6] text-[#141414] transition hover:bg-white disabled:bg-ink-700 disabled:text-[#5c5c5c]"
                >
                  {busy ? <SpinnerIcon width={12} height={12} /> : <ArrowUpIcon width={14} height={14} />}
                </button>
              )}
            </div>
          </div>
          <p className="mt-1.5 text-center text-[10px] text-[#5c5c5c]">
            {running ? `${conv.backend} 在自己的窗口里执行，不支持中途插入指令` : '⌘/Ctrl + Enter 发送 · /goal 自动验收循环 · 外部 Agent 执行'}
          </p>
        </div>
      </div>
    </div>
  )
}
