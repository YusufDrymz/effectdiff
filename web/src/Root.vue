<script setup lang="ts">
import { nextTick, ref, shallowRef, watchEffect } from 'vue'
import App from './App.vue'
import LiveBar from './LiveBar.vue'
import { choose, m, remember, setLanguage, stored, type Language } from './i18n'
import { connect, live } from './live'
import type { Result } from './result'

const props = defineProps<{ result: Result | null }>()
// With a server behind it the result is replaced in place.
const result = shallowRef(props.result)
const connection = live && connect((r) => (result.value = r))
const query = new URLSearchParams(location.search).get('lang')
const language = ref(choose({ query, result: props.result?.lang, stored: stored(), browser: navigator.languages }))
setLanguage(language.value)
watchEffect(() => (document.documentElement.lang = language.value))

async function change(to: Language) {
  setLanguage(to)
  remember(to)
  language.value = to
  await nextTick()
  document.querySelector<HTMLElement>('.language')?.focus()
}
</script>

<template>
  <LiveBar v-if="connection" :key="`live-${language}`" :connection="connection" />
  <App v-if="result" :key="language" :result="result" :language="language" @language="change" />
  <main v-else :key="`empty-${language}`">
    <header>
      <h1>{{ m.live.noResult }}</h1>
    </header>
  </main>
</template>
