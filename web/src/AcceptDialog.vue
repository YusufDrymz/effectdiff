<script setup lang="ts">
import { computed, ref } from 'vue'
import FromTo from './FromTo.vue'
import Says from './Says.vue'
import { m } from './i18n'
import { post } from './live'
import { phrase } from './phrase'
import type { Finding } from './result'

const dialog = ref<HTMLDialogElement>()
const findings = ref<Finding[]>([])
const reason = ref('')
const error = ref('')
const sending = ref(false)
const says = computed(() => findings.value.map((f) => ({ request: f.request, says: phrase(f) })))

function open(chosen: Finding[]) {
  findings.value = chosen
  reason.value = error.value = ''
  dialog.value?.showModal()
}

async function confirm() {
  if (!reason.value.trim() || sending.value) return
  sending.value = true
  error.value = (await post('api/accept', { fingerprints: findings.value.map((f) => f.fingerprint), reason: reason.value })) ?? ''
  sending.value = false
  if (!error.value) dialog.value?.close()
}

defineExpose({ open })
</script>

<template>
  <dialog ref="dialog" class="accept" aria-labelledby="accept-title" @click.self="dialog?.close()">
    <form @submit.prevent="confirm">
      <h2 id="accept-title">{{ m.live.acceptTitle(findings.length) }}</h2>
      <ul>
        <li v-for="(f, i) in says" :key="i">
          <code>{{ f.request }}</code>
          <Says :says="f.says" />
          <FromTo :says="f.says" />
        </li>
      </ul>
      <label>
        {{ m.live.reason }}
        <textarea v-model="reason" rows="3" required autofocus @keydown.enter.exact.prevent="confirm" />
      </label>
      <p v-if="error" class="live-error" role="alert">{{ error }}</p>
      <p class="buttons">
        <button type="submit" class="run-button" :disabled="!reason.trim() || sending">{{ m.live.confirm }}</button>
        <button type="button" class="quiet-button" @click="dialog?.close()">{{ m.live.cancel }}</button>
      </p>
    </form>
  </dialog>
</template>
