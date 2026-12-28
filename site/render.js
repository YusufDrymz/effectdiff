import { home } from './home.js'
import { pages } from './pages.js'

export const languages = ['en', 'tr']
export const repository = 'https://github.com/YusufDrymz/effectdiff'

const ui = {
  en: { docs: 'Documentation', edit: 'Edit this page', other: 'Türkçe', contents: 'On this page', license: 'MIT license', by: 'Made by', skip: 'Skip to the text' },
  tr: { docs: 'Belgeler', edit: 'Bu sayfayı düzenle', other: 'English', contents: 'Bu sayfada', license: 'MIT lisansı', by: 'Yapan:', skip: 'Metne geç' },
}
const locale = { en: 'en_US', tr: 'tr_TR' }

export const escape = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
export const path = (lang, slug) => (lang === 'en' ? '' : `${lang}/`) + (slug ? `${slug}/` : '')

// A closing tag inside the JSON would end the script element.
const jsonLD = (data) => `<script type="application/ld+json">${JSON.stringify(data).replace(/</g, '\\u003c')}</script>`

function structured(site, lang, page) {
  const url = site + path(lang, page.slug)
  const author = { '@type': 'Person', name: 'Yusuf Erkan Darıyemez', url: 'https://github.com/YusufDrymz' }
  if (!page.slug) {
    return [
      {
        '@context': 'https://schema.org', '@type': 'SoftwareApplication', name: 'effectdiff', url, inLanguage: lang,
        description: page.description, applicationCategory: 'DeveloperApplication', operatingSystem: 'Linux, macOS, Windows',
        license: 'https://opensource.org/license/mit', isAccessibleForFree: true, offers: { '@type': 'Offer', price: '0', priceCurrency: 'USD' },
        author, sameAs: repository, image: `${site}og.png`,
      },
      {
        '@context': 'https://schema.org', '@type': 'FAQPage', inLanguage: lang,
        mainEntity: home[lang].faq.map(([name, text]) => ({ '@type': 'Question', name, acceptedAnswer: { '@type': 'Answer', text } })),
      },
    ]
  }
  return [
    { '@context': 'https://schema.org', '@type': 'TechArticle', headline: page.heading, description: page.description, url, inLanguage: lang, author, image: `${site}og.png` },
    {
      '@context': 'https://schema.org', '@type': 'BreadcrumbList',
      itemListElement: [['effectdiff', site + path(lang, '')], [page.heading, url]].map(([name, item], i) => ({ '@type': 'ListItem', position: i + 1, name, item })),
    },
  ]
}

// layout makes a whole page. Links are relative, so that it works in any directory.
export function layout(site, lang, page, main) {
  const own = path(lang, page.slug)
  const up = '../'.repeat(own.split('/').length - 1) || './'
  const other = lang === 'en' ? 'tr' : 'en'
  const t = ui[lang]
  const nav = pages.map((p) => `<a href="${up}${path(lang, p.slug)}"${p.slug === page.slug ? ' aria-current="page"' : ''}>${p.nav[lang]}</a>`).join('\n')
  return `<!doctype html>
<html lang="${lang}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${escape(page.title)}</title>
<meta name="description" content="${escape(page.description)}">
<link rel="canonical" href="${site}${own}">
${languages.map((l) => `<link rel="alternate" hreflang="${l}" href="${site}${path(l, page.slug)}">`).join('\n')}
<link rel="alternate" hreflang="x-default" href="${site}${path('en', page.slug)}">
<meta property="og:type" content="${page.slug ? 'article' : 'website'}">
<meta property="og:site_name" content="effectdiff">
<meta property="og:title" content="${escape(page.title)}">
<meta property="og:description" content="${escape(page.description)}">
<meta property="og:url" content="${site}${own}">
<meta property="og:locale" content="${locale[lang]}">
<meta property="og:locale:alternate" content="${locale[other]}">
<meta property="og:image" content="${site}og.png">
<meta property="og:image:width" content="1200">
<meta property="og:image:height" content="630">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:title" content="${escape(page.title)}">
<meta name="twitter:description" content="${escape(page.description)}">
<meta name="twitter:image" content="${site}og.png">
<link rel="icon" href="${up}icon.svg" type="image/svg+xml">
<link rel="preload" href="${up}fonts/sans-latin.woff2" as="font" type="font/woff2" crossorigin>
<link rel="stylesheet" href="${up}style.css">
${structured(site, lang, page).map(jsonLD).join('\n')}
</head>
<body>
<a class="skip" href="#text">${t.skip}</a>
<header class="top">
<a class="name" href="${up}${path(lang, '')}">effectdiff</a>
<nav aria-label="${t.docs}">
${nav}
</nav>
<p class="aside"><a href="${up}${path(other, page.slug)}" hreflang="${other}" lang="${other}">${t.other}</a> <a href="${repository}">GitHub</a></p>
</header>
${main}
<footer>
<p>${t.by} <a href="https://github.com/YusufDrymz">Yusuf Erkan Darıyemez</a></p>
<p><a href="${repository}/blob/main/LICENSE">${t.license}</a></p>
${page.file ? `<p><a href="${repository}/edit/main/${page.file}">${t.edit}</a></p>` : ''}
</footer>
</body>
</html>
`
}

