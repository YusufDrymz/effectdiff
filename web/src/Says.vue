<script setup lang="ts">
import type { Phrase } from './phrase'

defineProps<{ says: Phrase }>()
</script>

<template>
  <span><component :is="part.subject ? 'b' : 'span'" v-for="(part, i) in says.parts" :key="i">{{ part.text }}</component></span>
</template>
