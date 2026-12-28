import assert from 'node:assert/strict'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, test } from 'node:test'
import { build, read } from './build.js'
import { home } from './home.js'
import { pages } from './pages.js'
import { languages, path } from './render.js'

const site = 'https://example.test/effectdiff/'
const out = mkdtempSync(join(tmpdir(), 'site-'))
after(() => rmSync(out, { recursive: true }))
build(site, out)

const all = languages.flatMap((lang) => ['', ...pages.map((p) => p.slug)].map((slug) => path(lang, slug)))
const html = Object.fromEntries(all.map((p) => [p, readFileSync(join(out, p, 'index.html'), 'utf8')]))
const one = (text, pattern) => {
  const found = [...text.matchAll(pattern)]
  assert.equal(found.length, 1, String(pattern))
  return found[0][1]
}

test('every page has its own title, description, heading and address', () => {
  for (const pattern of [/<title>(.+?)<\/title>/g, /<meta name="description" content="(.+?)">/g, /<h1[^>]*>(.+?)<\/h1>/g]) {
    assert.equal(new Set(all.map((p) => one(html[p], pattern))).size, all.length, String(pattern))
  }
  for (const p of all) {
    assert.equal(one(html[p], /<link rel="canonical" href="(.+?)">/g), site + p)
    const description = one(html[p], /<meta name="description" content="(.+?)">/g)
    assert.ok(description.length <= 170, `${p}: ${description.length}`)
  }
})

test('the languages point to each other', () => {
  for (const slug of ['', ...pages.map((p) => p.slug)]) {
    for (const lang of languages) {
      const text = html[path(lang, slug)]
      assert.match(text, new RegExp(`<html lang="${lang}">`))
      for (const other of languages) assert.ok(text.includes(`hreflang="${other}" href="${site}${path(other, slug)}"`))
    }
  }
})

test('structured data is valid and says what the page says', () => {
  for (const p of all) {
    const data = [...html[p].matchAll(/<script type="application\/ld\+json">(.+?)<\/script>/g)].map((m) => JSON.parse(m[1]))
    assert.equal(data.length, 2, p)
  }
  for (const lang of languages) {
    for (const [question, answer] of home[lang].faq) {
      assert.ok(html[path(lang, '')].includes(`<h3>${question}</h3>\n<p>${answer}</p>`))
    }
  }
})

test('links inside the site lead somewhere', () => {
  for (const p of all) {
    for (const [, href] of html[p].matchAll(/(?:href|src)="([^"]+)"/g)) {
      if (href.startsWith('https:')) continue
      const url = new URL(href, `https://x.test/${p}`)
      const file = join(out, url.pathname, url.pathname.endsWith('/') ? 'index.html' : '')
      assert.ok(existsSync(file), `${p} links to ${href}`)
      if (url.hash) assert.ok(readFileSync(file, 'utf8').includes(`id="${decodeURIComponent(url.hash.slice(1))}"`), `${p} links to ${href}`)
    }
  }
})

test('the sitemap lists all pages', () => {
  const text = readFileSync(join(out, 'sitemap.xml'), 'utf8')
  assert.deepEqual([...text.matchAll(/<loc>(.+?)<\/loc>/g)].map((m) => m[1]), all.map((p) => site + p))
})

test('a translation has the sections, tables and code of the original', () => {
  const shape = (page) => page.tokens.filter((t) => /^(heading_open|tr_open|fence|list_item_open)$/.test(t.type)).map((t) => (t.type === 'fence' ? t.content : t.type + t.tag))
  for (const p of pages) assert.deepEqual(shape(read('tr', p)), shape(read('en', p)), p.slug)
})

test('the numbers of the benchmark are current', () => {
  const cases = readFileSync(join(import.meta.dirname, '../bench/cases.go'), 'utf8')
  const harmless = cases.match(/\{name: "/g).length
  for (const lang of languages) assert.ok(home[lang].faq.some(([, a]) => a.includes(` ${harmless} `)))
})
