import { onMounted, onUnmounted } from 'vue'

// Changes and requests are stops for j and k, in the order of the page. The
// browser's focus is the cursor, so Tab and screen readers agree with it.
const stops = () => [...document.querySelectorAll<HTMLElement>('[data-stop]')]

let last: HTMLElement | null = null

function current(): HTMLElement | null {
  const now = document.activeElement?.closest<HTMLElement>('[data-stop]')
  return now ?? (last?.isConnected ? last : null)
}

export function goTo(el: HTMLElement | null, block: ScrollLogicalPosition = 'nearest') {
  if (!el) return
  last = el
  el.focus({ preventScroll: true })
  el.scrollIntoView({ block })
}

function move(by: number) {
  const all = stops()
  const now = current()
  const i = now ? all.indexOf(now) + by : 0
  goTo(all[Math.min(Math.max(i, 0), all.length - 1)] ?? null)
}

export function useKeyboard(actions: { search(): void; help(): void; accept(stop: HTMLElement): void }) {
  const onKey = (e: KeyboardEvent) => {
    if (e.ctrlKey || e.metaKey || e.altKey || document.querySelector('dialog[open]')) return
    const target = e.target as HTMLElement
    if (target.matches('input, select, textarea')) {
      if (e.key === 'Escape') target.blur()
      return
    }
    const stop = current()
    switch (e.key) {
      case 'j':
        move(1)
        break
      case 'k':
        move(-1)
        break
      case '/':
        actions.search()
        break
      case '?':
        actions.help()
        break
      case 'a':
        if (!stop) return
        actions.accept(stop)
        break
      default:
        return
    }
    e.preventDefault()
  }
  onMounted(() => addEventListener('keydown', onKey))
  onUnmounted(() => removeEventListener('keydown', onKey))
}
