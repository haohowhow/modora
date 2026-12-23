import { describe, expect, it } from 'vitest'
import {
  getModuleDisplayName,
  getModuleSecondaryUpstreamName,
  isFilenameAlias,
} from './moduleDisplay'

describe('moduleDisplay', () => {
  it('prefers #!name when alias matches imported filename stem or full filename', () => {
    const stemMod = {
      alias: 'bilibili-adblock-2',
      upstreamName: '📺 BiliBili: 🛡️ ADBlock',
      sourceLabel: 'bilibili-adblock-2.sgmodule',
    }
    expect(isFilenameAlias(stemMod)).toBe(true)
    expect(getModuleDisplayName(stemMod)).toBe('📺 BiliBili: 🛡️ ADBlock')
    expect(getModuleSecondaryUpstreamName(stemMod)).toBe('')

    const fullFileMod = {
      alias: 'weixin.sgmodule',
      upstreamName: '微信合集',
      sourceLabel: '手动上传',
    }
    expect(isFilenameAlias(fullFileMod)).toBe(true)
    expect(getModuleDisplayName(fullFileMod)).toBe('微信合集')

    const urlMod = {
      alias: 'my-mod',
      upstreamName: '远程规则合集',
      sourceLabel: 'https://example.com/modules/my-mod.sgmodule',
      maskedUrl: 'https://example.com/modules/my-mod.sgmodule',
    }
    expect(isFilenameAlias(urlMod)).toBe(true)
    expect(getModuleDisplayName(urlMod)).toBe('远程规则合集')
  })

  it('handles URL-encoded filenames cleanly', () => {
    const mod = {
      alias: '去广告模块',
      upstreamName: '去广告增强版',
      sourceLabel: 'https://example.com/%E5%8E%BB%E5%B9%BF%E5%91%8A%E6%A8%A1%E5%9D%97.sgmodule',
    }
    expect(isFilenameAlias(mod)).toBe(true)
    expect(getModuleDisplayName(mod)).toBe('去广告增强版')
  })

  it('keeps custom renamed and cloned aliases while exposing #!name as secondary', () => {
    const renamed = {
      alias: '我的 B 站',
      upstreamName: '📺 BiliBili: 🛡️ ADBlock',
      sourceLabel: 'bilibili-adblock-2.sgmodule',
    }
    expect(isFilenameAlias(renamed)).toBe(false)
    expect(getModuleDisplayName(renamed)).toBe('我的 B 站')
    expect(getModuleSecondaryUpstreamName(renamed)).toBe('📺 BiliBili: 🛡️ ADBlock')

    const cloned = {
      alias: '📺 BiliBili: 🛡️ ADBlock（副本）',
      upstreamName: '📺 BiliBili: 🛡️ ADBlock',
      sourceLabel: 'bilibili-adblock-2.sgmodule',
    }
    expect(isFilenameAlias(cloned)).toBe(false)
    expect(getModuleDisplayName(cloned)).toBe('📺 BiliBili: 🛡️ ADBlock（副本）')
    expect(getModuleSecondaryUpstreamName(cloned)).toBe('📺 BiliBili: 🛡️ ADBlock')
  })

  it('falls back to alias when #!name is missing or unnamed', () => {
    const mod = {
      alias: 'custom-rules',
      upstreamName: '未命名模块',
      sourceLabel: 'custom-rules.sgmodule',
    }
    expect(getModuleDisplayName(mod)).toBe('custom-rules')
    expect(getModuleSecondaryUpstreamName(mod)).toBe('')
  })
})
