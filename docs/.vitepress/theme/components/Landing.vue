<script setup lang="ts">
import { withBase } from 'vitepress'
import { onBeforeUnmount, onMounted, ref } from 'vue'

import { issuesLink, repository } from '../links'
import { composerJson, installNarrow, installWide, noop, patchRun, picoConfig, picoLock, picoYaml, storeStatus, workspaceTree } from './frames'
import InstallBox from './InstallBox.vue'

// Measured on 2026-12-07 (docs/performance.md, "Pico's own work"): median of five runs.
const rows = [
  { name: 'No-op install', note: 'nothing to install', composer: 1035, pico: 70, unit: 'ms', gain: '14.8×' },
  { name: 'Install from the store', note: 'vendor/ removed', composer: 1923, pico: 168, unit: 'ms', gain: '11.5×' },
  { name: 'dump-autoload -o', note: 'optimized classmap', composer: 1038, pico: 59, unit: 'ms', gain: '17.5×' },
  { name: 'Cold install', note: 'empty caches', composer: 1920, pico: 700, unit: 'ms', gain: '2.7×' },
  { name: 'Resolve, no lock', note: 'Laravel', composer: 962, pico: 322, unit: 'ms', gain: '3.0×' },
  { name: 'Resolve, no lock', note: 'Symfony', composer: 1088, pico: 423, unit: 'ms', gain: '2.6×' },
  { name: 'Disk, 10 projects', note: 'one shared store', composer: 806, pico: 286, unit: 'MB', gain: '−64%' },
]
const widest = Math.max(...rows.filter((r) => r.unit === 'ms').map((r) => r.composer))
const width = (row: (typeof rows)[number], value: number) =>
  `${((value / (row.unit === 'ms' ? widest : row.composer)) * 62).toFixed(1)}%`
const fmt = (n: number) => n.toLocaleString('en-US')

const [noopRow, storeRow, dumpRow] = rows
const diskRow = rows[rows.length - 1]
const strip = [
  { n: noopRow.gain, k: 'no-op install', c: 'v' },
  { n: dumpRow.gain, k: 'dump-autoload -o', c: 'c' },
  { n: storeRow.gain, k: 'install from the store', c: 'v' },
  { n: diskRow.gain, k: 'disk for 10 projects', c: 'c' },
]

const facts = [
  { ic: '{ }', title: 'Same files', text: 'composer.json, vendor/, the autoloader and composer.lock, as Composer writes them.' },
  { ic: '>_', title: 'Scripts and plugins', text: 'Your scripts run at the same points, and Composer plugins load as they do today.' },
  { ic: '◈', title: 'Every repository', text: 'Packagist, private registries, Git, Mercurial, SVN, path and artifact repositories.' },
  { ic: '⇄', title: 'Same output for tools', text: "Piped or in CI, Pico prints Composer's lines, so scripts read the same output." },
]

// Sections fade in as they scroll into view. Without JavaScript, or with reduced motion, everything shows at once.
const root = ref<HTMLElement>()
let observer: IntersectionObserver | undefined

onMounted(() => {
  if (!root.value || matchMedia('(prefers-reduced-motion: reduce)').matches) return
  const targets = root.value.querySelectorAll<HTMLElement>(
    'section .kicker, section h2, section .sub, .pane, .arrow, .fact, .bench, .br, .method, .duo > *, .card.wide, .final .inst, .final .cta-row',
  )
  observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue
        entry.target.classList.add('in')
        // Once in, hover effects should not wait for the stagger delay.
        setTimeout(() => (entry.target as HTMLElement).style.removeProperty('--d'), 2400)
        observer?.unobserve(entry.target)
      }
    },
    { rootMargin: '0px 0px -8% 0px' },
  )
  targets.forEach((el) => {
    const siblings = [...(el.parentElement?.children ?? [])].filter((s) => s.matches('.fact, .br, .duo > *, .pane'))
    el.style.setProperty('--d', `${Math.max(0, siblings.indexOf(el)) * 70}ms`)
    el.classList.add('rv')
    observer?.observe(el)
  })
  root.value.classList.add('motion')
})

onBeforeUnmount(() => observer?.disconnect())
</script>

<template>
  <div ref="root" class="landing">
    <div class="gridbg" />
    <div class="wrap">
      <div class="hero">
        <div>
          <span class="chip"><i />Compatible with Composer<span class="sep">/</span>drop-in</span>
          <h1>The <span class="grad">fast</span>, modern package manager for PHP applications.</h1>
          <p class="lede">
            Point it at any Composer project. Same <b>composer.json</b>, same <b>vendor/</b>, with a no-op install in
            <b>{{ noopRow.pico }} ms</b> where Composer takes {{ fmt(noopRow.composer) }} ms.
          </p>
          <InstallBox />
          <div class="cta-row">
            <a class="btn p" :href="withBase('/getting-started/installation')">Get started →</a>
            <a class="btn g" :href="repository" target="_blank" rel="noreferrer">★ Star on GitHub</a>
          </div>
        </div>
        <div class="term">
          <i class="hud tl" /><i class="hud tr" /><i class="hud bl" /><i class="hud br" />
          <div class="bar"><b /><b /><b /><span class="t">~/blog</span><span class="r">● pico</span></div>
          <div class="scroll">
            <pre class="only-desk"><span class="t-prompt">$</span> pico install
