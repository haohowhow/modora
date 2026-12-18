import { computed, onMounted, onUnmounted, ref } from 'vue'

export type RouteSection = 'overview' | 'subscriptions' | 'modules' | 'system' | 'login'

export interface ParsedRoute {
  section: RouteSection
  id?: string
  query: Record<string, string>
  raw: string
}

function parseHash(hashValue: string): ParsedRoute {
  const cleaned = hashValue.replace(/^#/, '') || '/overview'
  const [pathPart, queryPart] = cleaned.split('?')
  const segments = pathPart.split('/').filter(Boolean)

  const query: Record<string, string> = {}
  if (queryPart) {
    const params = new URLSearchParams(queryPart)
    params.forEach((value, key) => {
      query[key] = value
    })
  }

  const head = segments[0] || 'overview'
  let section: RouteSection = 'overview'
  if (head === 'subscriptions' || head === 'modules' || head === 'system' || head === 'login') {
    section = head
  }

  return {
    section,
    id: segments[1],
    query,
    raw: cleaned,
  }
}

const currentHash = ref<string>(
  typeof window !== 'undefined' && window.location.hash ? window.location.hash : '#/overview',
)

let listenerBound = false

export function navigateTo(
  path: string,
  query?: Record<string, string | number | undefined>,
): void {
  const normalizedPath = path.startsWith('/') ? path : `/${path}`
  const search = new URLSearchParams()
  if (query) {
    for (const [k, v] of Object.entries(query)) {
      if (v !== undefined && v !== '') {
        search.set(k, String(v))
      }
    }
  }
  const qs = search.toString()
  const targetHash = `#${normalizedPath}${qs ? `?${qs}` : ''}`
  currentHash.value = targetHash
  if (typeof window !== 'undefined' && window.location.hash !== targetHash) {
    window.location.hash = targetHash
  }
}

export function useRouter() {
  const handleHashChange = () => {
    if (typeof window !== 'undefined') {
      currentHash.value = window.location.hash || '#/overview'
    }
  }

  onMounted(() => {
    if (typeof window !== 'undefined' && !listenerBound) {
      window.addEventListener('hashchange', handleHashChange)
      listenerBound = true
    }
  })

  onUnmounted(() => {
    // keep global hash listener shared across app lifecycle
  })

  const route = computed(() => parseHash(currentHash.value))

  return {
    route,
    navigateTo,
  }
}
