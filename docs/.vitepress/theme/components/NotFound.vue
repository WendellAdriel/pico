<script setup lang="ts">
import { withBase } from 'vitepress'
import { onBeforeUnmount, onMounted, ref } from 'vue'

// The host answers unknown paths with index.html and status 200, so this
// page also asks crawlers not to index it.
const path = ref('')
let robots: HTMLMetaElement | undefined

onMounted(() => {
  path.value = decodeURI(window.location.pathname)
  robots = document.createElement('meta')
  robots.name = 'robots'
  robots.content = 'noindex'
  document.head.append(robots)
})

onBeforeUnmount(() => robots?.remove())
</script>

<template>
  <div class="landing nf">
    <div class="nf-body">
      <p class="nf-code">404</p>
      <h1>This page doesn't exist.</h1>
      <p class="nf-lede">The link may be old, or the address has a typo. Start from the docs, or search at the top of the page.</p>
      <div class="term">
        <div class="bar"><b /><b /><b /><span class="t">~</span></div>
        <pre><span class="t-prompt">$</span> cd {{ path || '/' }}
<span class="nf-err">cd: no such file or directory: {{ path || '/' }}</span></pre>
      </div>
      <div class="cta-row">
        <a class="btn p" :href="withBase('/introduction')">Read the docs →</a>
        <a class="btn g" :href="withBase('/')">Back home</a>
      </div>
    </div>
  </div>
</template>

<style scoped>
.nf {
  display: flex;
  justify-content: center;
  padding: 72px 24px 112px;
}

.nf-body {
  width: 100%;
  max-width: 560px;
}

.nf-code {
  font: 700 13px var(--vp-font-family-mono);
  letter-spacing: 0.2em;
  color: var(--pico-mint);
}

.nf h1 {
  margin: 10px 0 12px;
  font: 700 clamp(28px, 5vw, 40px) / 1.15 var(--vp-font-family-mono);
  letter-spacing: -0.03em;
}

.nf-lede {
  margin-bottom: 26px;
  color: var(--pico-soft);
}

.nf .term pre {
  white-space: pre-wrap;
  word-break: break-all;
}

.nf-err {
  color: #ff5f73;
}
</style>