<span v-html="installWide" />

<span class="t-prompt">$</span> pico install
<span v-html="noop" /></pre>
            <pre class="only-mob"><span class="t-prompt">$</span> pico install
<span v-html="installNarrow" /></pre>
          </div>
          <div class="sticker">{{ noopRow.gain }} faster<small>no-op install vs Composer</small></div>
        </div>
      </div>
      <div class="strip">
        <div v-for="s in strip" :key="s.k">
          <div class="n" :class="s.c">{{ s.n }}</div>
          <div class="k">{{ s.k }}</div>
        </div>
      </div>
    </div>

    <section>
      <div class="wrap">
        <div class="kicker">01 <span>// compatible</span></div>
        <h2>Any project that uses Composer can use Pico.</h2>
        <p class="sub">
          Pico reads and writes Composer's own files, so you can switch today and switch back any time. Nothing in your
          app changes.
        </p>
        <div class="compat">
          <div class="swap">
            <div class="pane">
              <h4>before</h4>
              <pre><span class="t-prompt">$</span> composer install
<span class="t-prompt">$</span> composer require \
    monolog/monolog
<span class="t-prompt">$</span> composer test</pre>
            </div>
            <div class="arrow">→</div>
            <div class="pane hot">
              <h4>after</h4>
              <pre><span class="t-prompt">$</span> pico install
<span class="t-prompt">$</span> pico require \
    monolog/monolog
