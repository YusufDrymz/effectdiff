import { messages } from './messages'
import type { Finding } from './result'

export interface Phrase {
  subject?: string
  text: string
  from?: string
  to?: string
  detail?: string // a statement or an error
}

const inResponse = ['field_missing', 'field_null', 'field_type', 'field_new', 'value', 'list_length', 'list_order']
const inDatabase = ['identity', 'write_value']

const shortIDs = (s?: string) => s?.replace(/\b([0-9a-f]{8})-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi, '$1…')
const unquoted = (s?: string) => (s && s.length > 2 && s.startsWith('"') && s.endsWith('"') ? s.slice(1, -1) : s)
const verb = (sql?: string) => sql?.match(/^\w+/)?.[0].toUpperCase()

const name = (path?: string) => path?.match(/\w+/g)?.at(-1)

// phrase explains a finding. several stands for a change with many places, which
// is then named after the field alone.
export function phrase(f: Finding, several = false): Phrase {
  const text = messages.kinds[f.kind] ?? f.kind
  const out: Phrase = { text, from: shortIDs(unquoted(f.base)), to: shortIDs(unquoted(f.head)) }
  if (inResponse.includes(f.kind) || inDatabase.includes(f.kind)) {
    out.subject = (several && name(f.subject)) || f.subject
    if (f.subject === '$') out.subject = messages.whole
    if (!several && f.subject !== '$') out.text += ` ${inResponse.includes(f.kind) ? messages.inResponse : messages.inDatabase}`
  }
  switch (f.kind) {
    case 'field_type':
      return { ...out, from: f.base, to: f.head } // the quotes make the difference
    case 'header_missing':
    case 'header_new':
    case 'header':
    case 'write_rows':
      return { ...out, subject: f.subject }
    case 'write_lost':
    case 'write_new':
    case 'write_changed': {
      const [from, to] = [verb(f.base), verb(f.head)]
      return from === to ? { subject: f.subject, text } : { subject: f.subject, text, from, to }
    }
    case 'repeated_query':
      return { text, from: messages.timesLong(f.base ?? '0'), to: messages.timesLong(f.head ?? ''), detail: f.subject }
    case 'query_error':
      return { text, detail: `${f.head ?? ''}: ${f.subject ?? ''}` }
    case 'tests':
      return { text, detail: `${f.request}\n${f.head ?? ''}` }
    case 'queries':
      return { text }
  }
  return out
}

const responseKinds = [...inResponse, 'status', 'succeeds', 'no_answer', 'body', 'header_missing', 'header_new', 'header']

export const isResponse = (f: Finding) => responseKinds.includes(f.kind)
