import { useMemo, useState } from 'react'
import { useStore } from '../store'
import { isRunning, shortPath, timeAgo } from '../lib/format'
import { MessageIcon, PlusIcon, SearchIcon, SpinnerIcon, TrashIcon } from './icons'

function bucketOf(iso: string, today: number, yesterday: number): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '更早'
  if (t >= today) return '今天'
  if (t >= yesterday) return '昨天'
  return '更早'
}

export function Sidebar() {
  const conversations = useStore((s) => s.conversations)
  const currentId = useStore((s) => s.current?.id ?? null)
  const newChat = useStore((s) => s.newChat)
  const open = useStore((s) => s.open)
  const remove = useStore((s) => s.remove)
  const busy = useStore((s) => s.busy)
  const [query, setQuery] = useState('')
  const [deleting, setDeleting] = useState<string | null>(null)

  const groups = useMemo(() => {
    const now = new Date()
    const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
    const yesterday = today - 86_400_000
    const q = query.trim().toLowerCase()
    const filtered = conversations.filter((c) => {
      if (!q) return true
      return (
        c.title.toLowerCase().includes(q) ||
        c.workdir.toLowerCase().includes(q) ||
        c.backend.toLowerCase().includes(q)
      )
    })
    const order = ['今天', '昨天', '更早']
    const map = new Map<string, typeof filtered>()
    for (const c of filtered) {
      const key = bucketOf(c.updated_at, today, yesterday)
      const list = map.get(key) ?? []
      list.push(c)
      map.set(key, list)
    }
    return order
      .filter((k) => map.has(k))
      .map((label) => ({ label, items: map.get(label) ?? [] }))
  }, [conversations, query])

  async function onDelete(id: string, title: string) {
    if (!window.confirm(`删除对话「${title}」？上层记录会一并删除。`)) return
    setDeleting(id)
    await remove(id)
    setDeleting(null)
  }

  return (
    <aside className="flex w-[260px] shrink-0 flex-col border-r border-line bg-ink-850">
      <div className="flex items-center justify-between px-3 pb-1 pt-3">
        <span className="text-[10.5px] font-medium uppercase tracking-[0.1em] text-[#7a7a7a]">
          Chats
        </span>
        <button type="button" className="icon-btn h-6 w-6" onClick={() => newChat()} title="新对话">
          <PlusIcon width={14} height={14} />
        </button>
      </div>

      <div className="px-2.5 pb-2 pt-1">
        <div className="flex h-7 items-center gap-1.5 rounded-md border border-line bg-ink-950 px-2">
          <SearchIcon width={12} height={12} className="shrink-0 text-[#6f6f6f]" />
          <input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索对话"
            className="w-full bg-transparent text-[11.5px] text-[#d0d0d0] outline-none placeholder:text-[#5c5c5c]"
          />
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
        {groups.length === 0 && (
          <p className="px-2 py-8 text-center text-[11.5px] leading-relaxed text-[#6f6f6f]">
            {query ? '没有匹配的对话' : '还没有对话，点 + 开始'}
          </p>
        )}
        {groups.map((g) => (
          <div key={g.label} className="mb-1">
            <div className="px-2 pb-1 pt-3 text-[10px] font-medium uppercase tracking-[0.08em] text-[#666666]">
              {g.label}
            </div>
            <ul>
              {g.items.map((c) => {
                const active = c.id === currentId
                const running = isRunning(c)
                return (
                  <li key={c.id} className="group relative">
                    <button
                      type="button"
                      onClick={() => void open(c.id)}
                      title={`${c.title}\n${c.workdir}`}
                      className={`flex w-full items-center gap-2 rounded-md px-2 py-[7px] text-left transition ${
                        active ? 'bg-ink-750' : 'hover:bg-ink-800/70'
                      }`}
                    >
                      <span className="flex h-3.5 w-3.5 shrink-0 items-center justify-center text-[#6f6f6f]">
                        {running ? <SpinnerIcon width={11} height={11} /> : <MessageIcon width={13} height={13} />}
                      </span>
                      <span className="min-w-0 flex-1">
                        <span className={`block truncate text-[12px] ${active ? 'text-[#f0f0f0]' : 'text-[#d0d0d0]'}`}>
                          {c.title}
                        </span>
                        <span className="mt-0.5 flex items-center gap-1 truncate text-[10px] text-[#6b6b6b]">
                          <span className="truncate font-mono">{shortPath(c.workdir)}</span>
                          <span>·</span>
                          <span className="shrink-0">{c.backend_auto ? `auto · ${c.backend}` : c.backend}</span>
                          <span className="ml-auto shrink-0">{timeAgo(c.updated_at)}</span>
                        </span>
                      </span>
                    </button>
                    <button
                      type="button"
                      aria-label="删除对话"
                      title="删除对话"
                      disabled={busy || deleting === c.id}
                      onClick={() => void onDelete(c.id, c.title)}
                      className="absolute right-1 top-1 hidden rounded p-1 text-[#7a7a7a] hover:bg-ink-700 hover:text-rose-300 group-hover:block"
                    >
                      <TrashIcon width={12} height={12} />
                    </button>
                  </li>
                )
              })}
            </ul>
          </div>
        ))}
      </div>

      <div className="border-t border-line px-3 py-2 text-[10px] text-[#666666]">
        对话保存在本机 · 执行者是外部 Agent
      </div>
    </aside>
  )
}
