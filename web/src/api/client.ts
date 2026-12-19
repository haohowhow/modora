import type { ReadyzStatus } from '../types/domain'

export interface BackendMeta {
  name: string
  version: string
  commit: string
  build_time: string
  schema_version: string
  webui_embedded: boolean
}

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly requestId?: string
  readonly details?: Record<string, unknown>

  constructor(
    status: number,
    code: string,
    message: string,
    requestId?: string,
    details?: Record<string, unknown>,
  ) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.requestId = requestId
    this.details = details
  }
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

export async function fetchBackendReadyz(fetcher: typeof fetch = fetch): Promise<ReadyzStatus> {
  const res = await fetcher('/readyz', {
    headers: {
      Accept: 'application/json',
    },
  })
  return (await res.json()) as ReadyzStatus
}
