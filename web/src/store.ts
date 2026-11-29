import { create } from 'zustand'
import { api } from './api/client'
import type { BackendInfo, Conversation, CreateConversationInput } from './types'

interface AppState {
  conversations: Conversation[]
  backends: BackendInfo[]
  platform: string
  defaultBackend: string
  defaultWorkdir: string
  preferredWorkdir: string
  current: Conversation | null
  desiredId: string | null
  loading: boolean
  busy: boolean
  error: string | null

  init: () => Promise<void>
  refreshBackends: () => Promise<void>
  refreshConversations: () => Promise<void>
  refreshCurrent: () => Promise<void>
  open: (id: string) => Promise<void>
  newChat: (workdir?: string) => void
  newChatIn: (workdir: string) => Promise<boolean>
  create: (input: CreateConversationInput) => Promise<boolean>
  send: (text: string) => Promise<boolean>
  abort: () => Promise<boolean>
  switchBackend: (name: string, fallback?: string[]) => Promise<boolean>
  remove: (id: string) => Promise<boolean>
  clearError: () => void
}

function errText(e: unknown): string {
  return e instanceof Error ? e.message : String(e)
}

export const useStore = create<AppState>((set, get) => ({
  conversations: [],
  backends: [],
  platform: '',
  defaultBackend: '',
  defaultWorkdir: '',
  preferredWorkdir: '',
  current: null,
  desiredId: null,
  loading: false,
  busy: false,
  error: null,

  init: async () => {
    await Promise.all([get().refreshBackends(), get().refreshConversations()])
  },

  refreshBackends: async () => {
    try {
      const got = await api.listBackends()
      set({
        backends: got.backends ?? [],
        platform: got.platform ?? '',
        defaultBackend: got.default ?? '',
        defaultWorkdir: got.workdir ?? '',
      })
    } catch {
      // The picker keeps whatever it has; the server stays authoritative.
    }
  },

  refreshConversations: async () => {
    try {
      const list = await api.listConversations()
      set((s) => {
        const next = s.current ? list.find((c) => c.id === s.current?.id) ?? s.current : null
        return { conversations: list, current: next }
      })
    } catch {
      // Polling errors stay quiet; explicit actions surface them.
    }
  },

  refreshCurrent: async () => {
    const id = get().current?.id
    if (!id) return
    try {
      const c = await api.getConversation(id)
      if (get().current?.id === id && get().desiredId === id) set({ current: c })
    } catch {
      // keep the last good view
    }
  },

  open: async (id) => {
    set({ desiredId: id, loading: true, error: null })
    try {
      const c = await api.getConversation(id)
      if (get().desiredId !== id) return
      set({ current: c, loading: false, preferredWorkdir: c.workdir })
    } catch (e) {
      if (get().desiredId === id) set({ loading: false, error: errText(e) })
    }
  },

  newChat: (workdir) =>
    set((s) => ({
      current: null,
      desiredId: null,
      error: null,
      preferredWorkdir: workdir ?? s.current?.workdir ?? s.preferredWorkdir,
    })),
  newChatIn: async (workdir) => {
    const { backends, defaultBackend, conversations } = get()
    const usable = (name: string) => !!backends.find((b) => b.name === name && b.available)
    const last = conversations
      .filter((c) => c.workdir === workdir)
      .sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at))[0]

    let backend = ''
    if (last) backend = last.backend_auto ? 'auto' : last.backend
    if (backend !== 'auto' && !usable(backend)) {
      backend = defaultBackend && (defaultBackend === 'auto' || usable(defaultBackend)) ? defaultBackend : ''
    }
    if (!backend) backend = backends.some((b) => b.available) ? 'auto' : backends[0]?.name ?? ''
    if (!backend) {
      set({ error: '没有可用的执行者' })
      return false
    }
    return get().create({
      workdir,
      backend,
      backend_fallback: last?.backend_auto ? last.backend_fallback : undefined,
    })
  },


  create: async (input) => {
    set({ busy: true, error: null })
    try {
      const c = await api.createConversation(input)
      set({
        current: c,
        desiredId: c.id,
        busy: false,
        preferredWorkdir: c.workdir,
        conversations: [c, ...get().conversations],
      })
      void get().refreshConversations()
      return true
    } catch (e) {
      set({ busy: false, error: errText(e) })
      return false
    }
  },

  send: async (text) => {
    const id = get().current?.id
    if (!id || !text.trim()) return false
    set({ busy: true, error: null })
    try {
      const c = await api.postMessage(id, text.trim())
      if (get().current?.id === id) set({ current: c })
      void get().refreshConversations()
      return true
    } catch (e) {
      set({ error: errText(e) })
      return false
    } finally {
      set({ busy: false })
    }
  },

  abort: async () => {
    const id = get().current?.id
    if (!id) return false
    set({ busy: true, error: null })
    try {
      const c = await api.abort(id)
      if (get().current?.id === id) set({ current: c })
      void get().refreshConversations()
      return true
    } catch (e) {
      set({ error: errText(e) })
      return false
    } finally {
      set({ busy: false })
    }
  },

  switchBackend: async (name, fallback) => {
    const id = get().current?.id
    if (!id || !name) return false
    set({ busy: true, error: null })
    try {
      const c = await api.setBackend(id, name, fallback)
      if (get().current?.id === id) set({ current: c })
      void get().refreshConversations()
      return true
    } catch (e) {
      set({ error: errText(e) })
      return false
    } finally {
      set({ busy: false })
    }
  },

  remove: async (id) => {
    set({ busy: true, error: null })
    try {
      await api.deleteConversation(id)
      set((s) => ({
        conversations: s.conversations.filter((c) => c.id !== id),
        current: s.current?.id === id ? null : s.current,
        desiredId: s.current?.id === id ? null : s.desiredId,
      }))
      return true
    } catch (e) {
      set({ error: errText(e) })
      return false
    } finally {
      set({ busy: false })
    }
  },

  clearError: () => set({ error: null }),
}))
