// API shapes of the lean divvy proxy server.

export interface BackendInfo {
  name: string
  kind: string
  available: boolean
  /** A configured launch executable exists on this machine. */
  launchable: boolean
  reason?: string
  process_names?: string[]
  window_title?: string
}

export interface BackendSwitch {
  from: string
  to: string
  reason?: string
  at: string
}

export type MessageKind =
  | 'user'
  | 'run_started'
  | 'run_finished'
  | 'notice'
  | 'model_reply'

export interface ConvMessage {
  id: string
  role: 'user' | 'system' | 'assistant'
  kind: MessageKind | string
  text: string
  /** Optional rich HTML (markdown, tables, captured diagrams); sanitized at render. */
  html?: string
  outcome?: string
  created_at: string
}

export interface Settings {
  goal_max_rounds: number
}

export interface GoalState {
  active: boolean
  objective: string
  round: number
  max_rounds: number
  status: 'running' | 'passed' | 'failed' | 'stopped' | string
  last_reason?: string
  started_at: string
  updated_at: string
}

export interface Conversation {
  id: string
  title: string
  workdir: string
  created_at: string
  updated_at: string
  messages: ConvMessage[]
  work_log: string[]
  backend: string
  /** divvy picked this agent and will fail over automatically. */
  backend_auto?: boolean
  backend_fallback?: string[]
  backend_switches?: BackendSwitch[]
  needs_handoff?: boolean
  goal?: GoalState

  // Live view fields (present while a turn is running).
  context_note?: string
  run_phase?: 'running' | string
  backend_active?: boolean
  backend_stage?: string
  live_assistant?: string
}

export interface FsEntry {
  name: string
  path: string
  type: string
  size?: number
  mode?: number
  escaped?: boolean
}

export interface BrowseResponse {
  path: string
  parent: string
  entries: FsEntry[]
  truncated: boolean
}

export interface DirectoryResponse {
  path: string
  created: boolean
}

export interface CreateConversationInput {
  workdir: string
  backend: string
  backend_fallback?: string[]
  title?: string
}
