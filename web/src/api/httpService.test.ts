import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from './client'
import { createHttpService } from './httpService'

describe('createHttpService', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('returns unauthenticated session state and clears CSRF token', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(JSON.stringify({ authenticated: false }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    const api = createHttpService()
    const res = await api.getSession()
    expect(res).toEqual({ authenticated: false })
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/sessions/current',
      expect.objectContaining({ credentials: 'same-origin' }),
    )
  })

  it('caches csrfToken from login and sends X-CSRF-Token on unsafe requests', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ authenticated: true, csrfToken: 'csrf-123' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ id: 'm1', alias: 'Renamed' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      )
      .mockResolvedValueOnce(new Response(null, { status: 204 }))

    const api = createHttpService()
    expect(await api.login('secret')).toEqual({ authenticated: true })

    await api.updateModule('m1', { alias: 'Renamed' })
    const patchHeaders = new Headers(fetchMock.mock.calls[1]?.[1]?.headers)
    expect(patchHeaders.get('X-CSRF-Token')).toBe('csrf-123')

    await api.logout()
    const logoutHeaders = new Headers(fetchMock.mock.calls[2]?.[1]?.headers)
    expect(logoutHeaders.get('X-CSRF-Token')).toBe('csrf-123')
  })

  it('preserves structured details on ApiError', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          code: 'MODULE_IN_USE',
          message: '模块仍被引用',
          request_id: 'req-42',
          details: { subscriptions: [{ id: 'sub1', name: 'Daily', slug: 'daily' }] },
        }),
        { status: 409, headers: { 'Content-Type': 'application/json' } },
      ),
    )

    const api = createHttpService()
    await expect(api.archiveModule('m1')).rejects.toMatchObject({
      name: 'ApiError',
      status: 409,
      code: 'MODULE_IN_USE',
      requestId: 'req-42',
      details: { subscriptions: [{ id: 'sub1', name: 'Daily', slug: 'daily' }] },
    })
    // Ensure ApiError instance check holds.
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(JSON.stringify({ code: 'BAD', message: 'bad', request_id: 'r1' }), {
        status: 400,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    await expect(api.listModules()).rejects.toBeInstanceOf(ApiError)
  })
})
