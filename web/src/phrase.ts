import { m } from './i18n'
import type { Finding } from './result'

export interface Part {
  text: string
  subject?: boolean // set in bold
}

export interface Phrase {
  parts: Part[] // the sentence, in the order of its language
  from?: string
  to?: string
  detail?: string // a statement or an error
}

const inResponse = ['field_missing', 'field_null', 'field_type', 'field_new', 'value', 'list_length', 'list_order']
const inDatabase = ['identity', 'write_value']
const inCall = (f: Finding) => f.kind === 'call_value' || (f.kind === 'identity' && (f.subject ?? '').includes(' '))

const shortIDs = (s?: string) => s?.replace(/\b([0-9a-f]{8})-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi, '$1…')
const unquoted = (s?: string) => (s && s.length > 2 && s.startsWith('"') && s.endsWith('"') ? s.slice(1, -1) : s)
const verb = (sql?: string) => sql?.match(/^\w+/)?.[0].toUpperCase()

const name = (path?: string) => path?.match(/\w+/g)?.at(-1)

// The sentence of a template, with the subject in the place the language wants it.
function fill(template: string, subject = ''): Part[] {
  return template
    .split(/(\{subject\})/)
    .map((text) => (text === '{subject}' ? { text: subject, subject: true } : { text }))
    .filter((part) => part.text)
}

// phrase explains a finding. several stands for a change with many places, which
// is then named after the field alone.
export function phrase(f: Finding, several = false): Phrase {
  const kinds: Record<string, string> = m.kinds
  const placed: Record<string, string> = m.placed
  let template = kinds[f.kind] ?? f.kind
  let subject = f.subject
  if (inCall(f)) {
    if (several) subject = name(f.subject) ?? subject
    // The status of a call is what came back, not what was sent.
    else if (f.kind === 'call_value' && !f.subject?.endsWith(' status')) template = placed[f.kind] ?? template
  } else if (inResponse.includes(f.kind) || inDatabase.includes(f.kind)) {
    subject = (several && name(f.subject)) || f.subject
    if (f.subject === '$') subject = m.whole
    else if (!several) template = placed[f.kind] ?? template
  }
  const parts = fill(template, subject)
  const out: Phrase = { parts, from: shortIDs(unquoted(f.base)), to: shortIDs(unquoted(f.head)) }
  switch (f.kind) {
    case 'field_type':
      return { ...out, from: f.base, to: f.head } // the quotes make the difference
    case 'write_lost':
    case 'write_new':
    case 'write_changed': {
      const [from, to] = [verb(f.base), verb(f.head)]
      return from === to ? { parts } : { parts, from, to }
    }
    case 'repeated_query':
      return { parts, from: m.timesLong(Number(f.base ?? 0)), to: m.timesLong(Number(f.head ?? 0)), detail: f.subject }
    case 'call_count':
      return { parts, from: m.timesLong(Number(f.base ?? 0)), to: m.timesLong(Number(f.head ?? 0)) }
    case 'query_error':
      return { parts, detail: `${f.head ?? ''}: ${f.subject ?? ''}` }
    case 'tests':
      return { parts, detail: `${f.request}\n${f.head ?? ''}` }
    case 'queries':
      return { parts }
  }
  return out
}

const responseKinds = [...inResponse, 'status', 'succeeds', 'no_answer', 'stops', 'body', 'header_missing', 'header_new', 'header']

export const isResponse = (f: Finding) => responseKinds.includes(f.kind)