export function article(lang, page) {
  const contents = page.sections.length < 2 ? '' : `<nav class="contents" aria-label="${ui[lang].contents}">
<p>${ui[lang].contents}</p>
${page.sections.map((s) => `<a href="#${s.id}">${escape(s.text)}</a>`).join('\n')}
</nav>`
  return `<div class="page">
<main id="text" class="text">
${page.html}</main>
${contents}
</div>`
}

// lane draws both versions beside a row: together, parting, apart or joining.
function lane(kind, dots = '') {
  const [old, now] = {
    together: ['M46 0V100', 'M50 0V100'],
    part: ['M46 0C46 60 16 40 16 100', 'M50 0C50 60 80 40 80 100'],
    apart: ['M16 0V100', 'M80 0V100'],
    join: ['M16 0C16 60 46 40 46 100', 'M80 0C80 60 50 40 50 100'],
  }[kind]
  return `<span class="lane ${dots}" aria-hidden="true"><svg viewBox="0 0 96 100" preserveAspectRatio="none"><path class="old" d="${old}"/><path class="new" d="${now}"/></svg></span>`
}

export function front(lang) {
  const t = home[lang]
  const up = lang === 'en' ? './' : '../'
  const row = (kind, dots, html) => `<li class="${kind}">${lane(kind, dots)}<div>${html}</div></li>`
  const values = (a, b) => `<span class="from">${a}</span> <span aria-hidden="true">→</span> <span class="to">${b}</span>`
  return `<main id="text" class="front">
<section class="lead">
<h1><span>${t.lead[0]}</span> ${t.lead[1]}</h1>
<p>${t.intro}</p>
<div class="install"><code>${t.install}</code><button type="button" data-copy="${t.install}" data-done="${t.copied}">${t.copy}</button></div>
<p class="more"><a href="comparing/">${t.start}</a> <a href="${repository}">${t.source}</a></p>
</section>
<section class="run" aria-labelledby="run">
<h2 id="run">${t.runLabel}</h2>
<p class="legend"><span class="from">${t.old}</span> <span class="to">${t.new}</span></p>
<ol>
${[
    row('together', 'one', `<code>POST /login</code> <small>${t.same}, 200</small>`),
    row('part', '', `<h3><code>POST /orders</code></h3><p class="found">${t.wrong} <b>${values('4', '2')}</b></p>`),
    row('apart', 'two', '<code class="quiet">INSERT INTO orders DEFAULT VALUES RETURNING id</code>'),
    row('apart', 'two', '<code class="quiet">INSERT INTO items (order_id, sku) SELECT $1, …</code>'),
    row('apart', 'two', `<small>${t.response} 201</small>`),
    row('apart', 'two differs', `<small>${t.after}</small> <code>INSERT INTO audit (order_id) VALUES ($1)</code>`),
    row('join', '', ''),
    row('part', '', `<h3><code>GET /orders</code></h3><p class="found">${t.loop} <b>${values(`0 ${t.times}`, `4 ${t.times}`)}</b></p>`),
    row('apart', 'left', '<code class="was">SELECT o.id, array_agg(i.sku) FROM orders o JOIN items i …</code>'),
    row('apart', 'right', '<code class="is">SELECT id, NULL::text[] FROM orders ORDER BY id</code>'),
    row('apart', 'right', '<code class="is">SELECT array_agg(sku) FROM items WHERE order_id = $1</code> <b class="to">×4</b>'),
    row('apart', 'two', `<small>${t.response} 200</small>`),
    row('join', '', ''),
  ].join('\n')}
</ol>
<p class="note">${t.runNote}</p>
</section>
<section class="shots" aria-labelledby="shots">
<h2 id="shots">${t.shots}</h2>
<img src="${up}demo.gif" alt="${escape(t.terminal)}" width="1180" height="530" loading="lazy">
<img src="${up}report.png" alt="${escape(t.report)}" width="1440" height="1008" loading="lazy">
</section>
<section class="faq" aria-labelledby="faq">
<h2 id="faq">${t.faqTitle}</h2>
${t.faq.map(([q, a]) => `<div>\n<h3>${q}</h3>\n<p>${a}</p>\n</div>`).join('\n')}
</section>
</main>
<script>
document.querySelector('[data-copy]').onclick = async (e) => {
  await navigator.clipboard.writeText(e.target.dataset.copy)
  e.target.textContent = e.target.dataset.done
}
</script>`
}
