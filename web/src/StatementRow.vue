<script setup lang="ts">
import { computed } from 'vue'
import { m } from './i18n'
import { isSame } from './model'
import type { Row } from './result'

const props = defineProps<{ row: Row }>()

const same = computed(() => isSame(props.row))
const sides = computed(() => {
  const { row } = props
  const base = { side: 'old', sql: row.base, count: row.base_count, note: row.base_note }
  const head = { side: 'new', sql: row.head, count: row.head_count, note: row.head_note }
  switch (row.kind) {
    case 'changed':
      return [base, head]
    case 'count':
      return [base, head]
    case 'base':
      return [base]
    case 'head':
      return [head]
  }
  return [{ ...head, side: 'both', sql: row.head ?? row.base, count: Math.max(row.base_count, row.head_count) }]
})
// One thin line per execution, as many as can be told apart.
const lines = (count: number) => Math.min(count, 16)
</script>

<template>
  <li class="event" :class="{ differs: !same }">
    <span v-if="same || row.kind === 'values'" class="mark" :class="same ? 'same' : 'values'" aria-hidden="true"><i class="old" /><i class="new" /></span>
    <span v-if="row.late" class="late">{{ m.late }}</span>
    <span v-if="row.stored" class="late">{{ m.stored }}</span>
    <code v-for="s in sides" :key="s.side" :class="[s.side, { repeated: s.side !== 'both' && s.count > 1 }]" :style="{ '--n': lines(s.count) }">
      <span>{{ s.sql }}</span><b v-if="s.count > 1 || row.kind === 'count'">{{ m.times(s.count) }}</b><em v-if="s.note">{{ s.note }}</em>
    </code>
  </li>
</template>
