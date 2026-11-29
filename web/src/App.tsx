import { useEffect, useState } from 'react'
import { Sidebar } from './components/Sidebar'
import { NewChatForm } from './components/NewChatForm'
import { SettingsDialog } from './components/SettingsDialog'
import { ChatView } from './components/ChatView'
import { BrandMark } from './components/Brand'
import { useStore } from './store'
import { isRunning } from './lib/format'
import { BotIcon, GearIcon, PanelLeftIcon, PlusIcon, SpinnerIcon, XIcon } from './components/icons'

export default function App() {
  const current = useStore((s) => s.current)
  const backends = useStore((s) => s.backends)
  const error = useStore((s) => s.error)
  const clearError = useStore((s) => s.clearError)
  const init = useStore((s) => s.init)
  const newChat = useStore((s) => s.newChat)
  const refreshConversations = useStore((s) => s.refreshConversations)
  const refreshBackends = useStore((s) => s.refreshBackends)

  const [sidebarOpen, setSidebarOpen] = useState(true)
  const [agentsOpen, setAgentsOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)

  useEffect(() => {
    void init()
  }, [init])

  useEffect(() => {
    const t = setInterval(() => void refreshConversations(), 4000)
    return () => clearInterval(t)
  }, [refreshConversations])

  useEffect(() => {
    const t = setInterval(() => void refreshBackends(), 20000)
    return () => clearInterval(t)
  }, [refreshBackends])

  const ready = backends.filter((b) => b.available).length
  const running = isRunning(current)
  const title = current ? current.title : 'New Chat'

  return (
    <div className="flex h-full flex-col bg-ink-900">
      <div className="flex min-h-0 flex-1">
        <nav className="relative flex w-12 shrink-0 flex-col items-center border-r border-line bg-ink-900 py-2">
          <button
            type="button"
            className="flex h-9 w-9 items-center justify-center rounded-lg transition hover:bg-ink-800"
            onClick={() => newChat()}
            title="divvy — 新对话"
          >
            <BrandMark size={22} />
          </button>
          <div className="mt-3 flex flex-col items-center gap-0.5">
            <button type="button" className="icon-btn" onClick={() => newChat()} title="新对话">
              <PlusIcon width={15} height={15} />
            </button>
            <button
              type="button"
              className={`icon-btn ${sidebarOpen ? 'text-[#e6e6e6]' : ''}`}
              onClick={() => setSidebarOpen((v) => !v)}
              title={sidebarOpen ? '隐藏对话列表' : '显示对话列表'}
            >
              <PanelLeftIcon width={15} height={15} />
            </button>
          </div>
          <div className="mt-auto flex flex-col items-center gap-0.5 pb-1">
            <button type="button" className="icon-btn h-8 w-8" onClick={() => setSettingsOpen(true)} title="设置">
              <GearIcon width={15} height={15} />
            </button>
            <button
              type="button"
              className="flex h-8 w-8 items-center justify-center rounded-md transition hover:bg-ink-800"
              onClick={() => setAgentsOpen((v) => !v)}
              title={`${ready}/${backends.length} agents ready`}
            >
              <span
                className={`h-2 w-2 rounded-full ${ready > 0 ? 'bg-emerald-400/90' : 'bg-ink-500'}`}
              />
            </button>
          </div>
          {agentsOpen && (
            <>
              <div className="fixed inset-0 z-40" onClick={() => setAgentsOpen(false)} />
              <div className="absolute bottom-2 left-[46px] z-50 w-60 rounded-lg border border-line bg-ink-850 p-1.5 shadow-2xl">
                <div className="px-2 py-1 text-[10px] font-medium uppercase tracking-[0.08em] text-[#6f6f6f]">
                  Agents
                </div>
                {backends.map((b) => (
                  <div key={b.name} className="flex items-center gap-2 rounded-md px-2 py-1.5 text-[11.5px]">
                    <span
                      className={`h-1.5 w-1.5 rounded-full ${b.available ? 'bg-emerald-400/90' : 'bg-ink-500'}`}
                    />
                    <span className="text-[#d0d0d0]">{b.name}</span>
                    <span className="ml-auto text-[10px] text-[#6f6f6f]">
                      {!b.available ? 'unavailable' : b.launchable ? 'auto-start' : 'manual'}
                    </span>
                  </div>
                ))}
                {backends.length === 0 && (
                  <p className="px-2 py-2 text-[11px] text-[#7a7a7a]">没有注册执行者</p>
                )}
              </div>
            </>
          )}
        </nav>

        {sidebarOpen && <Sidebar />}

        <main className="flex min-w-0 flex-1 flex-col bg-ink-900">
          <header className="flex h-11 shrink-0 items-center gap-2 border-b border-line bg-ink-850/70 px-4">
            <span className="truncate text-[12.5px] font-medium text-[#e6e6e6]">{title}</span>
            {current && (
              <>
                <span className="truncate font-mono text-[10.5px] text-[#6f6f6f]" title={current.workdir}>
                  {current.workdir}
                </span>
                <span
                  className="shrink-0 rounded border border-line px-1.5 py-px font-mono text-[10px] text-[#9a9a9a]"
                  title={current.backend_auto ? '自动选择执行者：不可用或额度用尽时自动换下一个' : undefined}
                >
                  {current.backend_auto ? `auto · ${current.backend}` : current.backend}
                </span>
                {current.backend_auto && (
                  <span
                    className="shrink-0 rounded border border-line/70 px-1.5 py-px font-mono text-[10px] text-[#6f6f6f]"
                    title="模型不固定，由当前 Agent 自己的 Auto/默认模型设置决定"
                  >
                    model auto
                  </span>
                )}
              </>
            )}
            <span className="ml-auto flex shrink-0 items-center gap-1.5 text-[10.5px] text-[#7a7a7a]">
              {running ? (
                <>
                  <SpinnerIcon width={11} height={11} className="text-[#b0b0b0]" />
                  <span className="max-w-[220px] truncate">{current?.backend_stage || `${current?.backend} 正在工作`}</span>
                </>
              ) : (
                <>
                  <span className="h-1.5 w-1.5 rounded-full bg-[#575757]" />
                  Ready
                </>
              )}
            </span>
          </header>
          {current ? <ChatView /> : <NewChatForm />}
        </main>
      </div>

      {settingsOpen && <SettingsDialog onClose={() => setSettingsOpen(false)} />}

      {error && (
        <div className="fixed bottom-4 right-4 z-50 flex max-w-[420px] items-start gap-2 rounded-lg border border-[#3a3a3a] bg-ink-800 px-3 py-2 text-[12px] text-[#e6e6e6] shadow-2xl">
          <BotIcon width={14} height={14} className="mt-px shrink-0 text-[#9a9a9a]" />
          <span className="min-w-0 break-words">{error}</span>
          <button type="button" className="shrink-0 text-[#8a8a8a] hover:text-white" onClick={clearError} aria-label="关闭">
            <XIcon width={12} height={12} />
          </button>
        </div>
      )}
    </div>
  )
}
