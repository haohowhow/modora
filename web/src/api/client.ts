export interface BackendMeta {
  name: string
  version: string
  commit: string
  build_time: string
  schema_version: string
  webui_embedded: boolean
}

export async function fetchBackendMeta(fetcher: typeof fetch = fetch): Promise<BackendMeta> {
  const res = await fetcher('/api/v1/meta', {
    headers: {
      Accept: 'application/json',
    },
  })
  if (!res.ok) {
    throw new Error(`failed to load backend meta: HTTP ${res.status}`)
  }
  return (await res.json()) as BackendMeta
}
