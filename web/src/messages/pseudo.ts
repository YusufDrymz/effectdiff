import { en, type Messages } from './en'

// en-XA shows where a longer language will not fit, and text that skipped the
// message files: it is English with accents, a third longer and in brackets.
const accents: Record<string, string> = {
  a: 'á', c: 'ç', d: 'ð', e: 'é', g: 'ğ', h: 'ĥ', i: 'î', n: 'ñ', o: 'ö', r: 'ŕ', s: 'š', t: 'ţ', u: 'ü', y: 'ý',
  A: 'Å', C: 'Ç', E: 'É', I: 'Î', O: 'Ö', R: 'Ŕ', S: 'Š',
}
const stretch = (s: string) => {
  const accented = s.replace(/\{\w+\}|[a-z]/gi, (c) => accents[c] ?? c)
  return `[${accented} ${'~'.repeat(Math.ceil(s.length / 3))}]`
}

function walk(value: unknown): unknown {
  if (typeof value === 'string') return stretch(value)
  if (typeof value === 'function') return (...args: unknown[]) => stretch(value(...args) as string)
  return Object.fromEntries(Object.entries(value as object).map(([key, v]) => [key, walk(v)]))
}

export const pseudo = walk(en) as Messages
