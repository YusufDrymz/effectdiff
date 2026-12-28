<script setup lang="ts">
import { nextTick, ref, watchEffect } from 'vue'
import App from './App.vue'
import { choose, remember, setLanguage, stored, type Language } from './i18n'
import type { Result } from './result'

const props = defineProps<{ result: Result }>()
const query = new URLSearchParams(location.search).get('lang')
const language = ref(choose({ query, result: props.result.lang, stored: stored(), browser: navigator.languages }))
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
  <App :key="language" :result="result" :language="language" @language="change" />
</template>
