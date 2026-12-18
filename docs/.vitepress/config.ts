import { copyFileSync } from 'node:fs'
import { join, resolve } from 'node:path'

import { defineConfig } from 'vitepress'

import { repository } from './theme/links'

const site = 'https://picophp.dev'
const description = 'The fast, modern package manager for PHP applications. Compatible with Composer.'

// Command pages, in the order a project meets them. Pico-only commands get a badge.
const commands: [string, string, boolean?][] = [
  ['init', 'init'],
  ['create-project', 'create-project'],
  ['install', 'install'],
  ['update', 'update'],
  ['require', 'require'],
  ['remove', 'remove'],
  ['dump-autoload', 'dump-autoload'],
  ['bump', 'bump'],
  ['reinstall', 'reinstall'],
  ['validate', 'validate'],
  ['check-platform-reqs', 'check-platform-reqs'],
  ['show', 'show'],
  ['outdated', 'outdated'],
  ['depends', 'depends · prohibits'],
  ['licenses', 'licenses'],
  ['fund', 'fund'],
  ['suggests', 'suggests'],
  ['search', 'search'],
  ['browse', 'browse'],
  ['status', 'status'],
  ['diagnose', 'diagnose'],
  ['clear-cache', 'clear-cache'],
  ['repository', 'repository'],
  ['global', 'global'],
  ['auth-export', 'auth-export'],
  ['php', 'php', true],
  ['store', 'store', true],
  ['workspace', 'workspace', true],
  ['completion', 'completion'],
  ['self-update', 'self-update'],
  ['run-script', 'run-script'],
  ['exec', 'exec'],
  ['archive', 'archive'],
  ['patch', 'patch · patch-commit'],
]

const badge = '<span class="only-pico">pico</span>'

export default defineConfig({
  title: 'Pico',
  description,
  lang: 'en-US',
  cleanUrls: true,
  lastUpdated: false,
  sitemap: { hostname: site },
  head: [
    ['link', { rel: 'icon', href: '/favicon.ico', sizes: '48x48' }],
    ['link', { rel: 'icon', type: 'image/png', href: '/favicon-32x32.png', sizes: '32x32' }],
    ['link', { rel: 'apple-touch-icon', href: '/apple-touch-icon.png' }],
    ['meta', { name: 'theme-color', content: '#06050b' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:site_name', content: 'Pico' }],
    ['meta', { property: 'og:image', content: `${site}/og-image.png` }],
    ['meta', { property: 'og:image:width', content: '1200' }],
    ['meta', { property: 'og:image:height', content: '630' }],
    ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
    ['meta', { name: 'twitter:image', content: `${site}/og-image.png` }],
    ['script', { src: 'https://cdn.usefathom.com/script.js', 'data-site': 'VTRUOXQW', defer: '' }],
  ],
  // Each page names its own canonical URL, title and description for link previews.
  transformPageData(page) {
    const path = page.relativePath.replace(/(^|\/)index\.md$/, '$1').replace(/\.md$/, '')
    const url = `${site}/${path}`
    const title = page.relativePath === 'index.md' ? 'Pico' : `${page.title} · Pico`
    const desc = page.description || description
    page.frontmatter.head ??= []
    page.frontmatter.head.push(
      ['link', { rel: 'canonical', href: url }],
      ['meta', { property: 'og:url', content: url }],
      ['meta', { property: 'og:title', content: title }],
      ['meta', { property: 'og:description', content: desc }],
      ['meta', { name: 'twitter:title', content: title }],
      ['meta', { name: 'twitter:description', content: desc }],
    )
    if (page.relativePath.startsWith('commands/')) {
      page.frontmatter.pageClass = 'command'
    }
  },
  // https://picophp.dev/install serves the install script, for `curl -fsSL https://picophp.dev/install | sh`.
  buildEnd(config) {
    copyFileSync(resolve(config.root, '../scripts/install.sh'), join(config.outDir, 'install'))
  },
  markdown: {
    theme: { light: 'github-dark', dark: 'github-dark' },
  },
  themeConfig: {
    logo: { src: '/logo.svg', alt: '' },
    siteTitle: 'pico',
    nav: [
      { text: 'docs', link: '/introduction', activeMatch: '^/(introduction|getting-started|ci|scripts|plugins|workspaces|store|php|files|configuration)' },
      { text: 'commands', link: '/commands/install', activeMatch: '^/commands/' },
      { text: 'benchmarks', link: '/performance' },
    ],
    sidebar: [
      {
        text: 'Getting started',
        items: [
          { text: 'Introduction', link: '/introduction' },
          { text: 'Installation', link: '/getting-started/installation' },
          { text: 'Quickstart', link: '/getting-started/quickstart' },
          { text: 'Migrating from Composer', link: '/getting-started/migrating' },
          { text: 'Changelog', link: '/getting-started/changelog' },
        ],
      },
      {
        text: 'Guides',
        items: [
          { text: 'Pico in CI', link: '/ci' },
          { text: 'Scripts', link: '/scripts' },
          { text: 'Plugins', link: '/plugins' },
          { text: `Workspaces ${badge}`, link: '/workspaces' },
          { text: `The store ${badge}`, link: '/store' },
          { text: `PHP versions ${badge}`, link: '/php' },
        ],
      },
      {
        text: 'Concepts',
        items: [
          { text: 'Project files', link: '/files' },
          { text: 'Configuration', link: '/configuration' },
        ],
      },
      {
        text: 'Commands',
        collapsed: false,
        items: commands.map(([page, name, picoOnly]) => ({
          text: `<span class="pf">pico</span>${name}${picoOnly ? badge : ''}`,
          link: `/commands/${page}`,
        })),
      },
      {
        text: 'Reference',
        items: [
          { text: 'Compatibility', link: '/compatibility' },
          { text: 'Differences', link: '/differences' },
          { text: 'Performance', link: '/performance' },
        ],
      },
    ],
    outline: { level: [2, 3], label: 'On this page' },
    search: { provider: 'local' },
    socialLinks: [{ icon: 'github', link: repository }],
    docFooter: { prev: 'previous', next: 'next' },
    footer: {
      message: 'The fast, modern package manager for PHP applications.',
      copyright: 'MIT licensed',
    },
  },
})
