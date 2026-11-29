import type { Conversation } from '../types'

export interface DirGroup {
  workdir: string
  name: string
  items: Conversation[]
  updated: number
}

const bs = String.fromCharCode(92)

export function baseName(path: string): string {
  let end = path.length
  while (end > 0 && (path[end - 1] === '/' || path[end - 1] === bs)) end--
  const clean = path.slice(0, end)
  const i = Math.max(clean.lastIndexOf('/'), clean.lastIndexOf(bs))
  return i >= 0 ? clean.slice(i + 1) || clean || path : clean || path
}

export function groupByWorkdir(conversations: Conversation[], query: string): DirGroup[] {
  const q = query.trim().toLowerCase()
  const filtered = q
    ? conversations.filter(
        (c) =>
          c.title.toLowerCase().includes(q) ||
          c.workdir.toLowerCase().includes(q) ||
          c.backend.toLowerCase().includes(q),
      )
    : conversations

  const map = new Map<string, Conversation[]>()
  for (const c of filtered) {
    const list = map.get(c.workdir) ?? []
    list.push(c)
    map.set(c.workdir, list)
  }

  return [...map.entries()]
    .map(([workdir, items]) => {
      const sorted = [...items].sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at))
      return {
        workdir,
        name: baseName(workdir),
        items: sorted,
        updated: Date.parse(sorted[0]?.updated_at ?? '') || 0,
      }
    })
    .sort((a, b) => b.updated - a.updated || a.name.localeCompare(b.name))
}
