import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { messages } from './messages'
import { blocks, build, matches, rowBlocks } from './model'
import { phrase } from './phrase'
import type { Finding, Result, Row, Step } from './result'

const finding = (id: string, step: number, more: Partial<Finding> = {}): Finding => ({
  id, step, kind: 'value', severity: 'warning', scenario: 's', request: 'GET /', subject: '$.total', base: '35', head: '10', count: 1, fingerprint: id, ...more,
})
const row = (kind: Row['kind'], sql = 'SELECT 1'): Row => ({ kind, base: sql, head: sql, base_count: 1, head_count: 1 })
const step = (n: number, scenario = 's', rows: Row[] = []): Step => ({ scenario, step: n, request: `GET /${n}`, base: '200', head: '200', rows })
const result = (more: Partial<Result>): Result => ({
  base: 'a', head: 'b', scenarios: 1, requests: 0, findings: [], accepted: [], unused_accepted: [], unstable: [], warnings: [], groups: [], steps: [], ...more,
})

test('a change knows every request it shows in', () => {
  const m = build(result({
    steps: [step(1), step(2), step(3)],
    findings: [finding('F1', 1), finding('F2', 1), finding('F3', 3), finding('F4', 2, { severity: 'info' })],
    groups: [{ severity: 'warning', findings: ['F1', 'F2', 'F3'] }],
  }))
  expect(m.different).toBe(2)
  expect(m.changes[0]!.places.map((p) => p.step.step)).toEqual([1, 3])
  expect(m.requests[1]).toMatchObject({ findings: [], otherStatements: true })
})

test('equal requests fold when there are more than three', () => {
  const m = build(result({ steps: [1, 2, 3, 4, 5, 6, 7, 8].map((n) => step(n)), findings: [finding('F1', 5)] }))
  expect(blocks(m.requests, true).map((b) => (b.type === 'quiet' ? [b.requests.length, b.folded] : b.type))).toEqual([[4, true], 'request', [3, false]])
  expect(blocks(m.requests, false).some((b) => b.type === 'quiet' && b.folded)).toBe(false)
})

test('a fold does not hide where a scenario begins', () => {
  const m = build(result({ steps: [step(1, 'a'), step(1, 'b')] }))
  expect(blocks(m.requests, true).map((b) => b.type)).toEqual(['scenario', 'quiet', 'scenario', 'quiet'])
})

test('statements that differ are never folded', () => {
  const rows = [...Array(4).fill(row('same')), row('values'), row('same'), row('varies')]
  expect(rowBlocks(rows).map((b) => (b.folded ? b.rows.length : b.row.kind))).toEqual([4, 'values', 'same', 'varies'])
})

test('the filter looks at the request, its findings and its statements', () => {
  const [q] = build(result({ steps: [step(1, 's', [row('same', 'SELECT * FROM Audit')])], findings: [finding('F1', 1)] })).requests
  for (const text of ['/1', 'total', 'audit', ' ']) expect(matches(q!, text)).toBe(true)
  expect(matches(q!, 'customers')).toBe(false)
})

test('every kind of finding has a text', () => {
  const source = readFileSync('../internal/finding/finding.go', 'utf8')
  const kinds = [...source.matchAll(/^\s+\w+\s+Kind = "(\w+)"/gm)].map((m) => m[1]!)
  expect(kinds.length).toBeGreaterThan(20)
  expect(kinds.filter((k) => !messages.kinds[k])).toEqual([])
})

test('phrases name the field and keep what matters of the values', () => {
  expect(phrase(finding('F1', 1, { subject: '$.items[].total' }), true)).toMatchObject({ subject: 'total', text: 'changed' })
  expect(phrase(finding('F1', 1, { kind: 'field_type', base: '1', head: '"1"' }))).toMatchObject({ from: '1', to: '"1"' })
  expect(phrase(finding('F1', 1, { kind: 'write_changed', subject: 'orders', base: 'delete from orders', head: 'update orders' }))).toMatchObject({ from: 'DELETE', to: 'UPDATE' })
  expect(phrase(finding('F1', 1, { kind: 'identity', base: 'f817ac7c-7475-4524-9432-d5bb10988603' })).from).toBe('f817ac7c…')
})
