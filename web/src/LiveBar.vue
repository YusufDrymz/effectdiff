<script setup lang="ts">
import { ref } from 'vue'
import { m } from './i18n'
import { post, type Connection } from './live'

defineProps<{ connection: Connection }>()
const refused = ref('')

async function run() {
  refused.value = (await post('api/run', {})) ?? ''
}
</script>

<template>
  <div class="live">
    <div class="live-head">
      <button type="button" class="run-button" :disabled="connection.running || connection.lost" @click="run">
        {{ connection.running ? m.live.running : m.live.run }}
      </button>
      <p v-if="connection.lost" class="live-error" role="alert">{{ m.live.lost }}</p>
      <p v-else-if="connection.error || refused" class="live-error" role="alert">{{ m.live.failed }}</p>
    </div>
    <pre v-if="connection.running" class="live-log" role="status">{{ connection.log.slice(-5).join('\n') }}</pre>
    <pre v-if="!connection.running && (connection.error || refused)" class="live-log">{{ connection.error || refused }}</pre>
  </div>
</template>
