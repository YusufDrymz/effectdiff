// The result as the Go side writes it, see report in cmd/effectdiff.
export type Severity = 'breaking' | 'warning' | 'info'

export interface Finding {
  id: string
  kind: string
  severity: Severity
  scenario: string
  step: number
  request: string
  subject?: string
  base?: string
  head?: string
  count: number
  fingerprint: string
}

export interface Row {
  kind: 'same' | 'values' | 'count' | 'changed' | 'base' | 'head' | 'varies'
  base?: string
  head?: string
  base_count: number
  head_count: number
  base_note?: string
  head_note?: string
  late?: boolean
  call?: boolean
  stored?: boolean
  findings?: string[]
}

export interface Step {
  scenario: string
  step: number
  request: string
  base: string
  head: string
  rows: Row[]
}

export interface Accepted {
  fingerprint: string
  request: string
  change: string
  reason: string
}

export interface Result {
  base: string
  head: string
  lang?: string // the language the run was asked to report in
  scenarios: number
  requests: number
  findings: Finding[]
  accepted: Finding[]
  unused_accepted: Accepted[]
  unstable: Finding[]
  warnings: string[]
  groups: { severity: Severity; findings: string[] }[]
  steps: Step[]
}
