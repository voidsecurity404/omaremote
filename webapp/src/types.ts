export interface Pending { action: string; at: string }

export interface SystemInfo {
  hostname: string
  kernel: string
  os: string
  uptime: number
  load: [number, number, number]
  cpu: { model: string; cores: number; percent: number; per_core: number[] | null; freq_mhz: number }
  memory: { total: number; used: number; available: number; percent: number; swap_total: number; swap_used: number }
  disks: { mount: string; device: string; fstype: string; total: number; used: number; free: number; percent: number }[] | null
  network: { rx_rate: number; tx_rate: number; rx_total: number; tx_total: number; interfaces: { name: string; addrs: string[] }[] | null }
  temps: { label: string; celsius: number }[] | null
  battery?: { percent: number; status: string; power_w: number; plugged: boolean; time_left?: string }
  gpu?: { name: string; percent: number; celsius?: number }[]
  volume: { available: boolean; percent: number; muted: boolean }
  brightness: { available: boolean; percent: number; device?: string }
  active_window?: { class: string; title: string; address: string }
  pending_power: Pending | null
  disk_encrypted: boolean
  can_hibernate: boolean
}

export interface Status {
  version: string
  enabled: boolean
  bot_state: string
  bot_username: string
  tunnel_state: string
  sessions: number
  terminals: number
  viewers: number
  live_screens: number
  jobs: number
  pending_power: Pending | null
  pin_set: boolean
  biometric_set: boolean
  disk_encrypted: boolean
  warnings: string[]
}

export interface Proc { pid: number; ppid: number; name: string; user: string; state: string; cpu: number; rss: number; mem: number; command: string; own: boolean }

export interface Monitor { name: string; description: string; width: number; height: number; focused: boolean; scale: number }

export interface FileEntry { name: string; path: string; size: number; mode: string; mod_time: string; is_dir: boolean; symlink: boolean; hidden: boolean; mime?: string }
export interface Listing { path: string; parent?: string; entries: FileEntry[]; total: number; hidden?: boolean }

export interface ExecResult { output: string; exit_code: number; duration: number; timed_out: boolean; cancelled: boolean; truncated: boolean; error?: string }

export interface TermInfo { id: string; title: string; kind: string; created: string; clients: number; exited: boolean; exit_code: number; cols: number; rows: number }

/** The Claude Code session the daemon keeps running; id is its terminal. */
/** A file Claude edited, compared with what it was. */
export interface Change { id: string; path: string; time: string; kind: 'new' | 'edited' | 'deleted'; added: number; removed: number; too_big: boolean; undone: boolean; diff?: string; cut?: boolean }

export interface ClaudeState { enabled: boolean; id: string; dir: string; error: string }

export interface Macro { id: string; name: string; icon?: string; command: string; confirm?: boolean }

export interface AuditEntry { time: string; source: string; action: string; detail?: string; ok: boolean }

export interface Player { bus: string; name: string; status: string; title: string; artist: string; album: string; can_next: boolean; can_prev: boolean }
export interface MediaState { volume: SystemInfo['volume']; brightness: SystemInfo['brightness']; players: Player[] }

export interface Client { address: string; class: string; title: string; workspace: { id: number; name: string }; floating: boolean; pid: number }
export interface Workspace { id: number; name: string; monitor: string; windows: number }
export interface WindowsState { clients: Client[]; workspaces: Workspace[]; monitors: Monitor[]; active: string }

export interface OmarchyState { available: boolean; theme: string; themes: string[] | null; nightlight: boolean; stay_awake: boolean; silenced: boolean; power_profile: string; power_profiles: string[] | null }

export interface Settings {
  /** ru or en */
  language: string
  alerts: { online: boolean; power: boolean; battery: boolean; battery_threshold: number; temperature: boolean; temperature_threshold: number; disk: boolean; disk_threshold: number; unauthorized: boolean; forward_notifications: boolean }
  privacy: { notify_local_sessions: boolean; notify_local_capture: boolean }
  shell_timeout: number
  chat_shell: boolean
  chat_controls: boolean
  upload_dir: string
  record_seconds: number
  show_hidden: boolean
  elevation_minutes: number
  claude_enabled: boolean
  claude_dir: string
  claude_notify: boolean
}

export interface SessionInfo { id: string; created: string; last_seen: string; elevated: boolean; agent: string; ip: string; current: boolean }

export interface InputCaps { keyboard: boolean; pointer: boolean; click: boolean; hint?: string }

export interface TaskRun { id: string; name: string; kind: 'shell' | 'claude' | 'process'; command: string; state: 'running' | 'done' | 'failed' | 'stopped' | 'lost'; exit_code: number; started: string; ended?: string; notify: boolean; output?: string }
export interface Plan { id: string; name: string; kind: 'shell' | 'claude' | 'power'; command: string; time: string; date?: string; days: number[]; enabled: boolean; next?: string; last?: string }
/** now is the computer's own clock. */
export interface TaskList { plans: Plan[]; runs: TaskRun[]; now: string }

export interface HistoryPoint { t: number; cpu: number; mem: number; temp?: number; bat?: number; rx: number; tx: number }

export interface Check { id: string; level: 'ok' | 'warn' | 'err'; detail: string }
export interface UpdateState { current: string; latest: string; available: boolean; possible: boolean; state: '' | 'downloading' | 'installing'; error: string; check_error: string }
export interface ClaudeDir { path: string; recent: boolean }
