// Checks every internal link, asset, and #fragment in the built site, as served under the base path.
import { existsSync, globSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'

const dist = join(import.meta.dirname, '.vitepress/dist')
const base = '/punk-records/'
const origin = 'https://site.invalid'

const pages = new Map()
for (const file of globSync('**/*.html', { cwd: dist })) {
  const html = readFileSync(join(dist, file), 'utf8')
  pages.set(file, { html, ids: new Set([...html.matchAll(/\sid="([^"]+)"/g)].map((m) => m[1])) })
}

// GitHub Pages serves /guide from guide.html and /adr/ from adr/index.html.
function resolveFile(path) {
  const candidates = path === '' || path.endsWith('/') ? [`${path}index.html`] : [path, `${path}.html`]
  return candidates.find((c) => existsSync(join(dist, c)) && statSync(join(dist, c)).isFile())
}

const errors = []
let checked = 0
for (const [file, { html }] of pages) {
  const pageURL = origin + base + file
  for (const [, raw] of html.matchAll(/\s(?:href|src)="([^"]*)"/g)) {
    const url = new URL(raw.replaceAll('&amp;', '&'), pageURL)
    if (url.origin !== origin) continue
    checked++
    const target = url.pathname.startsWith(base) && resolveFile(decodeURIComponent(url.pathname.slice(base.length)))
    const id = decodeURIComponent(url.hash.slice(1))
    if (!target) errors.push(`${file}: missing target ${raw}`)
    else if (id && !pages.get(target)?.ids.has(id)) errors.push(`${file}: missing anchor ${raw}`)
  }
}

if (pages.size === 0) errors.push(`no pages found in ${dist}`)
if (errors.length > 0) {
  console.error(errors.join('\n'))
  process.exit(1)
}
console.log(`checked ${checked} internal links and assets on ${pages.size} pages`)
