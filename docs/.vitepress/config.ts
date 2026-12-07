import { defineConfig } from 'vitepress'

const configuredBase = process.env.VITEPRESS_BASE ?? '/'
const base = configuredBase.endsWith('/') ? configuredBase : `${configuredBase}/`
const description = 'A Composer-compatible package manager for PHP, written in Go'

export default defineConfig({
  title: 'Pico',
  description,
  base,
  head: [
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:title', content: 'Pico' }],
    ['meta', { property: 'og:description', content: description }],
    ['meta', { name: 'twitter:card', content: 'summary' }],
    ['meta', { name: 'twitter:title', content: 'Pico' }],
    ['meta', { name: 'twitter:description', content: description }],
  ],
  markdown: {
    theme: {
      light: 'catppuccin-latte',
      dark: 'catppuccin-mocha',
    },
  },
  themeConfig: {
    sidebar: [
      { text: 'Overview', link: '/' },
      {
        text: 'Getting started',
        items: [
          { text: 'Installation', link: '/getting-started/installation' },
          { text: 'Quickstart', link: '/getting-started/quickstart' },
          { text: 'Configuration', link: '/configuration' },
          { text: 'Project files', link: '/files' },
          { text: 'Scripts', link: '/scripts' },
          { text: 'Plugins', link: '/plugins' },
          { text: 'Pico in CI', link: '/ci' },
          { text: 'Workspaces', link: '/workspaces' },
          { text: 'Performance', link: '/performance' },
        ],
      },
      {
        text: 'Commands',
        items: [
          { text: 'init', link: '/commands/init' },
          { text: 'create-project', link: '/commands/create-project' },
          { text: 'install', link: '/commands/install' },
          { text: 'update', link: '/commands/update' },
          { text: 'require', link: '/commands/require' },
          { text: 'remove', link: '/commands/remove' },
          { text: 'dump-autoload', link: '/commands/dump-autoload' },
          { text: 'bump', link: '/commands/bump' },
          { text: 'reinstall', link: '/commands/reinstall' },
          { text: 'validate', link: '/commands/validate' },
          { text: 'check-platform-reqs', link: '/commands/check-platform-reqs' },
          { text: 'show', link: '/commands/show' },
          { text: 'outdated', link: '/commands/outdated' },
          { text: 'depends and prohibits', link: '/commands/depends' },
          { text: 'licenses', link: '/commands/licenses' },
          { text: 'fund', link: '/commands/fund' },
          { text: 'suggests', link: '/commands/suggests' },
          { text: 'search', link: '/commands/search' },
          { text: 'browse', link: '/commands/browse' },
          { text: 'status', link: '/commands/status' },
          { text: 'diagnose', link: '/commands/diagnose' },
          { text: 'clear-cache', link: '/commands/clear-cache' },
          { text: 'repository', link: '/commands/repository' },
          { text: 'global', link: '/commands/global' },
          { text: 'auth-export', link: '/commands/auth-export' },
          { text: 'store', link: '/commands/store' },
          { text: 'workspace', link: '/commands/workspace' },
          { text: 'completion', link: '/commands/completion' },
          { text: 'self-update', link: '/commands/self-update' },
          { text: 'run-script', link: '/commands/run-script' },
          { text: 'exec', link: '/commands/exec' },
          { text: 'archive', link: '/commands/archive' },
          { text: 'patch and patch-commit', link: '/commands/patch' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'Compatibility', link: '/compatibility' },
        ],
      },
    ],
    search: {
      provider: 'local',
    },
    socialLinks: [
      { icon: 'github', link: 'https://github.com/WendellAdriel/pico' },
    ],
    editLink: {
      pattern: 'https://github.com/WendellAdriel/pico/edit/main/docs/:path',
      text: 'Edit this page on GitHub',
    },
  },
})
