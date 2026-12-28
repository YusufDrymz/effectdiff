<script setup lang="ts">
import { m } from './i18n'
import type { Severity } from './result'

defineProps<{ severity: Severity }>()
</script>

<template>
  <span class="severity" :class="severity"><i aria-hidden="true" />{{ m.severity[severity] }}</span>
</template>
