import { useEffect, useState } from 'react'
import { api } from '../api/client'
import type { FsEntry } from '../types'
import { FolderIcon, PlusIcon, SpinnerIcon, XIcon } from './icons'

export function DirPicker({
  initial,
  onSelect,
  onClose,
}: {
  initial: string
  onSelect: (path: string) => void
  onClose: () => void
}) {
  const [path, setPath] = useState(initial)
  const [parent, setParent] = useState('')
  const [entries, setEntries] = useState<FsEntry[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [creating, setCreating] = useState(false)
  const [newName, setNewName] = useState('')
  const [createBusy, setCreateBusy] = useState(false)
  const [createError, setCreateError] = useState<string | null>(null)

  async function load(p: string) {
    setLoading(true)
    setError(null)
    try {
      const res = await api.browse(p)
      setPath(res.path)
      setParent(res.parent)
      setEntries(res.entries)
      setCreating(false)
      setNewName('')
      setCreateError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setLoading(false)
    }
  }

  async function createHere() {
    const name = newName.trim()
    if (!name || !path || createBusy) return
    setCreateBusy(true)
    setCreateError(null)
    try {
      const res = await api.createDirectory(path, name)
      onSelect(res.path)
    } catch (e) {
      setCreateError(e instanceof Error ? e.message : String(e))
    } finally {
      setCreateBusy(false)
    }
  }

  useEffect(() => {
    void load(initial)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-6">
      <div className="flex max-h-[80vh] w-full max-w-[540px] flex-col overflow-hidden rounded-xl border border-line bg-ink-850 shadow-2xl">
        <div className="flex items-center gap-2 border-b border-line px-4 py-2.5">
          <FolderIcon width={14} height={14} className="text-[#8a8a8a]" />
          <h3 className="text-[12px] font-medium text-[#e6e6e6]">选择或新建项目目录</h3>
          <button onClick={onClose} className="icon-btn ml-auto h-7 w-7" aria-label="关闭">
            <XIcon width={13} height={13} />
          </button>
        </div>
        <div className="border-b border-line px-4 py-2 font-mono text-[11px] text-[#9a9a9a]">
          {path}
        </div>
        <div className="border-b border-line px-4 py-2">
          {creating ? (
            <form
              className="flex items-center gap-1.5"
              onSubmit={(e) => {
                e.preventDefault()
                void createHere()
              }}
            >
              <FolderIcon width={13} height={13} className="shrink-0 text-[#6f6f6f]" />
              <input
                autoFocus
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
                placeholder="新文件夹名"
                className="min-w-0 flex-1 rounded border border-line bg-ink-950 px-2 py-1 text-[11.5px] text-[#d6d6d6] outline-none placeholder:text-[#5c5c5c]"
              />
              <button
                type="submit"
                disabled={!newName.trim() || createBusy}
                className="btn-primary h-7 px-2 text-[11px]"
              >
                {createBusy ? <SpinnerIcon width={11} height={11} /> : '创建并选择'}
              </button>
              <button
                type="button"
                className="btn-ghost h-7 px-2 text-[11px]"
                onClick={() => {
                  setCreating(false)
                  setNewName('')
                  setCreateError(null)
                }}
              >
                取消
              </button>
            </form>
          ) : (
            <button
              type="button"
              className="flex items-center gap-1.5 text-[11px] text-[#a8a8a8] hover:text-[#e6e6e6]"
              onClick={() => setCreating(true)}
            >
              <PlusIcon width={12} height={12} />
              新建文件夹
            </button>
          )}
          {createError && <p className="mt-1 text-[10.5px] text-rose-300">{createError}</p>}
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto px-2 py-2">
          {loading ? (
            <p className="flex items-center gap-2 px-2 py-3 text-[11.5px] text-[#7a7a7a]">
              <SpinnerIcon width={12} height={12} />
              读取目录…
            </p>
          ) : error ? (
            <p className="mx-2 rounded border border-rose-900/50 bg-rose-950/30 px-2 py-1.5 text-[11.5px] text-rose-300">
              {error}
            </p>
          ) : (
            <ul>
              {parent ? (
                <li>
                  <button
                    className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12px] text-[#c9c9c9] transition hover:bg-ink-800"
                    onClick={() => void load(parent)}
                  >
                    <FolderIcon width={13} height={13} className="text-[#6f6f6f]" />
                    ..
                  </button>
                </li>
              ) : null}
              {entries.filter((e) => e.type === 'dir').map((e) => (
                <li key={e.path}>
                  <button
                    className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12px] text-[#c9c9c9] transition hover:bg-ink-800"
                    onClick={() => void load(e.path)}
                  >
                    <FolderIcon width={13} height={13} className="text-[#6f6f6f]" />
                    {e.name}
                  </button>
                </li>
              ))}
              {entries.filter((e) => e.type === 'dir').length === 0 && (
                <li className="px-2 py-3 text-[11.5px] text-[#6f6f6f]">此目录下没有子文件夹。</li>
              )}
            </ul>
          )}
        </div>
        <div className="flex justify-end gap-2 border-t border-line px-4 py-2.5">
          <button className="btn-ghost" onClick={onClose}>
            取消
          </button>
          <button className="btn-primary" disabled={!path} onClick={() => onSelect(path)}>
            选择此目录
          </button>
        </div>
      </div>
    </div>
  )
}
