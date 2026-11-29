import type {
  BackendInfo,
  BrowseResponse,
  Conversation,
  CreateConversationInput,
  DirectoryResponse,
  Settings,
} from '../types'

const TOKEN_KEY = 'divvy.token'

export function initToken(): string {
  const fromURL = new URLSearchParams(window.location.search).get('token')
  if (fromURL) {
    sessionStorage.setItem(TOKEN_KEY, fromURL)
    window.history.replaceState({}, '', window.location.pathname)
    return fromURL
  }
  return sessionStorage.getItem(TOKEN_KEY) ?? ''
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message)
  }
}

const token = typeof window !== 'undefined' ? initToken() : ''

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`/api${path}`, {
    method,
    headers: {
      ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
      Authorization: `Bearer ${token}`,
    },
    body: body !== undefined ? JSON.stringify(body) : undefined,
  })
  const text = await res.text()
  let parsed: unknown = null
  if (text) {
    try {
      parsed = JSON.parse(text)
    } catch {
      parsed = { error: text }
    }
  }
  if (!res.ok) {
    const msg = (parsed as { error?: string } | null)?.error ?? `${res.status} ${res.statusText}`
    throw new ApiError(res.status, msg)
  }
  return parsed as T
}

export const api = {
  health: () => request<{ ok: boolean }>('GET', '/health'),

  listBackends: () =>
    request<{ backends: BackendInfo[]; default: string; workdir: string; platform: string }>(
      'GET',
      '/backends',
    ),

  listConversations: () =>
    request<{ conversations: Conversation[] }>('GET', '/conversations').then((r) => r.conversations),

  getConversation: (id: string) => request<Conversation>('GET', `/conversations/${id}`),

  createConversation: (input: CreateConversationInput) =>
    request<Conversation>('POST', '/conversations', input),

  deleteConversation: (id: string) =>
    request<{ ok: boolean; id: string }>('DELETE', `/conversations/${id}`),

  postMessage: (id: string, text: string) =>
    request<Conversation>('POST', `/conversations/${id}/messages`, { text }),

  setBackend: (id: string, backend: string, fallback?: string[]) =>
    request<Conversation>('POST', `/conversations/${id}/backend`, {
      backend,
      ...(fallback ? { backend_fallback: fallback } : {}),
    }),

  abort: (id: string) => request<Conversation>('POST', `/conversations/${id}/abort`),

  browse: (path?: string) =>
    request<BrowseResponse>('GET', `/browse${path ? `?path=${encodeURIComponent(path)}` : ''}`),

  getSettings: () => request<Settings>('GET', '/settings'),

  updateSettings: (settings: Settings) => request<Settings>('PUT', '/settings', settings),

  ensureDirectory: (path: string) =>
    request<DirectoryResponse>('POST', '/directories', { path }),

  createDirectory: (parent: string, name: string) =>
    request<DirectoryResponse>('POST', '/directories', { parent, name }),
}
