import { describe, expect, it } from 'vitest'
import { isRunning, outcomeMeta, shortPath, timeAgo } from './format'
import type { Conversation } from '../types'

describe('format helpers', () => {
  it('formats relative times', () => {
    const now = Date.parse('2026-01-01T12:00:00Z')
    expect(timeAgo('2026-01-01T11:59:50Z', now)).toBe('刚刚')
    expect(timeAgo('2026-01-01T11:55:00Z', now)).toBe('5 分钟前')
    expect(timeAgo('2026-01-01T09:00:00Z', now)).toBe('3 小时前')
    expect(timeAgo('2025-12-30T12:00:00Z', now)).toBe('2 天前')
  })

  it('shortens paths across separators', () => {
    expect(shortPath('N:\\project\\divvy')).toBe('…/project/divvy')
    expect(shortPath('/home/zx/work')).toBe('…/zx/work')
    expect(shortPath('/repo')).toBe('/repo')
  })

  it('detects a running conversation', () => {
    const base = { run_phase: '', backend_active: false } as Conversation
    expect(isRunning(base)).toBe(false)
    expect(isRunning({ ...base, run_phase: 'running' })).toBe(true)
    expect(isRunning({ ...base, backend_active: true })).toBe(true)
    expect(isRunning(null)).toBe(false)
  })

  it('maps outcomes to labels', () => {
    expect(outcomeMeta('completed').label).toBe('完成')
    expect(outcomeMeta('failed').label).toBe('失败')
    expect(outcomeMeta('aborted').label).toBe('已中止')
    expect(outcomeMeta('').label).toBe('通知')
  })
})