<span class="t-prompt">$</span> pico test</pre>
            </div>
          </div>
          <div class="facts">
            <div v-for="f in facts" :key="f.title" class="fact">
              <div class="ic">{{ f.ic }}</div>
              <h5>{{ f.title }}</h5>
              <p>{{ f.text }}</p>
            </div>
          </div>
        </div>
        <div class="links">
          <a :href="withBase('/compatibility')">compatibility table →</a>
          <a :href="withBase('/differences')">differences from Composer →</a>
          <a :href="withBase('/getting-started/migrating')">migrating from Composer →</a>
        </div>
      </div>
    </section>

    <section>
      <div class="wrap">
        <div class="kicker">02 <span>// speed</span></div>
        <h2>Measured against Composer, run by run.</h2>
        <p class="sub">
          Laravel with 110 packages and Symfony with 129, five runs each, same machine and same package mirror. These
          rows run no scripts or plugins, so the time is Pico's own work.
        </p>
        <div class="bench">
          <div v-for="r in rows" :key="r.name + r.note" class="br">
            <div class="lab">{{ r.name }}<small>{{ r.note }}</small></div>
            <div class="bars">
              <div class="pc"><i :style="{ width: width(r, r.pico) }" />pico {{ fmt(r.pico) }} {{ r.unit }}</div>
              <div class="cc"><i :style="{ width: width(r, r.composer) }" />composer {{ fmt(r.composer) }} {{ r.unit }}</div>
            </div>
            <div class="x">{{ r.gain }}</div>
          </div>
        </div>
        <div class="method">
          <span>median of 5 runs</span><span>4 vCPU Linux · PHP 8.5</span><span>Composer 2.11.4</span><span>2026-12-14</span>
          <a :href="withBase('/performance')">full results and method →</a>
        </div>
      </div>
    </section>

    <section>
      <div class="wrap">
        <div class="kicker">03 <span>// project files</span></div>
        <h2>Composer's files, rewritten for people.</h2>
        <p class="sub">
          Keep composer.json, or run <code>pico init</code> to switch to pico.yaml: shorter keys, and comments that stay
          where you put them. Pico still writes composer.json for you, so Composer and your IDE keep working.
        </p>
        <div class="duo files-duo">
          <div class="term">
            <div class="bar"><span class="t">composer.json</span><span class="r muted">32 lines</span></div>
            <pre v-html="composerJson" />
          </div>
          <div class="term mint">
            <div class="bar"><span class="t">pico.yaml</span><span class="r">27 lines · comments kept</span></div>
            <pre v-html="picoYaml" />
          </div>
        </div>
        <div class="duo">
          <div class="card">
            <div class="tag">pico.lock</div>
            <h3>A lock file you can review.</h3>
            <p>One short YAML block per package, with a content hash that every install checks.</p>
            <div class="strip two">
              <div><div class="n c">177</div><div class="k">lines in pico.lock</div></div>
              <div><div class="n muted">1,550</div><div class="k">in composer.lock</div></div>
            </div>
            <div class="term"><pre v-html="picoLock" /></div>
          </div>
          <div class="card alt">
            <div class="tag">pico.config.yaml</div>
            <h3>Pico's settings, in one small file.</h3>
            <p>
              Choose whether Composer's lock is written too, and list workspace members. Pico refuses unknown keys, so a
              typo never goes unnoticed.
            </p>
            <div class="term"><pre class="wrapped" v-html="picoConfig" /></div>
            <ul>
              <li>pico.auth.yaml keeps credentials per host</li>
              <li>composer.lock stays available for other tools</li>
            </ul>
          </div>
        </div>
        <div class="links">
          <a :href="withBase('/files')">project files →</a>
          <a :href="withBase('/commands/init')">pico init →</a>
        </div>
      </div>
    </section>

    <section>
      <div class="wrap">
        <div class="kicker">04 <span>// beyond composer</span></div>
        <h2>Three things Composer doesn't do.</h2>
          <div class="card wide">
            <div>
              <div class="tag">the store</div>
              <h3>One copy of every package, for every project.</h3>
              <p>
                Pico downloads each version once and links it into each project's vendor/. Installs work offline and cache
                cleanly in CI.
              </p>
              <ul>
                <li>−64% disk across 10 Laravel projects</li>
                <li>pico install --frozen --offline</li>
                <li>pico store status | verify | prune</li>
              </ul>
            </div>
            <div class="term"><pre v-html="storeStatus" /></div>
          </div>
        <div class="duo">
          <div class="card alt">
            <div class="tag">workspaces</div>
            <h3>Monorepos, run in dependency order.</h3>
            <p>
              List your projects once. pico ws installs, updates, audits or runs scripts in each one, and every member
              stays a normal Composer project.
            </p>
            <ul>
              <li>--filter by name, path or dependency</li>
              <li>--jobs to run members in parallel</li>
            </ul>
            <div class="term"><pre v-html="workspaceTree" /></div>
          </div>
          <div class="card">
            <div class="tag">patching</div>
            <h3>Patch a dependency in two commands.</h3>
            <p>
              Edit a copy of the package and save it as a patch. Pico applies composer-patches patches without the plugin,
              and teammates on Composer get the same files.
            </p>
            <ul>
              <li>the same patches.json and patches.lock.json</li>
              <li>re-patches only the packages whose patches changed</li>
            </ul>
            <div class="term"><pre v-html="patchRun" /></div>
          </div>
        </div>
      </div>
    </section>

    <div class="wrap">
      <div class="final">
        <i class="hud tl" /><i class="hud br" />
        <div class="kicker">ready <span>// one command</span></div>
        <h2>Install Pico. Keep your composer.json.</h2>
        <p class="sub">Run <code>pico install</code> wherever you run <code>composer install</code> today.</p>
        <InstallBox />
        <div class="cta-row">
          <a class="btn p" :href="withBase('/getting-started/installation')">Read the docs →</a>
          <a class="btn g" :href="repository" target="_blank" rel="noreferrer">View on GitHub</a>
        </div>
      </div>
    </div>

    <footer class="land-foot">
      <div class="wrap">
        <div class="cols">
          <div>
            <a class="logo" :href="withBase('/')"><img :src="withBase('/logo.svg')" alt="" />pico<span class="cur" /></a>
            <p>The fast, modern package manager for PHP applications. Open source, MIT licensed.</p>
          </div>
          <div>
            <h6>docs</h6>
            <a :href="withBase('/getting-started/installation')">Installation</a>
            <a :href="withBase('/getting-started/quickstart')">Quickstart</a>
            <a :href="withBase('/getting-started/migrating')">Migrating from Composer</a>
            <a :href="withBase('/workspaces')">Workspaces</a>
          </div>
          <div>
            <h6>reference</h6>
            <a :href="withBase('/commands/install')">Commands</a>
            <a :href="withBase('/files')">Project files</a>
            <a :href="withBase('/compatibility')">Compatibility</a>
            <a :href="withBase('/performance')">Benchmarks</a>
          </div>
          <div>
            <h6>project</h6>
            <a :href="repository" target="_blank" rel="noreferrer">GitHub</a>
            <a :href="withBase('/getting-started/changelog')">Changelog</a>
            <a :href="issuesLink" target="_blank" rel="noreferrer">Issues</a>
            <a :href="`${repository}/security/policy`" target="_blank" rel="noreferrer">Security</a>
            <a :href="`${repository}/blob/main/LICENSE`" target="_blank" rel="noreferrer">License</a>
          </div>
        </div>
        <div class="wordmark" aria-hidden="true">pico_</div>
      </div>
    </footer>
  </div>
</template>
