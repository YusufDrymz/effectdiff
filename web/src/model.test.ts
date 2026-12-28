import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { choose, languages, m, setLanguage } from './i18n'
import { pseudo } from './messages/pseudo'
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

const all = Object.entries({ ...languages, 'en-XA': pseudo })
const placeholders = (s: string) => s.match(/\{[^}]*\}/g) ?? []

test('every kind of finding has a text in every language', () => {
  const source = readFileSync('../internal/finding/finding.go', 'utf8')
  const kinds = [...source.matchAll(/^\s+\w+\s+Kind = "(\w+)"/gm)].map((match) => match[1]!)
  expect(kinds.length).toBeGreaterThan(20)
  for (const [language, texts] of all) {
    expect(kinds.filter((k) => !(texts.kinds as Record<string, string>)[k]), language).toEqual([])
  }
})

test('every language uses the placeholders English uses', () => {
  for (const [language, texts] of all) {
    for (const group of ['kinds', 'placed'] as const) {
      for (const [kind, text] of Object.entries(languages.en[group])) {
        expect(placeholders((texts[group] as Record<string, string>)[kind]!), `${language} ${group} ${kind}`).toEqual(placeholders(text))
      }
    }
  }
})

test('every language puts what it is given into its sentences', () => {
  for (const [language, t] of all) {
    for (const said of [t.request(7), t.more(7), t.accepted(7), t.sameRequests(7), t.sameStatements(7), t.unstableTitle(7), t.titleSame(7), t.times(7), t.timesLong(7)]) {
      expect(said, language).toContain('7')
    }
    for (const n of ['7', '9', '4']) expect(t.title(7, 9, 4), language).toContain(n)
    expect(t.title(0, 9, 4), language).toContain('9')
    expect(t.nothingFound('audit'), language).toContain(language === 'en-XA' ? 'ðîţ' : 'audit')
    expect(t.quietNote('x', '200'), language).toContain('200')
  }
})

test('plurals and numbers follow the language', () => {
  const { en, tr, de, ja } = languages
  expect([1, 2].map(en.sameStatements)).toEqual(['1 statement is the same', '2 statements are the same'])
  expect(en.title(1, 1, 1)).toBe('1 of 1 request behaves differently, in 1 way')
  expect([1, 2].map(tr.sameStatements)).toEqual(['1 sorgu aynı', '2 sorgu aynı'])
  expect([1, 2].map(tr.titleSame)).toEqual(['İstek aynı davranıyor', '2 isteğin hepsi aynı davranıyor'])
  expect([1, 2].map(de.accepted)).toEqual(['1 akzeptierter Unterschied', '2 akzeptierte Unterschiede'])
  expect([1, 2].map(ja.sameStatements)).toEqual(['同じ SQL 文 1 件', '同じ SQL 文 2 件'])
  expect(de.more(1234)).toBe('1.234 weitere')
})

test('the language of the page is the first that is known', () => {
  const browser = ['fr-FR', 'pt-PT', 'ja']
  expect(choose({ browser })).toBe('pt-BR')
  expect(choose({ stored: 'de', browser })).toBe('de')
  expect(choose({ result: 'tr', stored: 'de' })).toBe('de')
  expect(choose({ result: 'tr', browser })).toBe('tr')
  expect(choose({ query: 'en-XA', result: 'tr' })).toBe('en-XA')
  expect(choose({ query: 'xx', stored: 'zh-CN' })).toBe('zh-CN')
  expect(choose({ browser: ['en-GB'] })).toBe('en')
  expect(choose({})).toBe('en')
})

test('phrases name the field and keep what matters of the values', () => {
  const said = (p: { parts: { text: string }[] }) => p.parts.map((part) => part.text).join('')
  const total = phrase(finding('F1', 1, { subject: '$.items[].total' }), true)
  expect(total.parts).toEqual([{ text: 'total', subject: true }, { text: ' changed' }])
  expect(said(phrase(finding('F1', 1)))).toBe('$.total changed in the response')
  expect(said(phrase(finding('F1', 1, { subject: '$' })))).toBe('The response changed')
  setLanguage('ja')
  expect(said(phrase(finding('F1', 1)))).toBe('レスポンスの $.total が変わりました')
  expect(m.kinds.value).toContain('{subject}')
  setLanguage('en')
  expect(phrase(finding('F1', 1, { kind: 'field_type', base: '1', head: '"1"' }))).toMatchObject({ from: '1', to: '"1"' })
  expect(phrase(finding('F1', 1, { kind: 'write_changed', subject: 'orders', base: 'delete from orders', head: 'update orders' }))).toMatchObject({ from: 'DELETE', to: 'UPDATE' })
  expect(phrase(finding('F1', 1, { kind: 'identity', base: 'f817ac7c-7475-4524-9432-d5bb10988603' })).from).toBe('f817ac7c…')
})
