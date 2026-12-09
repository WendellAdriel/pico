<script setup lang="ts">
import { useData } from 'vitepress'
import { computed } from 'vue'

import { editLink } from '../links'

type SidebarItem = { text?: string; link?: string; items?: SidebarItem[] }

const { theme, page } = useData()

// The sidebar group that holds this page, such as "commands", for the breadcrumb.
const group = computed(() => {
  const path = '/' + page.value.relativePath.replace(/(index)?\.md$/, '')
  const groups = (theme.value.sidebar ?? []) as SidebarItem[]
  return groups.find((g) => g.items?.some((item) => item.link === path))?.text?.toLowerCase()
})

const name = computed(() => page.value.relativePath.replace(/\.md$/, '').split('/').pop())
</script>

<template>
  <div class="doc-header">
    <nav class="crumb" aria-label="Breadcrumb">
      <span>docs</span>
      <template v-if="group">
        <span class="sep">/</span>
        <b>{{ group }}</b>
      </template>
      <span class="sep">/</span>
      <span>{{ name }}</span>
    </nav>
    <a class="edit" :href="editLink(page.relativePath)" target="_blank" rel="noreferrer">edit on GitHub</a>
  </div>
</template>

<style scoped>
.doc-header {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 6px;
  font: 12.5px var(--vp-font-family-mono);
  color: var(--pico-muted);
}

.crumb {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.crumb b {
  color: var(--pico-mint);
  font-weight: 400;
}

.edit {
  margin-left: auto;
  border: 1px solid var(--pico-line);
  border-radius: 7px;
  padding: 3px 10px;
  color: var(--pico-soft);
  white-space: nowrap;
}

.edit:hover {
  color: var(--pico-text);
}

/* Below 768 px there is no room; from 1280 px the rail shows its own edit link. */
@media (max-width: 767px), (min-width: 1280px) {
  .edit {
    display: none;
  }
}
</style>
