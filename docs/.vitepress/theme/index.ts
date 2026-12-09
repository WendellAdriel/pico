import type { Theme } from 'vitepress'
import DefaultTheme from 'vitepress/theme'
import { h } from 'vue'

import DocHeader from './components/DocHeader.vue'
import Landing from './components/Landing.vue'
import RailExtras from './components/RailExtras.vue'
import './fonts.css'
import './style.css'
import './landing.css'

export default {
  extends: DefaultTheme,
  Layout: () =>
    h(DefaultTheme.Layout, null, {
      'doc-before': () => h(DocHeader),
      'aside-outline-after': () => h(RailExtras),
    }),
  enhanceApp({ app }) {
    app.component('Landing', Landing)
  },
} satisfies Theme
