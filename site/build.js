// Builds the website from docs/ into site/dist: SITE_URL=https://... node build.js
import { cpSync, existsSync, mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import hljs from 'highlight.js'
import MarkdownIt from 'markdown-it'
import { home } from './home.js'
import { pages } from './pages.js'
import { article, front, languages, layout, path, repository } from './render.js'

const here = dirname(fileURLToPath(import.meta.url))
const root = resolve(here, '..')

const highlighted = { yaml: 'yaml', sh: 'bash', php: 'php' }
const md = new MarkdownIt({
  html: false,
  highlight: (code, lang) => (highlighted[lang] ? hljs.highlight(code, { language: highlighted[lang] }).value : ''),
})
md.renderer.rules.table_open = () => '<div class="table" tabindex="0"><table>\n'
md.renderer.rules.table_close = () => '</table></div>\n'

// slugify makes the ids that GitHub gives to headings, links work in both places.
export const slugify = (text) => text.toLowerCase().replace(/\u0307/g, '').replace(/[^\p{L}\p{N}\s_-]/gu, '').trim().replace(/\s/g, '-')

// link turns one between files of the repository into one of the site or of GitHub.
export function link(href, file) {
  if (/^(https?:|#)/.test(href)) return href
  const [target, hash] = href.split('#')
  const full = join(root, dirname(file), target)
  if (!existsSync(full)) throw new Error(`${file} links to ${href}, which does not exist`)
  const name = relative(root, full)
  const page = pages.find((p) => name === `docs/${p.slug}.md` || name === `docs/tr/${p.slug}.md`)
  if (page) return `../${page.slug}/${hash ? `#${hash}` : ''}`
  return `${repository}/${statSync(full).isDirectory() ? 'tree' : 'blob'}/main/${name}${hash ? `#${hash}` : ''}`
}

export function read(lang, page) {
  const file = `docs/${lang === 'en' ? '' : `${lang}/`}${page.slug}.md`
  const tokens = md.parse(readFileSync(join(root, file), 'utf8'), {})
  const sections = []
  let heading = ''
  tokens.forEach((token, i) => {
    if (token.type === 'heading_open') {
      const text = tokens[i + 1].children.map((c) => c.content).join('')
      token.attrSet('id', slugify(text))
      if (token.tag === 'h1') heading = text
      if (token.tag === 'h2') sections.push({ id: slugify(text), text })
    }
    for (const child of token.children ?? []) {
      if (child.type === 'link_open') child.attrSet('href', link(child.attrGet('href'), file))
    }
  })
  return {
    slug: page.slug, file, heading, sections, tokens,
    title: `${heading} | effectdiff`, description: page.description[lang], html: md.renderer.render(tokens, md.options, {}),
  }
}

// summary is llms.txt: what this is and where the rest is written down.
function summary(site) {
  const t = home.en
  return `# effectdiff

> ${t.description}

${t.intro}

## Documentation

${pages.map((p) => `- [${read('en', p).heading}](${site}${path('en', p.slug)}): ${p.description.en}`).join('\n')}

## Questions

${t.faq.map(([q, a]) => `### ${q}\n\n${a}`).join('\n\n')}

## Links

- [Source](${repository})
- [Türkçe](${site}tr/)
`
}

export function build(site, out) {
  rmSync(out, { recursive: true, force: true })
  const write = (name, text) => {
    mkdirSync(dirname(join(out, name)), { recursive: true })
    writeFileSync(join(out, name), text)
  }
  for (const lang of languages) {
    const { title, description } = home[lang]
    write(`${path(lang, '')}index.html`, layout(site, lang, { slug: '', title, description }, front(lang)))
    for (const p of pages) {
      const page = read(lang, p)
      write(`${path(lang, p.slug)}index.html`, layout(site, lang, page, article(lang, page)))
    }
  }
  const slugs = ['', ...pages.map((p) => p.slug)]
  write('sitemap.xml', `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">
${languages.flatMap((lang) => slugs.map((slug) => `<url><loc>${site}${path(lang, slug)}</loc>${languages.map((l) => `<xhtml:link rel="alternate" hreflang="${l}" href="${site}${path(l, slug)}"/>`).join('')}</url>`)).join('\n')}
</urlset>
`)
  write('robots.txt', `User-agent: *\nAllow: /\n\nSitemap: ${site}sitemap.xml\n`)
  write('llms.txt', summary(site))
  write('.nojekyll', '')
  cpSync(join(here, 'public'), out, { recursive: true })
  cpSync(join(here, 'style.css'), join(out, 'style.css'))
  cpSync(join(root, 'docs/demo/demo.gif'), join(out, 'demo.gif'))
  cpSync(join(root, 'docs/demo/report.png'), join(out, 'report.png'))
  for (const [name, font] of [['sans', 'instrument-sans'], ['mono', 'jetbrains-mono']]) {
    for (const part of ['latin', 'latin-ext']) {
      cpSync(join(here, `node_modules/@fontsource-variable/${font}/files/${font}-${part}-wght-normal.woff2`), join(out, `fonts/${name}-${part}.woff2`))
    }
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const site = (process.env.SITE_URL || 'https://yusufdrymz.github.io/effectdiff').replace(/\/*$/, '/')
  build(site, join(here, 'dist'))
  console.log(`built ${site} into site/dist`)
}
