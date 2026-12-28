import { reactive } from 'vue'
import type { Result } from './result'

declare global {
  interface Window {
    // Set by "effectdiff ui". The report as a file has no server behind it.
    effectdiff?: { version: number }
  }
}

export const live = typeof window === 'undefined' ? undefined : window.effectdiff

export interface Connection {
  running: boolean
  log: string[]
  error: string
  lost: boolean // the server does not answer
}

export function connect(show: (result: Result | null) => void): Connection {
  const connection = reactive<Connection>({ running: false, log: [], error: '', lost: false })
  let shown = live!.version
  let wanted = shown
  async function load() {
    const version = wanted
    const response = await fetch('api/result')
    if (!response.ok || version !== wanted) return
    show((await response.json()) as Result | null)
    shown = version
  }
  const events = new EventSource('api/events')
  events.onopen = () => (connection.lost = false)
  events.onerror = () => (connection.lost = true)
  events.onmessage = (e: MessageEvent<string>) => {
    const { version, ...state } = JSON.parse(e.data) as Omit<Connection, 'lost'> & { version: number }
    Object.assign(connection, state)
    wanted = version
    if (version !== shown) void load()
  }
  return connection
}

// post returns what went wrong, or nothing.
export async function post(path: string, body: unknown): Promise<string | undefined> {
  try {
    const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
    if (!response.ok) return (await response.text()).trim() || response.statusText
  } catch (e) {
    return String(e)
  }
}
