import type { ComponentType } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import { authenticate, errorText, type ApiError } from './api'
import { ElevateSheet } from './components/Elevate'
import { LockScreen, SetupScreen } from './components/Lock'
import { Button, Card, Row, Spinner, Toasts } from './components/ui'
import { setLang, t, useLang } from './i18n'
import { ClaudePage } from './pages/Claude'
import { Dashboard } from './pages/Dashboard'
import { MediaPage, OmarchyPage, WindowsPage } from './pages/Desktop'
import { FilesPage } from './pages/Files'
import { HealthPage } from './pages/Health'
import { HistoryPage } from './pages/History'
import { MacrosPage } from './pages/Macros'
import { ScreenPage } from './pages/Screen'
import { SecurityPage } from './pages/Security'
import { AboutRows, LogPage, SettingsPage } from './pages/Settings'
import { ExecPage, NotifyPage, PowerPage, ProcessesPage } from './pages/System'
import { TasksPage } from './pages/Tasks'
import { TerminalPage } from './pages/Terminal'
import { meStore, netStore, useStore } from './state'
import { haptic, setBack } from './telegram'

export type Tab = 'home' | 'screen' | 'terminal' | 'claude' | 'files' | 'more'
export type SubPage = 'tasks' | 'history' | 'health' | 'power' | 'processes' | 'exec' | 'media' | 'windows' | 'omarchy' | 'macros' | 'notify' | 'log' | 'security' | 'settings'

export interface Nav {
  tab(t: Tab): void
  push(p: SubPage): void
  back(): void
}

const SUB: Record<SubPage, { icon: string; component: ComponentType<{ nav: Nav }> }> = {
  tasks: { icon: '⏱', component: TasksPage },
  history: { icon: '📈', component: HistoryPage },
  health: { icon: '🩺', component: HealthPage },
  power: { icon: '⚡', component: PowerPage },
  processes: { icon: '📊', component: ProcessesPage },
  exec: { icon: '⌨️', component: ExecPage },
  media: { icon: '🎵', component: MediaPage },
  windows: { icon: '🪟', component: WindowsPage },
  omarchy: { icon: '🎨', component: OmarchyPage },
  macros: { icon: '⚙️', component: MacrosPage },
  notify: { icon: '💬', component: NotifyPage },
  log: { icon: '📜', component: LogPage },
  security: { icon: '🔐', component: SecurityPage },
  settings: { icon: '🛠', component: SettingsPage },
}

const TABS: { id: Tab; icon: string }[] = [
  { id: 'home', icon: '🏠' },
  { id: 'screen', icon: '🖼' },
  { id: 'terminal', icon: '🖥' },
  { id: 'claude', icon: '🤖' },
  { id: 'files', icon: '📁' },
  { id: 'more', icon: '☰' },
]

function More({ nav }: { nav: Nav }) {
  const groups: SubPage[][] = [
    ['tasks', 'power', 'exec', 'macros', 'processes', 'history'],
    ['media', 'windows', 'omarchy', 'notify'],
    ['health', 'security', 'log', 'settings'],
  ]
  return (
    <div class="page">
      {groups.map(g => (
        <Card pad={false}>
          {g.map(p => <Row icon={SUB[p].icon} title={t('page.' + p)} hint={t('page.' + p + '_hint')} onClick={() => nav.push(p)} />)}
        </Card>
      ))}
      <Card pad={false}><AboutRows /></Card>
    </div>
  )
}

/** The tab a chat message's button asks for (?tab=…), or the last one. */
function firstTab(): Tab {
  return TABS.find(x => x.id === asked)?.id ?? TABS.find(x => x.id === sessionStorage.getItem('omaremote.tab'))?.id ?? 'home'
}
const asked = new URLSearchParams(location.search).get('tab') ?? ''

