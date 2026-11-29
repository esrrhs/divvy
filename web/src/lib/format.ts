import type { Conversation } from '../types'

export function timeAgo(iso: string, now: number = Date.now()): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return ''
  const seconds = Math.max(0, Math.floor((now - t) / 1000))
  if (seconds < 45) return '刚刚'
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${Math.max(1, minutes)} 分钟前`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours} 小时前`
  const days = Math.floor(hours / 24)
  if (days < 30) return `${days} 天前`
  return new Date(t).toLocaleDateString()
}

export function shortPath(p: string, keep = 2): string {
  const parts = p.split(/[\\/]+/).filter(Boolean)
  if (parts.length <= keep) return p
  return '…/' + parts.slice(-keep).join('/')
}

export function isRunning(c: Conversation | null | undefined): boolean {
  return !!c && (c.backend_active === true || c.run_phase === 'running')
}

export interface OutcomeMeta {
  label: string
  cls: string
}

export function outcomeMeta(outcome?: string): OutcomeMeta {
  switch (outcome) {
    case 'completed':
      return { label: '完成', cls: 'border-emerald-800/60 bg-emerald-950/30 text-emerald-300' }
    case 'failed':
      return { label: '失败', cls: 'border-rose-800/60 bg-rose-950/30 text-rose-300' }
    case 'aborted':
      return { label: '已中止', cls: 'border-amber-800/60 bg-amber-950/30 text-amber-300' }
    default:
      return { label: outcome || '通知', cls: 'border-line bg-ink-800/60 text-slate-300' }
  }
}
