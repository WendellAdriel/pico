<script setup lang="ts">
import { ref } from 'vue'

const url = 'https://picophp.dev/install'
const command = `curl -fsSL ${url} | sh`

const toast = ref<'copied' | 'failed' | ''>('')
let timer: ReturnType<typeof setTimeout> | undefined

// The Clipboard API is refused in some contexts, such as a page in a frame, so fall back to a hidden textarea.
function copyWithTextarea(): boolean {
  const area = document.createElement('textarea')
  area.value = command
  area.setAttribute('readonly', '')
  area.style.position = 'fixed'
  area.style.opacity = '0'
  document.body.appendChild(area)
  area.select()
  try {
    return document.execCommand('copy')
  } catch {
    return false
  } finally {
    area.remove()
  }
}

async function copy() {
  let ok = false
  try {
    await navigator.clipboard.writeText(command)
    ok = true
  } catch {
    ok = copyWithTextarea()
  }
  toast.value = ok ? 'copied' : 'failed'
  clearTimeout(timer)
  timer = setTimeout(() => (toast.value = ''), 2200)
}
</script>

<template>
  <div class="inst">
    <i class="hud tl" />
    <i class="hud br" />
    <div class="head">install · Linux and macOS</div>
    <div class="line">
      <span class="p">$</span>
      <code class="c">curl -fsSL <em>{{ url }}</em> | sh</code>
      <button class="copy" @click="copy">{{ toast === 'copied' ? 'copied' : 'copy' }}</button>
    </div>
    <ClientOnly>
      <Teleport to="body">
        <Transition name="pico-toast">
          <div v-if="toast" class="pico-toast" :class="{ bad: toast === 'failed' }" role="status">
            <template v-if="toast === 'copied'"><span class="ok">✓</span>Copied to the clipboard<code>curl … | sh</code></template>
            <template v-else><span class="ok">!</span>Couldn't copy. Select the command and copy it.</template>
          </div>
        </Transition>
      </Teleport>
    </ClientOnly>
  </div>
</template>
