import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

const slot = '<script type="application/json" id="result"></script>'
const license = (name) => readFileSync(`node_modules/${name}/LICENSE`, 'utf8').trim()

// Everything goes into one file that works offline and is embedded in the binary.
const oneFile = {
  name: 'one-file',
  enforce: 'post',
  generateBundle(_, bundle) {
    const files = Object.values(bundle)
    const js = files.find((f) => f.type === 'chunk')
    const css = files.find((f) => f.fileName.endsWith('.css'))
    const html = files.find((f) => f.fileName === 'index.html')
    if (files.length !== 3) throw new Error(`expected html, js and css, got ${files.map((f) => f.fileName)}`)
    const notice = ['vue', '@fontsource-variable/instrument-sans', '@fontsource-variable/jetbrains-mono']
      .map((name) => `${name}\n\n${license(name)}`)
      .join('\n\n')
      .replaceAll('--', '- -')
    const page = html.source
      .replace(/\s*<(script type="module"|link rel="stylesheet")[^>]*>(<\/script>)?/g, '')
      .replace('</head>', () => `<style>${css.source}</style>\n</head>`)
      .replace('</body>', () => `<script type="module">${js.code.trim().replaceAll('</script', '<\\/script')}</script>\n</body>`)
      .trimEnd()
    if (!page.includes(slot)) throw new Error('the page has no place for the result')
    writeFileSync('../internal/htmlreport/report.html', `${page}\n<!--\nThis page contains:\n\n${notice}\n-->\n`)
    for (const f of files) delete bundle[f.fileName]
  },
}

// "npm run dev" shows dev-result.json, a copy of .effectdiff/last.json.
const devResult = {
  name: 'dev-result',
  apply: 'serve',
  transformIndexHtml: (html) =>
    existsSync('dev-result.json')
      ? html.replace(slot, () => slot.replace('></', `>${readFileSync('dev-result.json', 'utf8').replaceAll('<', '\\u003c')}</`))
      : html,
}

export default defineConfig(({ command }) => ({
  plugins: [vue(), devResult, command === 'build' && !process.env.VITEST ? oneFile : null],
  build: { assetsInlineLimit: 1 << 20, modulePreload: false, write: false },
}))
