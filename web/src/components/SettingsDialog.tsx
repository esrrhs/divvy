import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../api/client'
import { GearIcon, SpinnerIcon, XIcon } from './icons'

export function SettingsDialog({ onClose }: { onClose: () => void }) {
  const [goalMax, setGoalMax] = useState('30')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let alive = true
    api
      .getSettings()
      .then((s) => {
        if (alive) setGoalMax(String(s.goal_max_rounds))
      })
      .catch((e) => {
        if (alive) setError(e instanceof Error ? e.message : String(e))
      })
      .finally(() => {
        if (alive) setLoading(false)
      })
    return () => {
      alive = false
    }
  }, [])

  async function save(e: FormEvent) {
    e.preventDefault()
    const n = Number(goalMax)
    if (!Number.isFinite(n) || n < 1 || n > 200) {
      setError('最大轮数必须在 1 到 200 之间')
      return
    }
    setSaving(true)
    setError(null)
    try {
      await api.updateSettings({ goal_max_rounds: Math.floor(n) })
      onClose()
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-6">
      <form
        onSubmit={save}
        className="w-full max-w-[460px] overflow-hidden rounded-xl border border-line bg-ink-850 shadow-2xl"
      >
        <div className="flex items-center gap-2 border-b border-line px-4 py-2.5">
          <GearIcon width={14} height={14} className="text-[#8a8a8a]" />
          <h3 className="text-[12px] font-medium text-[#e6e6e6]">设置</h3>
          <button type="button" onClick={onClose} className="icon-btn ml-auto h-7 w-7" aria-label="关闭">
            <XIcon width={13} height={13} />
          </button>
        </div>

        <div className="space-y-4 px-4 py-4">
          <div>
            <div className="mb-1 text-[10.5px] font-medium uppercase tracking-[0.08em] text-[#7a7a7a]">
              Goal
            </div>
            <label className="flex items-center justify-between gap-4 rounded-lg border border-line bg-ink-900 px-3 py-2.5">
              <span className="min-w-0">
                <span className="block text-[12.5px] text-[#d6d6d6]">最大轮数</span>
                <span className="mt-0.5 block text-[10.5px] leading-relaxed text-[#6f6f6f]">
                  /goal 未通过验收时最多重复多少轮；默认 30。
                </span>
              </span>
              <input
                type="number"
                min={1}
                max={200}
                value={goalMax}
                onChange={(e) => setGoalMax(e.target.value)}
                disabled={loading || saving}
                className="w-20 rounded-md border border-line bg-ink-950 px-2 py-1 text-right font-mono text-[13px] text-[#e6e6e6] outline-none focus:border-ink-600 disabled:opacity-50"
              />
            </label>
          </div>
          {error && <p className="text-[11px] text-rose-300">{error}</p>}
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-line px-4 py-2.5">
          {loading && <SpinnerIcon width={12} height={12} className="mr-auto text-[#7a7a7a]" />}
          <button type="button" className="btn-ghost" onClick={onClose}>
            取消
          </button>
          <button type="submit" className="btn-primary" disabled={loading || saving}>
            {saving ? <SpinnerIcon width={12} height={12} /> : '保存'}
          </button>
        </div>
      </form>
    </div>
  )
}
