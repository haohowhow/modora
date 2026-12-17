import { describe, expect, it, vi } from 'vitest'
import { fetchBackendMeta } from './client'

describe('fetchBackendMeta', () => {
  it('returns parsed metadata from /api/v1/meta', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        name: 'Modora',
        version: '0.1.0-dev',
        commit: 'abc1234',
        build_time: '2026-12-17T00:00:00Z',
        schema_version: '0001_init.sql',
        webui_embedded: false,
      }),
    })

    const meta = await fetchBackendMeta(mockFetch as unknown as typeof fetch)
    expect(meta.name).toBe('Modora')
    expect(meta.version).toBe('0.1.0-dev')
    expect(meta.schema_version).toBe('0001_init.sql')
    expect(mockFetch).toHaveBeenCalledWith('/api/v1/meta', {
      headers: { Accept: 'application/json' },
    })
  })

  it('throws on non-2xx HTTP status', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 503,
    })

    await expect(fetchBackendMeta(mockFetch as unknown as typeof fetch)).rejects.toThrow(
      'HTTP 503',
    )
  })
})
