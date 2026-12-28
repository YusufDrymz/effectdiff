import type { Finding, Result, Row, Severity, Step } from './result'

export interface Request {
  id: string // anchor on the page
  step: Step
  findings: Finding[] // those that count
  accepted: number
  otherStatements: boolean // harmless
}

export interface Change {
  severity: Severity
  findings: Finding[]
  places: Request[]
}

export type Block =
  | { type: 'scenario'; key: string; name: string }
  | { type: 'request'; key: string; request: Request }
  | { type: 'quiet'; key: string; requests: Request[]; folded: boolean }

export type RowBlock = { folded: false; row: Row } | { folded: true; rows: Row[] }

export interface Model {
  requests: Request[]
  changes: Change[]
  different: number
}

// A place in the scenarios, the same from one result to the next.
const at = (f: { scenario: string; step: number }) => `${f.step} ${f.scenario}`

export function build(r: Result): Model {
  const byPlace = Map.groupBy(r.findings, at)
  const accepted = Map.groupBy(r.accepted, at)
  const requests = r.steps.map((step, i): Request => {
    const all = byPlace.get(at(step)) ?? []
    const findings = all.filter((f) => f.severity !== 'info')
    return { id: `r${i + 1}`, step, findings, accepted: accepted.get(at(step))?.length ?? 0, otherStatements: all.length > findings.length }
  })
  const byStep = new Map(requests.map((q) => [at(q.step), q]))
  const byID = new Map(r.findings.map((f) => [f.id, f]))
  const changes = r.groups.map(({ severity, findings: ids }): Change => {
    const findings = ids.flatMap((id) => byID.get(id) ?? [])
    const places = new Set(findings.flatMap((f) => byStep.get(at(f)) ?? []))
    return { severity, findings, places: [...places] }
  })
  return { requests, changes, different: requests.filter((q) => q.findings.length > 0).length }
}

// Up to three things in a row are quicker to read than to unfold.
const fewEnough = 3

export function blocks(requests: Request[], fold: boolean): Block[] {
  const out: Block[] = []
  const several = new Set(requests.map((q) => q.step.scenario)).size > 1
  let scenario: string | undefined
  for (const request of requests) {
    if (several && request.step.scenario !== scenario) {
      scenario = request.step.scenario
      out.push({ type: 'scenario', key: `s-${scenario}`, name: scenario })
    }
    const last = out.at(-1)
    if (request.findings.length > 0) {
      out.push({ type: 'request', key: at(request.step), request })
    } else if (last?.type === 'quiet') {
      last.requests.push(request)
    } else {
      out.push({ type: 'quiet', key: `q-${at(request.step)}`, requests: [request], folded: false })
    }
  }
  for (const b of out) {
    if (b.type === 'quiet') b.folded = fold && b.requests.length > fewEnough
  }
  return out
}

export const isSame = (row: Row) => row.kind === 'same' || row.kind === 'varies'

export function rowBlocks(rows: Row[]): RowBlock[] {
  const out: RowBlock[] = []
  let same: Row[] = []
  const flush = () => {
    if (same.length > fewEnough) out.push({ folded: true, rows: same })
    else out.push(...same.map((row) => ({ folded: false as const, row })))
    same = []
  }
  for (const row of rows) {
    if (isSame(row)) {
      same.push(row)
      continue
    }
    flush()
    out.push({ folded: false, row })
  }
  flush()
  return out
}

export function matches(q: Request, search: string): boolean {
  const text = search.trim().toLowerCase()
  if (!text) return true
  const has = (s?: string) => s?.toLowerCase().includes(text) ?? false
  return (
    has(q.step.request) ||
    has(q.step.scenario) ||
    q.findings.some((f) => has(f.id) || has(f.subject) || has(f.base) || has(f.head)) ||
    q.step.rows.some((r) => has(r.base) || has(r.head))
  )
}