export function App() {
  useLang()
  const me = useStore(meStore)
  const online = useStore(netStore)
  const [tab, setTab] = useState<Tab>(firstTab)
  const [stack, setStack] = useState<SubPage[]>(asked in SUB ? [asked as SubPage] : [])
  const [authError, setAuthError] = useState<ApiError | Error | null>(null)
  // The panel is only built after the first unlock; a later lock (a new
  // session after a restart) covers it so open pages keep their state.
  const [everUnlocked, setEverUnlocked] = useState(false)
  useEffect(() => {
    if (me?.unlocked) setEverUnlocked(true)
  }, [me?.unlocked])
  // Terminal and screen pages stay mounted once opened so sessions survive tab switches.
  const [mounted, setMounted] = useState<Set<Tab>>(() => new Set([tab]))

  const nav: Nav = {
    tab(next) {
      haptic.tap()
      setStack([])
      setTab(next)
      setMounted(m => (m.has(next) ? m : new Set([...m, next])))
      sessionStorage.setItem('omaremote.tab', next)
      window.scrollTo(0, 0)
    },
    push(p) {
      setStack(s => [...s, p])
      window.scrollTo(0, 0)
    },
    back() {
      setStack(s => s.slice(0, -1))
    },
  }

  const login = async () => {
    setAuthError(null)
    try {
      const m = await authenticate()
      setLang(m.language)
    } catch (e) {
      setAuthError(e as Error)
    }
  }

  useEffect(() => {
    void login()
  }, [])

  useEffect(() => {
    setBack(stack.length > 0 ? () => setStack(s => s.slice(0, -1)) : null)
  }, [stack.length])

  if (authError) {
    return (
      <div class="center-screen">
        <div class="auth-error">
          <div class="big-icon">🔒</div>
          <h2>{t('auth.failed')}</h2>
          <p class="muted">{errorText(authError) || t('auth.open_in_tg')}</p>
          <Button kind="primary" onClick={login}>{t('retry')}</Button>
        </div>
      </div>
    )
  }
  if (!me) return <div class="center-screen"><Spinner label={t('auth.connecting')} /></div>

  const gate = me.setup_required ? <SetupScreen /> : !me.unlocked ? <LockScreen /> : null
  if (gate && !everUnlocked) {
    return (
      <>
        {gate}
        <Toasts />
      </>
    )
  }

  const top = stack[stack.length - 1]
  const Sub = top ? SUB[top].component : null

  return (
    <div class="app">
      <header class="topbar">
        {top ? (
          <button type="button" class="back" onClick={nav.back}>‹ {t('back')}</button>
        ) : (
          <span class="brand"><span class={`dot ${online ? 'ok' : 'bad'}`} /> Omaremote</span>
        )}
        <span class="topbar-title">{top ? `${SUB[top].icon} ${t('page.' + top)}` : t('tab.' + tab)}</span>
        <span class={`lock-state ${me.elevated ? 'open' : ''}`} title={me.elevated ? t('sec.unlocked') : t('sec.locked')}>
          {me.second_factor ? (me.elevated ? '🔓' : '🔒') : ''}
        </span>
      </header>
      {!online && <div class="offline" role="status"><span class="spinner" /> {t('net.down')}</div>}
      <main class="content">
        {Sub && <Sub nav={nav} />}
        <div hidden={!!Sub || tab !== 'home'}>{mounted.has('home') && tab === 'home' && !Sub && <Dashboard nav={nav} />}</div>
        <div hidden={!!Sub || tab !== 'screen'}>{tab === 'screen' && !Sub && <ScreenPage />}</div>
        <div hidden={!!Sub || tab !== 'terminal'} class="tab-terminal">{mounted.has('terminal') && <TerminalPage />}</div>
        <div hidden={!!Sub || tab !== 'claude'} class="tab-terminal">{mounted.has('claude') && <ClaudePage nav={nav} />}</div>
        <div hidden={!!Sub || tab !== 'files'}>{mounted.has('files') && <FilesPage />}</div>
        <div hidden={!!Sub || tab !== 'more'}>{tab === 'more' && !Sub && <More nav={nav} />}</div>
      </main>
      <nav class="tabbar">
        {TABS.map(x => (
          <button type="button" class={`tabbtn ${tab === x.id && !top ? 'active' : ''}`} onClick={() => nav.tab(x.id)}>
            <span class="tabicon">{x.icon}</span>
            <span class="tablabel">{t('tab.' + x.id)}</span>
          </button>
        ))}
      </nav>
      <ElevateSheet />
      {gate && <div class="lock-overlay">{gate}</div>}
      <Toasts />
    </div>
  )
}
