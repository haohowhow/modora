import { expect, test } from '@playwright/test'
import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import crypto from 'node:crypto'
import fs from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'

const repoRoot = path.resolve(import.meta.dirname, '..', '..')
const binPath = path.join(repoRoot, 'bin', 'modora')
const fixtureA = fs.readFileSync(path.join(repoRoot, 'testdata', 'inputs', 'a.sgmodule'), 'utf8')
const fixtureB = fs.readFileSync(path.join(repoRoot, 'testdata', 'inputs', 'b.sgmodule'), 'utf8')
const goldenDaily = fs.readFileSync(path.join(repoRoot, 'testdata', 'golden', 'daily.sgmodule'), 'utf8')
const adminPassword = 'e2e-admin-password-123'

async function findFreePort(): Promise<number> {
  return await new Promise((resolve, reject) => {
    const srv = net.createServer()
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address()
      if (!addr || typeof addr === 'string') {
        srv.close()
        reject(new Error('failed to allocate port'))
        return
      }
      const { port } = addr
      srv.close(() => resolve(port))
    })
    srv.on('error', reject)
  })
}

async function waitForReady(baseUrl: string, timeoutMs = 15_000): Promise<void> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    try {
      const res = await fetch(`${baseUrl}/readyz`)
      if (res.ok) return
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 200))
  }
  throw new Error(`Modora server did not become ready at ${baseUrl}`)
}

