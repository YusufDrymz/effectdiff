import { de } from './messages/de'
import { en, type Messages } from './messages/en'
import { es } from './messages/es'
import { ja } from './messages/ja'
import { pseudo } from './messages/pseudo'
import { ptBR } from './messages/pt-BR'
import { tr } from './messages/tr'
import { zhCN } from './messages/zh-CN'

export const languages = { en, tr, es, de, 'pt-BR': ptBR, 'zh-CN': zhCN, ja }
export type Language = keyof typeof languages | 'en-XA'

// Each language by its own name, never translated.
export const names: [Language, string][] = [
  ['en', 'English'], ['tr', 'Türkçe'], ['es', 'Español'], ['de', 'Deutsch'],
  ['pt-BR', 'Português (Brasil)'], ['zh-CN', '简体中文'], ['ja', '日本語'],
]

// The texts of the chosen language. After setLanguage the page is built again.
export let m: Messages = en

export function setLanguage(language: Language) {
  m = language === 'en-XA' ? pseudo : languages[language]
}

// A tag counts by its language alone when there is no exact match: es-MX reads
// es, pt-PT reads pt-BR.
function known(tag: string | null | undefined): Language | undefined {
  if (!tag) return
  const all: Language[] = [...names.map(([language]) => language), 'en-XA']
  const wanted = tag.toLowerCase()
  const primary = wanted.split('-')[0]
  return all.find((l) => l.toLowerCase() === wanted) ?? all.find((l) => l.split('-')[0] === primary)
}

export interface Choices {
  query?: string | null // ?lang=, to try a language
  result?: string // what the run was told
  stored?: string | null // what the reader picked before
  browser?: readonly string[]
}

export function choose({ query, result, stored, browser = [] }: Choices): Language {
  return [query, result, stored, ...browser].map(known).find((l) => l !== undefined) ?? 'en'
}

const key = 'effectdiff.lang'

// A page opened from a file may be refused storage; it then forgets the choice.
export function stored(): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

export function remember(language: Language) {
  try {
    localStorage.setItem(key, language)
  } catch {
    // Nothing to do, the choice still holds until the page is closed.
  }
}
