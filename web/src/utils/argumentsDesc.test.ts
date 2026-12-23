import { describe, expect, it } from 'vitest'
import {
  decodeSurgeText,
  formatSingleLineDesc,
  getQuickOptionsForArg,
  parseArgumentsDesc,
} from './argumentsDesc'

describe('argumentsDesc', () => {
  it('decodes literal Surge escape sequences without corrupting real text', () => {
    expect(decodeSurgeText('')).toBe('')
    expect(decodeSurgeText('第一行\\n第二行\\r\\n\\n\\n第三行\\t缩进\\\\斜杠')).toBe(
      '第一行\n第二行\n\n第三行  缩进\\斜杠',
    )
    expect(formatSingleLineDesc('哔哩哔哩：去广告\\n自定义去除APP内界面元素\\n\\n第三段')).toBe(
      '哔哩哔哩：去广告 · 自定义去除APP内界面元素 · 第三段',
    )
  })

  it('parses BiliBili-style descriptions and tree quick options', () => {
    const rawDesc = [
      'Splash: [开屏] 去除广告',
      '是否启用此处修改',
      '',
      'Feed.AD: [推荐] 去除广告',
      '是否启用此处修改',
      '',
      'Storage: [储存] 配置类型',
      '├ Argument: 优先使用 $argument',
      '├ PersistentStore: 优先使用 BoxJS',
      '└ database: 只使用默认配置',
      '',
      'LogLevel: [调试] 日志等级',
      '├ OFF: 🔴 关闭',
      '├ ERROR: ❌ 错误',
      '├ WARN: ⚠️ 警告',
      '├ INFO: ℹ️ 信息',
      '├ DEBUG: 🅱 调试',
      '└ ALL: 全部',
    ].join('\\n')

    const parsed = parseArgumentsDesc(rawDesc, ['Splash', 'Feed.AD', 'Storage', 'LogLevel'])
    expect(parsed.matchedCount).toBe(4)
    expect(parsed.generalNotes).toBe('')
    expect(parsed.byArg.Splash.summary).toBe('[开屏] 去除广告')
    expect(parsed.byArg.Splash.detail).toBe('是否启用此处修改')
    expect(parsed.byArg['Feed.AD'].summary).toBe('[推荐] 去除广告')
    expect(parsed.byArg.Storage.options).toEqual(['Argument', 'PersistentStore', 'database'])
    expect(parsed.byArg.LogLevel.options).toEqual(['OFF', 'ERROR', 'WARN', 'INFO', 'DEBUG', 'ALL'])
    expect(
      getQuickOptionsForArg(
        { name: 'Splash', hasDefault: true, defaultValue: 'true', referencedLines: [6], required: false },
        parsed.byArg.Splash,
      ),
    ).toEqual(['true', 'false'])
    expect(
      getQuickOptionsForArg(
        { name: 'LogLevel', hasDefault: true, defaultValue: 'WARN', referencedLines: [6], required: false },
        parsed.byArg.LogLevel,
      ),
    ).toEqual(['OFF', 'ERROR', 'WARN', 'INFO', 'DEBUG', 'ALL'])
  })

  it('parses NetEase-style allowed values and numbered Chinese list items', () => {
    const netease = 'MY: [隐藏底栏]漫游标签\\n\\n可选值: false, true\\n\\nDT: [隐藏底部]笔记标签\\n可选值：false, true'
    const parsedNetease = parseArgumentsDesc(netease, ['MY', 'DT'])
    expect(parsedNetease.matchedCount).toBe(2)
    expect(parsedNetease.byArg.MY.summary).toBe('[隐藏底栏]漫游标签')
    expect(parsedNetease.byArg.MY.options).toEqual(['false', 'true'])
    expect(parsedNetease.byArg.DT.options).toEqual(['false', 'true'])

    const numbered = '说明前导\\n1. 隐藏顶栏推荐：0=保留（默认），1=隐藏\\n2. 热搜改单列：0=双列，1=单列'
    const parsedNum = parseArgumentsDesc(numbered, ['隐藏顶栏推荐', '热搜改单列'])
    expect(parsedNum.generalNotes).toBe('说明前导')
    expect(parsedNum.matchedCount).toBe(2)
    expect(parsedNum.byArg['隐藏顶栏推荐'].summary).toBe('0=保留（默认），1=隐藏')
    expect(parsedNum.byArg['热搜改单列'].summary).toBe('0=双列，1=单列')
  })

  it('keeps unmatched short text in generalNotes and returns no options for non-boolean defaults', () => {
    const parsed = parseArgumentsDesc('域名处理策略', ['other'])
    expect(parsed.matchedCount).toBe(0)
    expect(parsed.generalNotes).toBe('域名处理策略')
    expect(
      getQuickOptionsForArg({
        name: 'other',
        hasDefault: true,
        defaultValue: 'DIRECT',
        referencedLines: [4],
        required: false,
      }),
    ).toEqual([])
  })
})
