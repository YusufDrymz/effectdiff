<script setup lang="ts">
import { messages as m } from './messages'
import type { Severity } from './result'

defineProps<{ severity: Severity }>()
</script>

<template>
  <span class="severity" :class="severity"><i aria-hidden="true" />{{ m.severity[severity] }}</span>
</template>
