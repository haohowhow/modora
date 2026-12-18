import { onMounted, onUnmounted, ref } from 'vue'

export function useBreakpoint(maxWidthPx = 960) {
  const isMobile = ref(false)
  let mql: MediaQueryList | null = null

  const update = () => {
    if (mql) {
      isMobile.value = mql.matches
    } else if (typeof window !== 'undefined') {
      isMobile.value = window.innerWidth < maxWidthPx
    }
  }

  onMounted(() => {
    if (typeof window === 'undefined') return
    if (typeof window.matchMedia === 'function') {
      mql = window.matchMedia(`(max-width: ${maxWidthPx - 1}px)`)
      update()
      mql.addEventListener('change', update)
    } else {
      update()
      window.addEventListener('resize', update)
    }
  })

  onUnmounted(() => {
    if (mql) {
      mql.removeEventListener('change', update)
    } else if (typeof window !== 'undefined') {
      window.removeEventListener('resize', update)
    }
  })

  return { isMobile }
}
