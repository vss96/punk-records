import { existsSync, readFileSync, statSync } from 'node:fs'
import { posix, resolve } from 'node:path'
import { defineConfig } from 'vitepress'

// The site renders website/index.md and the user docs in docs/ in place; nothing is copied.
// Contributor docs (docs/adr/, docs/testing.md, CONTEXT.md, README.md) stay on GitHub.
const repoRoot = resolve(import.meta.dirname, '../..')
const repoURL = 'https://github.com/vss96/punk-records'

// docs/guide.md -> guide.md, website/index.md -> index.md
const sitePath = (file: string) => file.replace(/^(docs|website)\//, '')

const isPage = (file: string) => /^docs\/[^/]+\.md$/.test(file) && file !== 'docs/testing.md'

const heading = (file: string) =>
  readFileSync(resolve(repoRoot, file), 'utf8').match(/^# (.+)$/m)?.[1].replaceAll('`', '') ?? file

const item = (file: string, text = heading(file)) => ({
  text,
  link: '/' + sitePath(file).replace(/\.md$/, '')
})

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
  description: 'Shared memory for AI agents: store what one session learns and find it by meaning across your org',
  lang: 'en',
  base: '/punk-records/',
  srcDir: '..',
  srcExclude: ['*.md', '!(docs|website)/**/*.md', 'docs/*/**/*.md', 'docs/testing.md'],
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
    nav: [
      item('docs/getting-started.md', 'Get started'),
      item('docs/guide.md', 'Guide'),
      item('docs/cli.md', 'CLI'),
      item('docs/api.md', 'API')
    ],
    sidebar: [
      { text: 'Introduction', items: [item('docs/getting-started.md'), item('docs/concepts.md')] },
      {
        text: 'Set up',
        items: [
          item('docs/run-punkd.md'),
          item('docs/kubernetes.md', 'Run on Kubernetes'),
          item('docs/embeddings.md'),
          item('docs/model-your-org.md'),
          item('docs/connect-agents.md')
        ]
      },
      { text: 'Use', items: [item('docs/guide.md'), item('docs/troubleshooting.md')] },
      { text: 'Reference', items: [item('docs/cli.md'), item('docs/api.md'), item('docs/architecture.md')] }
    ],
    editLink: { pattern: `${repoURL}/edit/main/:path`, text: 'Edit this page on GitHub' },
    outline: [2, 3],
    search: { provider: 'local' },
    socialLinks: [{ icon: 'github', link: repoURL }]
  }
})
