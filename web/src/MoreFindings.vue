<script setup lang="ts">
import { computed } from 'vue'
import FromTo from './FromTo.vue'
import Says from './Says.vue'
import { m } from './i18n'
import { phrase } from './phrase'
import type { Result } from './result'

const props = defineProps<{ result: Result }>()
const sections = computed(() =>
  [
    { title: m.accepted(props.result.accepted.length), list: props.result.accepted },
    { title: m.unstableTitle(props.result.unstable.length), list: props.result.unstable },
  ].map((s) => ({ ...s, list: s.list.map((f) => ({ request: f.request, says: phrase(f) })) })),
)
</script>

<template>
  <footer v-if="sections.some((s) => s.list.length) || result.unused_accepted.length">
    <template v-for="(s, n) in sections" :key="n">
      <details v-if="s.list.length">
        <summary>{{ s.title }}</summary>
        <ul>
          <li v-for="(f, i) in s.list" :key="i">
            <code>{{ f.request }}</code>
            <Says :says="f.says" />
            <FromTo :says="f.says" />
          </li>
        </ul>
      </details>
    </template>
    <details v-if="result.unused_accepted.length">
      <summary>{{ m.unusedTitle }}</summary>
      <ul>
        <li v-for="a in result.unused_accepted" :key="a.fingerprint">
          <code>{{ a.request }}</code> <span>{{ a.change }}</span>
        </li>
      </ul>
    </details>
  </footer>
</template>
