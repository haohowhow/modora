import { describe, expect, it } from 'vitest'
import { ApiError } from './client'
import { createMockService } from './mockService'

describe('mockService', () => {
  it('supports batch URL import with partial failure and SSRF blocking', async () => {
    const api = createMockService({ persist: false })
    const results = await api.importModulesFromUrls([
      'https://modules.example.com/surge/clean.sgmodule',
      'http://plain.example.com/insecure.sgmodule',
      'https://127.0.0.1/secret.sgmodule',
      'https://modules.example.com/error-page.html',
    ])

    expect(results).toHaveLength(4)
    expect(results[0].status).toBe('success')
    expect(results[1].errorCode).toBe('HTTPS_REQUIRED')
    expect(results[2].errorCode).toBe('SSRF_BLOCKED')
    expect(results[3].errorCode).toBe('INVALID_CONTENT_TYPE')
  })

  it('rejects archiving an in-use module with 409 MODULE_IN_USE', async () => {
    const api = createMockService({ persist: false })
    await expect(api.archiveModule('m_a')).rejects.toMatchObject({
      status: 409,
      code: 'MODULE_IN_USE',
    })
  })

  it('preserves explicit empty strings, rejects newlines, and notifies impacted subscriptions', async () => {
    const api = createMockService({ persist: false })

    await expect(
      api.patchModuleArguments('m_a', {
        set: { policy: 'DIRECT\nREJECT' },
        unset: [],
      }),
    ).rejects.toBeInstanceOf(ApiError)

    const res = await api.patchModuleArguments('m_adguard', {
      set: { api_token: '' },
      unset: ['block_policy'],
    })

    expect(res.module.customValues.api_token).toBe('')
    expect('block_policy' in res.module.customValues).toBe(false)
    expect(res.impactedSubscriptions.some((s) => s.id === 'sub_daily')).toBe(true)
  })

  it('enforces If-Match revision on member updates and supports preview -> publish -> rollback', async () => {
    const api = createMockService({ persist: false })
    const sub = await api.getSubscription('sub_daily')

    await expect(
      api.updateSubscriptionMembers(sub.id, sub.members, sub.draftRevision + 99),
    ).rejects.toMatchObject({
      status: 412,
      code: 'PRECONDITION_FAILED',
    })

    const preview = await api.createPreview(sub.id)
    expect(preview.blocked).toBe(false)
    expect(preview.risks.length).toBeGreaterThan(0)

    // Without confirming risks, publish is rejected
    await expect(
      api.publishRelease(sub.id, {
        previewId: preview.id,
        expectedInputDigest: preview.inputDigest,
        expectedArtifactDigest: preview.artifactDigest,
        confirmedRiskIds: [],
        idempotencyKey: 'idem_missing_risk',
      }),
    ).rejects.toMatchObject({
      status: 422,
      code: 'RISK_CONFIRMATION_REQUIRED',
    })

    const published = await api.publishRelease(sub.id, {
      previewId: preview.id,
      expectedInputDigest: preview.inputDigest,
      expectedArtifactDigest: preview.artifactDigest,
      confirmedRiskIds: preview.risks.map((r) => r.id),
      idempotencyKey: 'idem_ok_1',
    })
    expect(published.skippedDuplicate).toBe(false)
    expect(published.release?.seq).toBe(3)
    expect(published.subscription.hasPendingDraft).toBe(false)

    // Modify draft after publish, then rollback to #1 and verify draft is preserved & auto-publish paused
    const updatedSub = await api.updateSubscriptionMembers(
      sub.id,
      published.subscription.members.slice(0, 3),
      published.subscription.draftRevision,
    )
    expect(updatedSub.hasPendingDraft).toBe(true)

    const rolled = await api.rollbackSubscription(sub.id, 'rel_daily_1')
    expect(rolled.release.seq).toBe(4)
    expect(rolled.release.rollbackFromSeq).toBe(1)
    expect(rolled.subscription.autoPublishPolicy).toBe('paused')
    expect(rolled.subscription.members).toHaveLength(3)
    expect(rolled.subscription.hasPendingDraft).toBe(true)
  })

  it('masks rotated subscription tokens and returns one-time full URL', async () => {
    const api = createMockService({ persist: false })
    const rotated = await api.rotateSubscriptionToken('sub_daily')
    expect(rotated.oneTimeDownloadUrl).toContain('/sub/sub_tok_')
    expect(rotated.oneTimeDownloadUrl).toContain('/daily.sgmodule')
    expect(rotated.subscription.tokenMask).toContain('••••')
  })

  it('supports mock unattended mode, overrides, script locks, and notifications', async () => {
    const api = createMockService({ persist: false })
    await expect(api.triggerUnattendedRun()).rejects.toMatchObject({ status: 409 })
    expect((await api.setUnattendedEnabled(true)).direct_update).toBe(false)
    await api.setUnattendedEnabled(true, true)
    expect((await api.setUnattendedEnabled(true)).direct_update).toBe(true)
    expect((await api.triggerUnattendedRun()).status).toBe('completed')

    const sub = await api.getSubscription('sub_daily')
    const updated = await api.updateSubscriptionOverrides(
      sub.id,
      [{ id: 'ov1', enabled: true, section: 'Rule', action: 'append', value: 'DOMAIN,ov.com,DIRECT' }],
      sub.draftRevision,
    )
    expect(updated.overrides).toHaveLength(1)

    const lock = await api.lockSubscriptionScript(sub.id, {
      scriptName: 'demo',
      originalUrl: 'https://cdn.example.com/demo.js',
    })
    expect(Array.isArray(lock)).toBe(false)
    expect((await api.listSubscriptionScripts(sub.id))).toHaveLength(1)

    const notif = await api.updateNotificationConfig({
      enabled: true,
      barkUrl: 'https://api.day.app/demo-key',
      events: ['publish'],
    })
    expect(notif.barkConfigured).toBe(true)
    expect((await api.testNotification())[0].success).toBe(true)
  })
})
