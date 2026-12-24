import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs'
import { posix, resolve } from 'node:path'
import { defineConfig } from 'vitepress'

// The site renders README.md, CONTEXT.md, and docs/ in place; nothing is copied.
const repoRoot = resolve(import.meta.dirname, '../..')
const repoURL = 'https://github.com/vss96/punk-records'

// README.md -> index.md, docs/adr/README.md -> adr/index.md, docs/guide.md -> guide.md
const sitePath = (file: string) =>
  file.replace(/^docs\//, '').replace(/(^|\/)README\.md$/, '$1index.md').replace(/^CONTEXT\.md$/, 'context.md')

const isPage = (file: string) => /^(README|CONTEXT|docs\/.+)\.md$/.test(file)

const heading = (file: string) =>
  readFileSync(resolve(repoRoot, file), 'utf8').match(/^# (.+)$/m)?.[1].replaceAll('`', '') ?? file

const item = (file: string, text = heading(file)) => ({
  text,
  link: '/' + sitePath(file).replace(/\.md$/, '').replace(/\/index$/, '/')
})

const adrs = readdirSync(resolve(repoRoot, 'docs/adr'))
  .filter((name) => /^\d{4}-.+\.md$/.test(name))
  .sort()
  .map((name) => item(`docs/adr/${name}`))

// Links are written for GitHub, relative to the source file. Point them at the
// matching site page, or at GitHub for anything the site doesn't publish.
function siteLink(href: string, source: string): string {
  if (/^([a-z][a-z\d+.-]*:|\/\/|#)/i.test(href)) return href
  const [, path, suffix] = href.match(/^([^?#]*)(.*)$/)!
  const target = posix.join(posix.dirname(source), decodeURI(path)).replace(/\/$/, '')
  const file = resolve(repoRoot, target)
  if (target.startsWith('..') || !existsSync(file)) {
    throw new Error(`${source}: broken link "${href}"`)
  }
  if (isPage(target)) return '/' + sitePath(target) + suffix
  const kind = statSync(file).isDirectory() ? 'tree' : 'blob'
  return `${repoURL}/${kind}/main/${encodeURI(target)}${suffix}`
}

export default defineConfig({
  title: 'Punk Records',
  description: 'A shared, embedding-backed knowledge store for agent sessions, in Go and PostgreSQL',
  lang: 'en',
  base: '/punk-records/',
  srcDir: '..',
  srcExclude: ['!(README|CONTEXT).md', '!(docs)/**/*.md'],
  rewrites: sitePath,
  cleanUrls: true,

  vite: {
    plugins: [
      {
        // The pages sit outside website/, so their imports of vue miss its node_modules.
        name: 'resolve-vue-from-website',
        enforce: 'pre',
        resolveId(id) {
          if (/^vue(\/|$)/.test(id)) return this.resolve(id, import.meta.filename, { skipSelf: true })
        }
      }
    ]
  },

  markdown: {
    config(md) {
      md.core.ruler.push('repo_links', (state) => {
        const source = posix.relative(repoRoot, state.env.realPath ?? state.env.path)
        for (const token of state.tokens) {
          for (const child of token.children ?? []) {
            if (child.type !== 'link_open') continue
            child.attrSet('href', siteLink(child.attrGet('href')!, source))
          }
        }
      })

      const fence = md.renderer.rules.fence!
      md.renderer.rules.fence = (tokens, idx, ...rest) =>
        tokens[idx].info.trim() === 'mermaid'
          ? `<Mermaid code="${encodeURIComponent(tokens[idx].content)}" />`
          : fence(tokens, idx, ...rest)
    }
  },

  themeConfig: {
    nav: [item('docs/guide.md', 'Guide'), item('docs/api.md', 'API'), item('docs/adr/README.md', 'ADRs')],
    sidebar: [
      {
        text: 'Documentation',
        items: [
          item('README.md', 'Overview'),
          item('docs/guide.md'),
          item('docs/api.md'),
          item('docs/architecture.md'),
          item('CONTEXT.md', 'Domain Context'),
          item('docs/testing.md')
        ]
      },
      { text: 'Decisions', items: [item('docs/adr/README.md', 'All ADRs'), ...adrs] }
    ],
    outline: [2, 3],
    search: { provider: 'local' },
    socialLinks: [{ icon: 'github', link: repoURL }]
  }
})
