<script setup lang="ts">
import { computed, nextTick, ref, watchEffect } from 'vue'
import AcceptDialog from './AcceptDialog.vue'
import ChangeList from './ChangeList.vue'
import MoreFindings from './MoreFindings.vue'
import QuietRequests from './QuietRequests.vue'
import RequestStep from './RequestStep.vue'
import { goTo, useKeyboard } from './keyboard'
import { m, names, type Language } from './i18n'
import { live } from './live'
import { blocks, build, matches } from './model'
import type { Finding, Result } from './result'

const props = defineProps<{ result: Result; language: Language }>()
defineEmits<{ language: [to: Language] }>()
const model = computed(() => build(props.result))
const reasons = ref<InstanceType<typeof AcceptDialog>>()
const search = ref('')
const searchBox = ref<HTMLInputElement>()
const help = ref<HTMLDialogElement>()
const toast = ref<{ text: string; command: string }>()

const title = computed(() => {
  const { changes, different } = model.value
  if (changes.length > 0) return m.title(different, props.result.requests, changes.length)
  return props.result.requests > 0 ? m.titleSame(props.result.requests) : m.nothingCompared
})
watchEffect(() => (document.title = `${title.value} · effectdiff`))

// Without a difference the list of what was checked is the result.
const shown = computed(() =>
  blocks(
    model.value.requests.filter((q) => matches(q, search.value)),
    model.value.different > 0 || model.value.requests.length > 40,
  ),
)
const several = computed(() => new Set(model.value.requests.map((q) => q.step.scenario)).size > 1)

async function show(id: string) {
  if (!document.getElementById(id)) {
    search.value = ''
    await nextTick()
  }
  goTo(document.getElementById(id), 'start')
}

async function accept(findings: Finding[]) {
  if (live) return reasons.value?.open(findings)
  const command = `effectdiff accept ${findings.map((f) => f.id).join(' ')} --reason ""`
  let text = m.copied
  try {
    await navigator.clipboard.writeText(command)
  } catch {
    text = m.notCopied
  }
  toast.value = { text, command }
}

const keys = [
  ['j', m.keyList.next],
  ['k', m.keyList.previous],
  ['Enter', m.keyList.enter],
  ['a', live ? m.live.acceptKey : m.keyList.accept],
  ['/', m.keyList.search],
  ['?', m.keyList.help],
] as const

useKeyboard({
  search: () => searchBox.value?.focus(),
  help: () => help.value?.showModal(),
  accept: (stop) => {
    const change = model.value.changes[Number(stop.dataset.change ?? -1)]
    const findings = change?.findings ?? model.value.requests.find((q) => q.id === stop.id)?.findings
    if (findings) void accept(findings)
  },
})
</script>

<template>
  <main>
    <header>
      <h1>{{ title }}</h1>
      <p class="versions">
        <span><i class="line old" />{{ m.base }} <b>{{ result.base.slice(0, 10) }}</b></span>
        <span><i class="line new" />{{ m.head }} <b>{{ result.head }}</b></span>
        <select class="language" :aria-label="m.language" :value="language"
          @change="$emit('language', ($event.target as HTMLSelectElement).value as Language)">
          <option v-for="[tag, name] in names" :key="tag" :value="tag" :lang="tag">{{ name }}</option>
        </select>
      </p>
    </header>

    <ChangeList v-if="model.changes.length" :changes="model.changes" :several="several" @show="show" @accept="accept" />

    <section v-if="result.warnings.length" class="notes">
      <h2>{{ m.warnings }}</h2>
      <p v-for="w in result.warnings" :key="w">{{ w }}</p>
    </section>

    <div v-if="model.requests.length > 1" class="tools">
      <input ref="searchBox" v-model="search" type="search" :aria-label="m.search" :placeholder="m.searchPlaceholder" />
      <button type="button" class="quiet-button" @click="help?.showModal()"><kbd>?</kbd> {{ m.keys }}</button>
    </div>

    <section class="run">
      <template v-for="b in shown" :key="b.key">
        <h2 v-if="b.type === 'scenario'" class="scenario">{{ b.name }}</h2>
        <RequestStep v-else-if="b.type === 'request'" :request="b.request" />
        <QuietRequests v-else :requests="b.requests" :folded="b.folded" />
      </template>
      <p v-if="shown.length === 0 && search" class="none">{{ m.nothingFound(search) }}</p>
    </section>

    <MoreFindings :result="result" />
  </main>

  <div class="toast" role="status">
    <p v-if="toast">
      {{ toast.text }} <code>{{ toast.command }}</code>
      <button type="button" class="quiet-button" @click="toast = undefined">{{ m.close }}</button>
    </p>
  </div>

  <AcceptDialog v-if="live" ref="reasons" />

  <dialog ref="help" :aria-label="m.keys" @click.self="help?.close()">
    <form method="dialog">
      <dl>
        <template v-for="[key, text] in keys" :key="key">
          <dt><kbd>{{ key }}</kbd></dt>
          <dd>{{ text }}</dd>
        </template>
      </dl>
      <button class="quiet-button">{{ m.close }}</button>
    </form>
  </dialog>
</template>
