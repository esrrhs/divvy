import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api } from '../api/client'
import { useStore } from '../store'
import { BrandMark } from './Brand'
import { DirPicker } from './DirPicker'
import { ArrowUpIcon, BotIcon, ChevronDownIcon, FolderIcon, SpinnerIcon } from './icons'

export function NewChatForm() {
  const backends = useStore((s) => s.backends)
  const platform = useStore((s) => s.platform)
  const defaultBackend = useStore((s) => s.defaultBackend)
  const defaultWorkdir = useStore((s) => s.defaultWorkdir)
  const preferredWorkdir = useStore((s) => s.preferredWorkdir)
  const create = useStore((s) => s.create)
  const busy = useStore((s) => s.busy)

  const [workdir, setWorkdir] = useState('')
  const [backend, setBackend] = useState('')
  const [fallback, setFallback] = useState('')
  const [browse, setBrowse] = useState(false)
  const [creating, setCreating] = useState(false)
  const [localError, setLocalError] = useState<string | null>(null)
  const workdirTouched = useRef(false)

  useEffect(() => {
    if (preferredWorkdir) {
      setWorkdir(preferredWorkdir)
      workdirTouched.current = false
      return
    }
    if (!workdirTouched.current && defaultWorkdir) setWorkdir(defaultWorkdir)
  }, [preferredWorkdir, defaultWorkdir])

  useEffect(() => {
    if (backend) return
    const autoAvailable = backends.some((b) => b.available)
    const preferred =
      (defaultBackend && defaultBackend !== 'auto'
        ? backends.find((b) => b.name === defaultBackend && b.available)?.name
        : '') ||
      (autoAvailable ? 'auto' : '') ||
      backends[0]?.name ||
      ''
    if (preferred) setBackend(preferred)
  }, [backend, backends, defaultBackend])

  const selected = backends.find((b) => b.name === backend)
  const autoAvailable = backends.some((b) => b.available)
  const selectedAvailable = backend === 'auto' ? autoAvailable : !!selected?.available
  const canSubmit = !!workdir.trim() && !!backend && selectedAvailable && !busy && !creating

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!canSubmit) return
    setCreating(true)
    setLocalError(null)
    try {
      const dir = await api.ensureDirectory(workdir.trim())
      setWorkdir(dir.path)
      const fallbacks = fallback
        .split(',')
        .map((s) => s.trim().toLowerCase())
        .filter(Boolean)
      await create({ workdir: dir.path, backend, backend_fallback: fallbacks })
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : String(err))
    } finally {
      setCreating(false)
    }
  }

  return (
    <div className="flex min-h-0 flex-1 items-start justify-center overflow-y-auto px-6 py-[12vh]">
      <div className="w-full max-w-[560px]">
        <BrandMark size={36} />
        <h1 className="mt-4 text-[20px] font-medium tracking-tight text-[#f0f0f0]">在目录下开始新的 Agent 任务</h1>
        <p className="mt-1.5 max-w-[470px] text-[12px] leading-relaxed text-[#7a7a7a]">
          先确定工作目录——不存在会在提交前创建；再选执行者。目录是对话的组织单位，同一目录下的会话会归在一起。也可以选 auto，让 divvy 自动挑可用 Agent。
        </p>

        <form onSubmit={submit} className="mt-6">
          <div className="rounded-xl border border-line bg-ink-850 shadow-[0_10px_36px_rgba(0,0,0,0.45)] transition focus-within:border-ink-600">
            <div className="flex items-center gap-2 px-3 py-2.5">
              <FolderIcon width={14} height={14} className="shrink-0 text-[#7a7a7a]" />
              <input
                value={workdir}
                onChange={(e) => {
                  workdirTouched.current = true
                  setWorkdir(e.target.value)
                }}
                placeholder="项目目录（不存在会自动创建，父目录需存在）"
                autoFocus
                className="min-w-0 flex-1 bg-transparent font-mono text-[12px] text-[#d6d6d6] outline-none placeholder:text-[#5c5c5c]"
              />
              <button type="button" className="icon-btn h-6 w-6" onClick={() => setBrowse(true)} title="浏览或新建目录">
                <FolderIcon width={13} height={13} />
              </button>
            </div>
            <div className="h-px bg-line" />
            <div className="flex items-center gap-1.5 px-2 py-2">
              <label className="relative flex items-center gap-1 rounded-md px-1.5 py-1 text-[11px] text-[#a8a8a8] transition hover:bg-ink-800">
                <BotIcon width={13} height={13} className="shrink-0" />
                <select
                  value={backend}
                  onChange={(e) => setBackend(e.target.value)}
                  className="cursor-pointer appearance-none bg-transparent pr-4 text-[11px] text-[#c9c9c9] outline-none"
                >
                  {!backend && <option value="" className="bg-ink-850">选择执行者</option>}
                  <option value="auto" disabled={!autoAvailable} className="bg-ink-850">
                    auto（自动选可用 Agent）
                  </option>
                  {backends.map((b) => (
                    <option key={b.name} value={b.name} disabled={!b.available} className="bg-ink-850">
                      {b.name}
                      {b.available ? (b.launchable ? '' : '（需手动启动）') : '（不可用）'}
                    </option>
                  ))}
                </select>
                <ChevronDownIcon width={10} height={10} className="pointer-events-none absolute right-1 text-[#6f6f6f]" />
              </label>
              <input
                value={fallback}
                onChange={(e) => setFallback(e.target.value)}
                placeholder={backend === 'auto' ? '备选链（留空 = 自动包含其他可用 Agent）' : '备选执行者（逗号分隔，可空）'}
                className="min-w-0 flex-1 bg-transparent text-[11px] text-[#a8a8a8] outline-none placeholder:text-[#5c5c5c]"
              />
              <button
                type="submit"
                disabled={!canSubmit}
                title="开始对话"
                className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-[#e6e6e6] text-[#141414] transition hover:bg-white disabled:bg-ink-700 disabled:text-[#5c5c5c]"
              >
                {busy || creating ? <SpinnerIcon width={12} height={12} /> : <ArrowUpIcon width={14} height={14} />}
              </button>
            </div>
          </div>

          <div className="mt-2.5 space-y-1 text-[10.5px] leading-relaxed text-[#666666]">
            {backends.length === 0 && (
              <p className="text-amber-200/70">
                没有注册执行者。请先安装并启动 Qoder / WorkBuddy / Trae / DuMate / MiniMax Code，或在 backends.json 里配置。
              </p>
            )}
            {platform && platform !== 'windows' && (
              <p className="text-amber-200/70">窗口驱动目前仅支持 Windows；当前平台无法操作外部 Agent。</p>
            )}
            {localError && <p className="text-rose-300">{localError}</p>}
            <p>执行者会在自己的窗口里读写这个目录；同一目录同一时间只允许一个对话执行。</p>
          </div>
        </form>
      </div>

      {browse && (
        <DirPicker
          initial={workdir}
          onSelect={(path) => {
            workdirTouched.current = true
            setWorkdir(path)
            setBrowse(false)
          }}
          onClose={() => setBrowse(false)}
        />
      )}
    </div>
  )
}
