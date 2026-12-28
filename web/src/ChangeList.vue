<script setup lang="ts">
import { computed } from 'vue'
import FromTo from './FromTo.vue'
import Says from './Says.vue'
import SeverityMark from './SeverityMark.vue'
import { m } from './i18n'
import { live } from './live'
import type { Change } from './model'
import { phrase } from './phrase'
import type { Finding } from './result'

const props = defineProps<{ changes: Change[]; several: boolean }>()
defineEmits<{ show: [id: string]; accept: [findings: Finding[]] }>()

const most = 8
const list = computed(() =>
  props.changes.map((change) => ({
    change,
    says: phrase(change.findings[0]!, change.findings.length > 1),
    places: change.places.slice(0, most),
    more: Math.max(change.places.length - most, 0),
  })),
)
</script>

<template>
  <ol class="changes">
    <li v-for="({ change, says, places, more }, i) in list" :key="change.findings[0]!.fingerprint" data-stop tabindex="-1" :data-change="i"
      @keydown.enter.self="places[0] && $emit('show', places[0].id)">
      <SeverityMark :severity="change.severity" />
      <div>
        <Says :says="says" />
        <code v-if="says.detail" class="detail">{{ says.detail }}</code>
        <p class="places">
          <a v-for="p in places" :key="p.id" :href="`#${p.id}`" :title="p.step.request" @click.prevent="$emit('show', p.id)">{{ several ? `${p.step.scenario} ${p.step.step}` : m.request(p.step.step) }}</a>
          <span v-if="more">{{ m.more(more) }}</span>
          <button type="button" class="quiet-button" @click="$emit('accept', change.findings)">{{ live ? m.live.accept : m.copyAccept }}</button>
        </p>
      </div>
      <FromTo :says="says" />
    </li>
  </ol>
</template>
