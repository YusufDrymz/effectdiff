<script setup lang="ts">
import type { Phrase } from './phrase'

defineProps<{ says: Phrase }>()
</script>

<template>
  <span class="from-to">
    <span v-if="says.from" class="from">{{ says.from }}</span>
    <svg v-if="says.from && says.to" class="arrow" viewBox="0 0 14 10" role="img" aria-label="→"><path d="M0 5h12M8.5 1.5 12 5 8.5 8.5" /></svg>
    <span v-if="says.to" class="to">{{ says.to }}</span>
  </span>
</template>
