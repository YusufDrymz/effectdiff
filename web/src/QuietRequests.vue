<script setup lang="ts">
import { ref } from 'vue'
import { messages as m } from './messages'
import type { Request } from './model'

defineProps<{ requests: Request[]; folded: boolean }>()
const open = ref(false)

function note(q: Request): string {
  if (q.accepted) return m.accepted(q.accepted)
  return q.otherStatements ? m.otherStatements : m.same
}
const status = (q: Request) => (q.step.base === q.step.head ? q.step.base : `${q.step.base} / ${q.step.head || m.notReached}`)
</script>

<template>
  <div v-if="folded && !open" class="quiet many">
    <button type="button" class="unfold" @click="open = true">{{ m.sameRequests(requests.length) }}</button>
  </div>
  <template v-else>
    <div v-for="q in requests" :id="q.id" :key="q.id" class="quiet">
      <span class="number" aria-hidden="true">{{ q.step.step }}</span>
      <h3>{{ q.step.request }}</h3>
      <span>{{ note(q) }}, {{ status(q) }}</span>
    </div>
    <div v-if="folded" class="quiet end">
      <button type="button" class="unfold" @click="open = false">{{ m.fold }}</button>
    </div>
  </template>
</template>