test.describe('Modora full-stack E2E (real bin/modora + embedded web UI)', () => {
  let tmpDir = ''
  let baseUrl = ''
  let publicUrl = ''
  let serverProc: ChildProcess | null = null
  let serverLog = ''

  test.beforeAll(async () => {
    if (!fs.existsSync(binPath)) {
      throw new Error(`Missing compiled binary at ${binPath}; run make build first.`)
    }
    tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'modora-e2e-'))
    const keyFile = path.join(tmpDir, 'master.key')
    fs.writeFileSync(keyFile, crypto.randomBytes(32).toString('hex') + '\n', { mode: 0o600 })
    const dbPath = path.join(tmpDir, 'modora.db')
    const port = await findFreePort()
    baseUrl = `http://127.0.0.1:${port}`
    publicUrl = 'https://modora.e2e.test'

    const env = {
      ...process.env,
      MODORA_LISTEN: `127.0.0.1:${port}`,
      MODORA_DB: dbPath,
      MODORA_KEY_FILE: keyFile,
      // The browser talks to the local HTTP listener, while the configured
      // public origin must still model the HTTPS URL used in production.
      MODORA_PUBLIC_URL: publicUrl,
      MODORA_ADMIN_PASSWORD: adminPassword,
      MODORA_CHECK_INTERVAL: '6h',
      MODORA_UNATTENDED: '0',
    }

    const migrateRes = spawnSync(binPath, ['migrate'], { env, encoding: 'utf8' })
    if (migrateRes.status !== 0) {
      throw new Error(`migrate failed: ${migrateRes.stderr || migrateRes.stdout}`)
    }
    const initRes = spawnSync(binPath, ['admin', 'init'], { env, encoding: 'utf8' })
    if (initRes.status !== 0) {
      throw new Error(`admin init failed: ${initRes.stderr || initRes.stdout}`)
    }

    serverProc = spawn(binPath, ['serve'], { env, stdio: ['ignore', 'pipe', 'pipe'] })
    serverProc.stdout?.on('data', (d) => { serverLog += String(d) })
    serverProc.stderr?.on('data', (d) => { serverLog += String(d) })
    await waitForReady(baseUrl)
  })

  test.afterAll(async () => {
    if (serverProc && serverProc.exitCode === null) {
      serverProc.kill('SIGTERM')
      await new Promise((resolve) => {
        const timer = setTimeout(() => {
          serverProc?.kill('SIGKILL')
          resolve(undefined)
        }, 5_000)
        serverProc?.once('exit', () => {
          clearTimeout(timer)
          resolve(undefined)
        })
      })
    }
    if (tmpDir && fs.existsSync(tmpDir)) {
      fs.rmSync(tmpDir, { recursive: true, force: true })
    }
  })

  test('desktop end-to-end: login, import, args, golden publish, download/304, diagnostic jump, override, archive guard, rollback, unattended, notifications, and MCP', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 })
    const consoleErrors: string[] = []
    page.on('pageerror', (err) => consoleErrors.push(err.message))

    await page.goto(baseUrl)
    await expect(page.getByText('欢迎使用 Modora')).toBeVisible()

    // Wrong password rejected.
    await page.getByPlaceholder('请输入管理员密码').fill('wrong-pass')
    await page.getByRole('button', { name: '进入控制台' }).click()
    await expect(page.getByText('管理员密码不正确').first()).toBeVisible()

    // Correct password succeeds.
    await page.getByPlaceholder('请输入管理员密码').fill(adminPassword)
    await page.getByRole('button', { name: '进入控制台' }).click()
    await expect(page.getByRole('heading', { name: '欢迎回来' })).toBeVisible()
    await expect(page.getByText('后端在线').first()).toBeVisible()

    // Batch URL import shows per-line SSRF / HTTP errors.
    await page.getByRole('button', { name: '导入模块' }).first().click()
    const urlInput = page.locator('textarea').first()
    await urlInput.fill('http://insecure.example.com/plain.sgmodule\nhttps://127.0.0.1/local.sgmodule')
    await page.getByRole('button', { name: '开始导入' }).click()
    await expect(page.getByText('导入失败').first()).toBeVisible()

    // Import Module A via pasted text.
    await page.locator('.n-modal .n-tabs-tab', { hasText: '粘贴文本' }).click()
    await page.getByPlaceholder('例如：去广告规则').fill('A')
    await page.getByPlaceholder(/#!name=我的模块/).fill(fixtureA)
    await page.locator('.n-modal').getByRole('button', { name: '导入模块' }).click()
    await expect(page.getByRole('heading', { name: 'A' })).toBeVisible()

    // Set A's policy argument to REJECT and save.
    const policyInput = page.locator('input[placeholder*="默认：DIRECT"]').first()
    await policyInput.fill('REJECT')
    await page.getByRole('button', { name: '保存参数' }).click()
    await expect(page.getByText('参数已保存').first()).toBeVisible()

    // Import Module B via pasted text.
    await page.locator('header').getByRole('button', { name: '导入模块' }).click()
    await page.locator('.n-modal .n-tabs-tab', { hasText: '粘贴文本' }).click()
    await page.getByPlaceholder('例如：去广告规则').fill('B')
    await page.getByPlaceholder(/#!name=我的模块/).fill(fixtureB)
    await page.locator('.n-modal').getByRole('button', { name: '导入模块' }).click()
    await expect(page.getByRole('heading', { name: 'B' })).toBeVisible()

    // Create subscription "Modora Daily" and capture one-time download URL.
    await page.getByText('我的订阅').first().click()
    await page.getByRole('button', { name: '新建订阅' }).click()
    await page.getByPlaceholder('例如：日常使用').fill('Modora Daily')
    await page.getByPlaceholder('例如：my-iphone').fill('daily')
    await page.getByRole('button', { name: '创建并获取链接' }).click()
    await expect(page.getByText('请立即复制保存')).toBeVisible()
    const subUrlText = (await page.locator('.n-modal .mono').last().innerText()).trim()
    const subFetchUrl = (url: string) => url.replace(publicUrl, baseUrl)
    expect(subUrlText).toContain('/sub/')
    expect(subUrlText).toContain('/daily.sgmodule')
    await page.getByRole('button', { name: '我已保存，关闭' }).click()

    // Add A and B, reorder and restore A->B, save draft.
    await page.getByRole('button', { name: '添加模块' }).click()
    const addDialog = page.locator('.n-modal').last()
    await addDialog.locator('.modora-surface-card', { hasText: /^A/ }).getByRole('button', { name: '加入' }).click()
    await page.getByRole('button', { name: '添加模块' }).click()
    await page.locator('.n-modal').last().locator('.modora-surface-card', { hasText: /^B/ }).getByRole('button', { name: '加入' }).click()
    // Verify order swap and restore using up/down buttons.
    await page.locator('.modora-member-row').nth(1).locator('button[title="上移"]').click()
    await expect(page.locator('.modora-member-row').nth(0)).toContainText('B')
    await page.locator('.modora-member-row').nth(0).locator('button[title="下移"]').click()
    await expect(page.locator('.modora-member-row').nth(0)).toContainText('A')
    await page.getByRole('button', { name: '保存草稿' }).click()
    await expect(page.getByText('模块顺序已保存').first()).toBeVisible()

    // Preview matches golden fixture byte-for-byte & publish Release #1.
    await page.locator('.n-tabs-tab', { hasText: '检查并发布' }).click()
    await expect(page.getByText('检查通过').first()).toBeVisible()
    await page.locator('.n-tabs-tab', { hasText: '查看完整模块文件' }).click()
    await expect(page.getByText('DOMAIN,a.example.com,REJECT')).toBeVisible()
    await expect(page.getByText('hostname = %APPEND% a.example.com, b.example.com')).toBeVisible()
    await page.getByRole('button', { name: '发布到线上' }).click()
    await expect(page.getByText('已发布第 1 版').first()).toBeVisible()

    // Direct /sub download without session cookies returns exact golden fixture + ETag + 304.
    const dl1 = await fetch(subFetchUrl(subUrlText))
    expect(dl1.status).toBe(200)
    expect(await dl1.text()).toBe(goldenDaily)
    const etag = dl1.headers.get('etag')
    expect(etag).toBeTruthy()
    expect(dl1.headers.get('cache-control')).toContain('private')
    const dl304 = await fetch(subFetchUrl(subUrlText), { headers: { 'If-None-Match': etag! } })
    expect(dl304.status).toBe(304)

    // Token must NOT leak in server logs.
    const rawSubToken = new URL(subUrlText).pathname.split('/')[2]
    expect(serverLog).not.toContain(rawSubToken)

    // Local override append rule -> preview shows 1 次命中.
    await page.locator('.n-tabs-tab', { hasText: '本地覆写' }).click()
    await page.getByRole('button', { name: '新增覆写规则' }).click()
    await page.getByPlaceholder(/要追加的配置行/).fill('DOMAIN,ov-e2e.example.com,DIRECT')
    await page.getByPlaceholder(/备注说明/).fill('E2E override')
    await page.getByRole('button', { name: '保存覆写' }).click()
    await expect(page.getByText('本地覆写已保存').first()).toBeVisible()
    await page.locator('.n-tabs-tab', { hasText: '检查并发布' }).click()
    await expect(page.getByText('本地覆写命中统计')).toBeVisible()
    await expect(page.getByText('1 次命中')).toBeVisible()

    // Remove local override so next publish stays clean.
    await page.locator('.n-tabs-tab', { hasText: '本地覆写' }).click()
    await page.getByRole('button', { name: '删除' }).click()
    await page.getByRole('button', { name: '保存覆写' }).click()
    await expect(page.getByText('本地覆写已保存').first()).toBeVisible()

    // Archive guard 409 modal when attempting to delete referenced module A.
    await page.getByText('模块库').first().click()
    const rowA = page.locator('tbody tr', { hasText: /^A/ }).first()
    await rowA.getByRole('button', { name: '删除' }).click()
    await expect(page.getByText('暂时不能删除')).toBeVisible()
    await expect(page.locator('.n-modal').getByText('Modora Daily')).toBeVisible()
    await page.locator('.n-modal .n-base-close').first().click()

    // Import broken module with undeclared placeholder {{{Policy}}}, add to subscription, verify blocking diagnostic & line jump.
    await page.locator('header').getByRole('button', { name: '导入模块' }).click()
    await page.locator('.n-modal .n-tabs-tab', { hasText: '粘贴文本' }).click()
    await page.getByPlaceholder('例如：去广告规则').fill('Broken')
    await page.getByPlaceholder(/#!name=我的模块/).fill('#!name=Broken\n#!arguments=policy:DIRECT\n[Rule]\nDOMAIN,bad.example.com,{{{Policy}}}\n')
    await page.locator('.n-modal').getByRole('button', { name: '导入模块' }).click()
    await expect(page.getByRole('heading', { name: 'Broken' })).toBeVisible()

    await page.getByText('我的订阅').first().click()
    await page.locator('.n-tabs-tab', { hasText: '包含的模块' }).click()
    await page.getByRole('button', { name: '添加模块' }).click()
    await page.locator('.n-modal').last().locator('.modora-surface-card', { hasText: 'Broken' }).getByRole('button', { name: '加入' }).click()
    await page.getByRole('button', { name: '保存草稿' }).click()
    await expect(page.getByText('模块顺序已保存').first()).toBeVisible()

    await page.locator('.n-tabs-tab', { hasText: '检查并发布' }).click()
    await expect(page.getByText('暂时无法发布').first()).toBeVisible()
    await page.getByRole('button', { name: /看源码第 4 行/ }).first().click()
    await expect(page.getByRole('heading', { name: 'Broken' })).toBeVisible()
    await expect(page.getByText('DOMAIN,bad.example.com,{{{Policy}}}')).toBeVisible()

    // Remove Broken and A from subscription -> publish Release #2 -> rollback to Release #1 -> verify Release #3 restores golden bytes.
    await page.getByText('我的订阅').first().click()
    await page.locator('.n-tabs-tab', { hasText: '包含的模块' }).click()
    await page.locator('.modora-member-row', { hasText: 'Broken' }).getByRole('button', { name: '移出' }).click()
    await page.locator('.modora-member-row').filter({ has: page.getByRole('button', { name: 'A', exact: true }) }).getByRole('button', { name: '移出' }).click()
    await page.getByRole('button', { name: '保存草稿' }).click()
    await expect(page.getByText('模块顺序已保存').first()).toBeVisible()

    await page.locator('.n-tabs-tab', { hasText: '检查并发布' }).click()
    await expect(page.getByText('检查通过').first()).toBeVisible()
    await page.getByRole('button', { name: '发布到线上' }).click()
    await expect(page.getByText('已发布第 2 版').first()).toBeVisible()

    const dl2 = await fetch(subFetchUrl(subUrlText))
    expect(await dl2.text()).not.toContain('a.example.com')

    await page.locator('tbody tr', { hasText: '第 1 版' }).getByRole('button', { name: '恢复到此版本' }).click()
    await page.getByRole('button', { name: '确认恢复到此版本' }).click()
    await expect(page.getByText('已恢复到第 1 版').first()).toBeVisible()
    const dl3 = await fetch(subFetchUrl(subUrlText))
    expect(await dl3.text()).toBe(goldenDaily)

    // System View: unattended toggle + manual run + notifications + API token + HTTP MCP call + live /readyz.
    await page.getByText('设置').first().click()
    await expect(page.locator('.n-tabs-tab', { hasText: '无人值守' })).toBeVisible()
    await page.locator('.n-card-header__extra .n-switch').first().click()
    await expect(page.getByText('已开启无人值守模式').first()).toBeVisible()
    await page.getByRole('button', { name: '立即巡检一次' }).click()
    await expect(page.getByText('巡检完成').first()).toBeVisible()
    await page.getByRole('button', { name: '查看决策详情' }).first().click()
    await expect(page.getByText(/巡检决策详情/)).toBeVisible()
    await page.locator('.n-modal .n-base-close').first().click()

    await page.locator('.n-tabs-tab', { hasText: '通知推送' }).click()
    await page.getByPlaceholder('https://api.day.app/你的DeviceKey').fill('https://api.day.app/e2e-bark-key')
    await page.getByRole('button', { name: '保存通知配置' }).click()
    await expect(page.getByText('通知推送配置已加密保存').first()).toBeVisible()

    await page.locator('.n-tabs-tab', { hasText: '自动化密钥' }).click()
    await page.getByRole('button', { name: '生成新密钥' }).click()
    await page.getByPlaceholder('例如：AI 助手专用').fill('e2e-reader')
    await page.getByText('导入模块、改参数、调顺序（存为草稿）').click() // uncheck write_draft -> read-only
    await page.locator('.n-modal').getByRole('button', { name: '生成密钥' }).click()
    await expect(page.getByText('请立即复制保存')).toBeVisible()
    const apiToken = (await page.locator('.n-modal .mono').last().innerText()).trim()
    await page.getByRole('button', { name: '我已保存，关闭' }).click()

    const mcpList = await fetch(`${baseUrl}/api/v1/mcp`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${apiToken}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'list_modules', arguments: {} } }),
    })
    expect(mcpList.status).toBe(200)
    expect(await mcpList.text()).toContain('Broken')

    const mcpDenied = await fetch(`${baseUrl}/api/v1/mcp`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${apiToken}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'publish', arguments: { subscription_id: 'x', preview_id: 'y', expected_input_digest: 'a', expected_artifact_digest: 'b' } } }),
    })
    expect(mcpDenied.status).toBe(200)
    expect(await mcpDenied.text()).toContain('FORBIDDEN')

    await page.locator('.n-tabs-tab', { hasText: '服务与连接' }).click()
    await expect(page.getByText('是（单二进制）')).toBeVisible()
    await expect(page.getByText('已配置且校验通过')).toBeVisible()

    expect(consoleErrors).toEqual([])
  })

  test('mobile viewports use bottom navigation, cards, and clean layout', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(baseUrl)
    await page.getByPlaceholder('请输入管理员密码').fill(adminPassword)
    await page.getByRole('button', { name: '进入控制台' }).click()
    await expect(page.getByRole('heading', { name: '欢迎回来' })).toBeVisible()

    // Use the fixed mobile bottom navigation and check Modules card layout.
    const bottomNav = page.getByRole('navigation', { name: '主导航' })
    await expect(bottomNav).toBeVisible()
    await bottomNav.getByRole('button', { name: '模块库' }).click()
    await expect(page.getByRole('heading', { name: '模块库' })).toBeVisible()
    const modOverflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    expect(modOverflow).toBeLessThanOrEqual(4)

    // Navigate via bottom navigation to Subscriptions and inspect cards.
    await bottomNav.getByRole('button', { name: '我的订阅' }).click()
    await expect(page.locator('.n-tabs-tab', { hasText: '包含的模块' })).toBeVisible()
    await expect(page.locator('.modora-member-row').first()).toBeVisible()

    await page.locator('.n-tabs-tab', { hasText: '检查并发布' }).click()
    await expect(page.getByText('检查通过').first()).toBeVisible()
    const pubOverflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    expect(pubOverflow).toBeLessThanOrEqual(4)

    await page.locator('.n-tabs-tab', { hasText: '历史版本' }).click()
    await expect(page.getByText('第 1 版').first()).toBeVisible()
    const relOverflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    expect(relOverflow).toBeLessThanOrEqual(4)

    for (const viewport of [{ width: 430, height: 932 }, { width: 768, height: 1024 }]) {
      await page.setViewportSize(viewport)
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      expect(overflow).toBeLessThanOrEqual(4)
      await expect(page.getByRole('navigation', { name: '主导航' })).toBeVisible()
    }

    await page.setViewportSize({ width: 390, height: 844 })
    await bottomNav.getByRole('button', { name: '设置' }).click()
    await expect(page.getByRole('heading', { name: '设置' })).toBeVisible()
    const shellMetrics = await page.evaluate(() => {
      const header = document.querySelector('.modora-topbar')?.getBoundingClientRect()
      const main = document.querySelector('.modora-main-content')?.getBoundingClientRect()
      return {
        overflow: document.documentElement.scrollWidth - window.innerWidth,
        headerHeight: header?.height ?? 0,
        mainTop: main?.top ?? 0,
      }
    })
    expect(shellMetrics.overflow).toBeLessThanOrEqual(4)
    expect(shellMetrics.headerHeight).toBeLessThanOrEqual(76)
    expect(shellMetrics.mainTop).toBeGreaterThanOrEqual(shellMetrics.headerHeight)
  })

  test('module library uses #!name and parameter page renders decoded docs, quick picks, and line popover cleanly', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 })
    const consoleErrors: string[] = []
    page.on('pageerror', (err) => consoleErrors.push(err.message))

    await page.goto(baseUrl)
    await page.getByPlaceholder('请输入管理员密码').fill(adminPassword)
    await page.getByRole('button', { name: '进入控制台' }).click()
    await expect(page.getByRole('heading', { name: '欢迎回来' })).toBeVisible()

    const scriptLines = Array.from(
      { length: 16 },
      (_, idx) =>
        `s_${idx + 1} = type=http-response,script-path=https://example.com/${idx + 1}.js,argument="s={{{Splash}}}&f={{{Feed.AD}}}&l={{{LogLevel}}}"`,
    ).join('\n')
    const rawContent = [
      '#!name=📺 BiliBili: 🛡️ ADBlock',
      '#!desc=哔哩哔哩：去广告\\n自定义去除界面元素',
      '#!arguments=Splash:true,Feed.AD:true,LogLevel:WARN',
      '#!arguments-desc=Splash: [开屏] 去除广告\\n是否启用此处修改\\n\\nFeed.AD: [推荐] 去除广告\\n是否启用此处修改\\n\\nLogLevel: [调试] 日志等级\\n├ WARN: 警告\\n└ DEBUG: 调试',
      '[Script]',
      scriptLines,
    ].join('\n')

    const importStatus = await page.evaluate(async (raw) => {
      const csrfCookie = document.cookie
        .split(';')
        .map((s) => s.trim())
        .find((s) => s.startsWith('modora_csrf='))
      const csrf = csrfCookie ? decodeURIComponent(csrfCookie.slice('modora_csrf='.length)) : ''
      const res = await fetch('/api/v1/modules', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': csrf,
        },
        body: JSON.stringify({
          kind: 'file',
          alias: 'bilibili-adblock-2',
          sourceLabel: 'bilibili-adblock-2.sgmodule',
          rawContent: raw,
        }),
      })
      return res.status
    }, rawContent)
    expect(importStatus).toBe(201)

    await page.reload()
    await expect(page.getByRole('heading', { name: '欢迎回来' })).toBeVisible()
    await page.getByText('模块库').first().click()
    await expect(page.getByRole('heading', { name: '模块库' })).toBeVisible()

    const biliBtn = page.getByRole('button', { name: '📺 BiliBili: 🛡️ ADBlock' })
    await expect(biliBtn).toBeVisible()
    const biliRow = page.locator('tbody tr', { hasText: '📺 BiliBili: 🛡️ ADBlock' }).first()
    await expect(biliRow).not.toContainText('\\n')
    await expect(biliRow.getByText('bilibili-adblock-2', { exact: true })).toHaveCount(0)

    await biliBtn.click()
    await expect(page.getByRole('heading', { name: '📺 BiliBili: 🛡️ ADBlock' })).toBeVisible()
    const argsPane = page.locator('.n-tab-pane').first()
    await expect(argsPane).not.toContainText('\\n')
    await expect(argsPane.getByText('[开屏] 去除广告')).toBeVisible()
    await expect(argsPane.getByText('[推荐] 去除广告')).toBeVisible()
    await expect(argsPane.getByText('Feed.AD', { exact: true })).toBeVisible()

    const splashLabel = argsPane.locator('.modora-arg-name', { hasText: 'Splash' }).first()
    const splashBox = await splashLabel.boundingBox()
    expect(splashBox).not.toBeNull()
    expect(splashBox!.width).toBeGreaterThan(30)
    expect(splashBox!.height).toBeLessThan(40)

    const refTrigger = argsPane.getByRole('button', { name: /引用 16 处（第 6–21 行）/ }).first()
    await expect(refTrigger).toBeVisible()
    await refTrigger.click()
    await page.locator('.n-popover').getByRole('button', { name: '第 6 行' }).click()
    await expect(page.getByText('模块原始文件')).toBeVisible()

    await page.locator('.n-tabs-tab', { hasText: '参数设置' }).click()
    const logLevelCard = argsPane.locator('.n-card', { hasText: 'LogLevel' }).first()
    await logLevelCard.getByRole('button', { name: 'DEBUG', exact: true }).click()
    await page.getByRole('button', { name: '保存参数' }).click()
    await expect(page.getByText('参数已保存').first()).toBeVisible()

    expect(consoleErrors).toEqual([])
  })
})
