import { describe, expect, it } from 'vitest'
import type { Conversation } from '../types'
import { baseName, groupByWorkdir } from './group'

const bs = String.fromCharCode(92)
const win = (...parts: string[]) => parts.join(bs)

function conv(id: string, workdir: string, updated: string, title = id): Conversation {
  return {
    id,
    title,
    workdir,
    created_at: updated,
    updated_at: updated,
    messages: [],
    work_log: [],
    backend: 'auto',
  }
}

describe('directory grouping', () => {
  it('groups by workdir and orders by latest activity', () => {
    const alpha = win('C:', 'work', 'alpha')
    const beta = win('C:', 'work', 'beta')
    const groups = groupByWorkdir(
      [
        conv('a1', alpha, '2026-01-01T00:00:00Z'),
        conv('b1', beta, '2026-01-03T00:00:00Z'),
        conv('a2', alpha, '2026-01-02T00:00:00Z'),
      ],
      '',
    )
    expect(groups.map((g) => g.name)).toEqual(['beta', 'alpha'])
    expect(groups[1].items.map((c) => c.id)).toEqual(['a2', 'a1'])
  })

  it('filters by directory path or chat title', () => {
    const alpha = win('C:', 'work', 'alpha')
    const beta = win('C:', 'work', 'beta')
    const all = [
      conv('a1', alpha, '2026-01-01T00:00:00Z', 'fix login'),
      conv('b1', beta, '2026-01-02T00:00:00Z', 'add tests'),
    ]
    expect(groupByWorkdir(all, 'alpha').map((g) => g.workdir)).toEqual([alpha])
    expect(groupByWorkdir(all, 'tests').map((g) => g.workdir)).toEqual([beta])
    expect(groupByWorkdir(all, 'nothing')).toEqual([])
  })

  it('handles windows and posix basenames', () => {
    expect(baseName(win('C:', 'work', 'alpha') + bs)).toBe('alpha')
    expect(baseName('/home/me/project')).toBe('project')
  })
})
