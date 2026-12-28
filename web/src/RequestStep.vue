<script setup lang="ts">
import { computed, ref } from 'vue'
import FromTo from './FromTo.vue'
import SeverityMark from './SeverityMark.vue'
import StatementRow from './StatementRow.vue'
import { messages as m } from './messages'
import { rowBlocks, type Request } from './model'
import { isResponse, phrase } from './phrase'

const props = defineProps<{ request: Request }>()
const open = ref(false)

const { step, findings } = props.request
const says = findings.map((f) => ({ f, says: phrase(f) }))
// Work after the response is listed after it.
const early = step.rows.filter((r) => !r.late)
const late = step.rows.filter((r) => r.late)
const groups = computed(() =>
  [early, late].map((rows) => (open.value ? rows.map((row) => ({ folded: false as const, row })) : rowBlocks(rows))),
)
const canFold = [early, late].some((rows) => rowBlocks(rows).some((b) => b.folded))
const otherStatus = step.base !== step.head
const otherResponse = findings.some(isResponse)

function toggle() {
  if (canFold) open.value = !open.value
}
</script>

<template>
  <article :id="request.id" class="request" data-stop tabindex="-1" @keydown.enter.self="toggle">
    <div class="rail" aria-hidden="true">
      <svg v-for="end in ['top', 'bottom']" :key="end" :class="end" viewBox="0 0 100 30" preserveAspectRatio="none">
        <path class="old" d="M46 0C46 15 0 15 0 30" /><path class="new" d="M54 0C54 15 100 15 100 30" />
      </svg>
      <i class="old" /><i class="new" />
    </div>
    <span class="number" aria-hidden="true">{{ step.step }}</span>
    <h3>{{ step.request }}</h3>
    <ul class="findings">
      <li v-for="s in says" :key="s.f.id">
        <SeverityMark :severity="s.f.severity" />
        <p>
          <span><b v-if="s.says.subject">{{ s.says.subject }}</b> {{ s.says.text }}</span>
          <FromTo :says="s.says" />
          <span v-if="s.f.count > 1" class="count">{{ m.times(s.f.count) }}</span>
        </p>
      </li>
    </ul>
    <ul class="events">
      <template v-for="(group, g) in groups" :key="g">
        <li v-if="g === 1" class="event response" :class="{ differs: otherResponse }">
          <span class="mark" :class="otherResponse ? 'values' : 'same'" aria-hidden="true"><i class="old" /><i class="new" /></span>
          <span>{{ m.response }}</span>
          <FromTo v-if="otherStatus" :says="{ text: '', from: step.base, to: step.head || m.notReached }" />
          <span v-else>{{ step.base }}</span>
          <span v-if="!otherStatus && otherResponse">{{ m.bodyDiffers }}</span>
        </li>
        <template v-for="(b, i) in group" :key="i">
          <li v-if="b.folded" class="event folded">
            <span class="mark folded" aria-hidden="true"><i class="old" /><i class="new" /></span>
            <button type="button" class="unfold" @click="toggle">{{ m.sameStatements(b.rows.length) }}</button>
          </li>
          <StatementRow v-else :row="b.row" />
        </template>
      </template>
      <li v-if="open" class="event folded"><button type="button" class="unfold" @click="toggle">{{ m.fold }}</button></li>
    </ul>
  </article>
</template>
