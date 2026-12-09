<script setup lang="ts">
import { useData, withBase } from 'vitepress'

import { editLink, issuesLink } from '../links'

const { page } = useData()
</script>

<template>
  <div class="rail-extras">
    <div class="tools">
      <a :href="editLink(page.relativePath)" target="_blank" rel="noreferrer"><span>↗</span>Edit on GitHub</a>
      <a :href="issuesLink" target="_blank" rel="noreferrer"><span>!</span>Report an issue</a>
    </div>
    <a class="help" :href="withBase('/getting-started/migrating')">
      <b>Coming from Composer?</b>
      Every composer command has a pico one. Start with the migration guide.
    </a>
  </div>
</template>

<style scoped>
.rail-extras {
  font: 13px var(--vp-font-family-mono);
  margin-top: 28px;
}

.tools {
  padding-top: 20px;
  border-top: 1px solid var(--pico-line2);
  display: grid;
  gap: 10px;
}

.tools a {
  color: var(--pico-soft);
}

.tools a:hover {
  color: var(--pico-text);
}

.tools span {
  color: var(--pico-violet);
  margin-right: 8px;
}

.help {
  display: block;
  margin-top: 26px;
  border: 1px solid var(--pico-line);
  border-radius: 12px;
  padding: 14px;
  background: var(--vp-c-brand-soft);
  color: var(--pico-soft);
  line-height: 1.6;
}

.help b {
  display: block;
  color: var(--pico-text);
  margin-bottom: 4px;
}
</style>
