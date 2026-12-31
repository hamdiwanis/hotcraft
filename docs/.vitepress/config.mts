import { existsSync, readFileSync, statSync } from 'node:fs'
import { posix } from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig, type MarkdownOptions } from 'vitepress'

const repo = 'https://github.com/hamdiwanis/hotcraft'
const site = 'https://hamdiwanis.github.io/hotcraft/'
const root = fileURLToPath(new URL('../..', import.meta.url))
const tagline = 'Save a file and the running C or C++ program picks up the new code, with all its state.'

const developer = ['backlog', 'prototype-plan', 'real-programs', 'release', 'spike-results']
const pages: Record<string, string> = {
  'README.md': '/install',
  'SECURITY.md': '/security',
  'CHANGELOG.md': '/changelog',
  'docs/README.md': '/start',
}
const version = readFileSync(root + 'CHANGELOG.md', 'utf8').match(/^## (\d+\.\d+\.\d+)/m)?.[1]

function target(from: string, href: string) {
  if (/^([a-z]+:|#|\/)/i.test(href)) return href
  const [link, hash] = href.split('#')
  const path = posix.join(from, decodeURI(link))
  const anchor = hash ? '#' + hash : ''
  if (pages[path]) return pages[path] + anchor
  const page = path.match(/^docs\/([\w-]+)\.md$/)?.[1]
  if (page && !developer.includes(page)) return `/${page}${anchor}`
  if (!existsSync(root + path)) throw new Error(`${href} leads nowhere`)
  return `${repo}/${statSync(root + path).isDirectory() ? 'tree' : 'blob'}/main/${path}${anchor}`
}

const markdown: MarkdownOptions = {
  theme: { light: 'github-light', dark: 'github-dark' },
  // The same anchors as on GitHub, where these pages are read too.
  anchor: {
    slugify: (s) => s.trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s/g, '-'),
  },
  config(md) {
    md.core.ruler.push('github-pages', ({ tokens, env }) => {
      const file = env.realPath ?? env.path
      if (!file) return
      const logo = tokens.findIndex((t) => t.type === 'inline' && t.content.includes('src="logo.svg"'))
      if (logo > 0) tokens.splice(logo - 1, 3)
      // The pages in site/ include files from the top folder.
      const from = file.includes('/docs/site/') ? '' : 'docs'
      for (const t of tokens.flatMap((t) => t.children ?? [])) {
        if (t.type === 'link_open') t.attrSet('href', target(from, t.attrGet('href')!))
      }
    })
  },
}

export default defineConfig({
  title: 'hotcraft',
  description: tagline,
  base: '/hotcraft/',
  lang: 'en-US',
  cleanUrls: true,
  lastUpdated: true,
  srcExclude: ['README.md', ...developer.map((p) => p + '.md')],
  rewrites: { 'site/:page': ':page' },
  sitemap: { hostname: site },
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/hotcraft/mascot.svg' }],
    ['meta', { name: 'theme-color', content: '#ff7900' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:title', content: 'hotcraft: hot reload for C and C++' }],
    ['meta', { property: 'og:description', content: tagline }],
    ['meta', { property: 'og:url', content: site }],
    ['meta', { property: 'og:image', content: site + 'social-preview.png' }],
    ['meta', { property: 'og:image:width', content: '1280' }],
    ['meta', { property: 'og:image:height', content: '640' }],
    ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
  ],
  markdown,
  themeConfig: {
    logo: '/logo.svg',
    siteTitle: false,
    nav: [
      { text: 'Guide', link: '/start', activeMatch: '^/(start|install|build-systems|patching|refusals|limits|troubleshooting|recipes)' },
      { text: 'Commands', link: '/commands' },
      { text: 'How it works', link: '/how-it-works' },
      {
        text: version ? `v${version}` : 'Releases',
        items: [
          { text: 'Changelog', link: '/changelog' },
          { text: 'Releases', link: `${repo}/releases` },
        ],
      },
    ],
    sidebar: [
      {
        text: 'Introduction',
        items: [
          { text: 'Install', link: '/install' },
          { text: 'Getting started', link: '/start' },
          { text: 'Your build system', link: '/build-systems' },
        ],
      },
      {
        text: 'Guide',
        items: [
          { text: 'What can be patched', link: '/patching' },
          { text: 'When hcc refuses', link: '/refusals' },
          { text: 'Limits', link: '/limits' },
          { text: 'Restart, crash and debugger', link: '/restart' },
          { text: 'Several programs', link: '/processes' },
          { text: 'Containers, WSL and CI', link: '/containers' },
          { text: 'Recipes', link: '/recipes' },
          { text: 'Troubleshooting', link: '/troubleshooting' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'Commands', link: '/commands' },
          { text: 'Settings', link: '/settings' },
          { text: 'Hooks', link: '/hooks' },
          { text: 'Editors and coding agents', link: '/protocol' },
        ],
      },
      {
        text: 'About',
        items: [
          { text: 'How it works', link: '/how-it-works' },
          { text: 'Compared with other tools', link: '/compared' },
          { text: 'Security', link: '/security' },
          { text: 'Changelog', link: '/changelog' },
        ],
      },
    ],
    outline: { level: [2, 3], label: 'On this page' },
    search: { provider: 'local' },
    socialLinks: [{ icon: 'github', link: repo }],
    editLink: {
      // Runs in the browser, so it can't use anything from above.
      pattern: ({ filePath }) => {
        const top: Record<string, string> = {
          'site/install.md': 'README.md',
          'site/security.md': 'SECURITY.md',
          'site/changelog.md': 'CHANGELOG.md',
        }
        return `https://github.com/hamdiwanis/hotcraft/edit/main/${top[filePath] ?? 'docs/' + filePath}`
      },
      text: 'Edit this page on GitHub',
    },
    footer: {
      message: 'Released under the Apache-2.0 License.',
      copyright: 'Copyright © 2026 Hamdi Wanis',
    },
  },
})
