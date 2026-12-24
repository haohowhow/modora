<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NCheckbox,
  NCheckboxGroup,
  NDescriptions,
  NDescriptionsItem,
  NEmpty,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NModal,
  NSpace,
  NSwitch,
  NTabPane,
  NTabs,
  NTag,
  NText,
  useMessage,
} from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import TokenRevealModal from '../components/TokenRevealModal.vue'
import { useModoraStore } from '../composables/useModoraStore'
import { useRouter } from '../composables/useRouter'
import { useBreakpoint } from '../composables/useBreakpoint'
import type {
  ApiTokenScope,
  NotificationChannelResult,
  UnattendedRun,
  UnattendedRunDetail,
} from '../types/domain'
import { copyTextToClipboard, formatLocalTime } from '../utils/format'

const store = useModoraStore()
const { route } = useRouter()
const { isMobile } = useBreakpoint(960)
const message = useMessage()

type SystemTab = 'unattended' | 'notifications' | 'policies' | 'tokens' | 'audit' | 'backend'
const activeTab = ref<SystemTab>('unattended')

// Unattended state
const togglingUnattended = ref(false)
const triggeringRun = ref(false)
const runDetail = ref<UnattendedRunDetail | null>(null)
const loadingRunId = ref<string | null>(null)

// Notifications state
const notifEnabled = ref(false)
const notifBarkUrl = ref('')
const notifWebhookUrl = ref('')
const notifEvents = ref<string[]>([])
const savingNotif = ref(false)
const testingNotif = ref(false)
const testResults = ref<NotificationChannelResult[]>([])

const notifEventOptions = [
  { value: 'candidate_detected', label: '检测到模块新版本' },
  { value: 'auto_publish', label: '无人值守自动发布成功' },
  { value: 'auto_pause', label: '风险变更或人工草稿触发暂停自动发布' },
  { value: 'publish', label: '手动发布新版本' },
  { value: 'rollback', label: '订阅回滚到历史版本' },
  { value: 'error', label: '检查或运行错误' },
]

// Policy allowlist state
const newPolicy = ref('')
const savingPolicies = ref(false)

// API Token state
const tokenModalOpen = ref(false)
const tokenName = ref('')
const tokenScopes = ref<ApiTokenScope[]>(['read', 'write_draft'])
const tokenExpireDays = ref<number | null>(180)
const creatingToken = ref(false)
const tokenReveal = ref({ show: false, title: '', value: '', desc: '' })

// Audit state
const auditSearch = ref('')

// Backend probe state
const probing = ref(false)
const resetting = ref(false)

watch(
  () => route.value.query.tab,
  (tab) => {
    if (
      tab === 'unattended' ||
      tab === 'notifications' ||
      tab === 'policies' ||
      tab === 'tokens' ||
      tab === 'audit' ||
      tab === 'backend'
    ) {
      activeTab.value = tab
    }
  },
  { immediate: true },
)

watch(
  () => store.notificationConfig.value,
  (cfg) => {
    if (!cfg) return
    notifEnabled.value = cfg.enabled
    notifBarkUrl.value = cfg.barkUrl || ''
    notifWebhookUrl.value = cfg.webhookUrl || ''
    notifEvents.value = [...(cfg.events ?? [])]
  },
  { immediate: true },
)

const filteredAudits = computed(() => {
  const q = auditSearch.value.trim().toLowerCase()
  if (!q) return store.auditEvents.value
  return store.auditEvents.value.filter(
    (a) =>
      a.action.toLowerCase().includes(q) ||
      a.targetLabel.toLowerCase().includes(q) ||
      a.detail.toLowerCase().includes(q),
  )
})

const scopeLabelMap: Record<ApiTokenScope, string> = {
  read: '只读查看',
  write_draft: '修改草稿',
  publish: '发布上线',
  rollback: '恢复旧版',
}

const mcpPublicUrl =
  typeof window !== 'undefined' && window.location.protocol === 'https:'
    ? window.location.origin
    : 'https://modora.example.com'

const mcpConfigSnippet = `{
  "mcpServers": {
    "modora": {
      "command": "modora",
      "args": ["mcp"],
      "env": {
        "MODORA_DB": "/data/modora.db",
        "MODORA_KEY_FILE": "/run/secrets/modora_key",
        "MODORA_PUBLIC_URL": "${mcpPublicUrl}",
        "MODORA_API_TOKEN": "mod_tok_替换为你的密钥"
      }
    }
  }
}`

function formatInterval(seconds: number): string {
  if (seconds < 60) return `${seconds} 秒`
  if (seconds % 3600 === 0) return `${seconds / 3600} 小时`
  return `${Math.round(seconds / 60)} 分钟`
}

function isTokenExpired(expiresAt: string | null): boolean {
  if (!expiresAt) return false
  const ms = Date.parse(expiresAt)
  return !Number.isNaN(ms) && ms <= Date.now()
}

async function handleToggleUnattended(enabled: boolean, directUpdate?: boolean) {
  togglingUnattended.value = true
  try {
    await store.setUnattendedEnabled(enabled, directUpdate)
    if (directUpdate === undefined) {
      message.success(enabled ? '已开启无人值守模式' : '已关闭无人值守模式')
    } else {
      message.success(directUpdate ? '已开启免确认更新' : '风险变更将等待确认')
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    togglingUnattended.value = false
  }
}

async function handleTriggerRun() {
  triggeringRun.value = true
  try {
    const run = await store.triggerUnattendedRun()
    message.success(`巡检完成（发布 ${run.published_count} · 暂停 ${run.paused_count} · 失败 ${run.failed_count}）`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    triggeringRun.value = false
  }
}

async function openRunDetail(run: UnattendedRun) {
  loadingRunId.value = run.id
  try {
    runDetail.value = await store.getUnattendedRun(run.id)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    if (loadingRunId.value === run.id) {
      loadingRunId.value = null
    }
  }
}

async function handleSaveNotifications() {
  savingNotif.value = true
  testResults.value = []
  try {
    await store.updateNotificationConfig({
      enabled: notifEnabled.value,
      barkUrl: notifBarkUrl.value.trim(),
      webhookUrl: notifWebhookUrl.value.trim(),
      events: notifEvents.value,
    })
    message.success('通知推送配置已加密保存')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    savingNotif.value = false
  }
}

async function handleTestNotifications() {
  testingNotif.value = true
  try {
    const results = await store.testNotification()
    testResults.value = results
    const okCount = results.filter((r) => r.success).length
    if (okCount === results.length && results.length > 0) {
      message.success('测试通知已全部发送成功')
    } else {
      message.warning(`测试完成：${okCount}/${results.length} 个渠道成功`)
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    testingNotif.value = false
  }
}

async function handleAddPolicy() {
  const val = newPolicy.value.trim()
  if (!val) return
  if (store.policyAllowlist.value.includes(val)) {
    message.info(`「${val}」已经在清单里了`)
    newPolicy.value = ''
    return
  }
  savingPolicies.value = true
  try {
    await store.updatePolicyAllowlist([...store.policyAllowlist.value, val])
    newPolicy.value = ''
    message.success(`已添加常用策略「${val}」`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    savingPolicies.value = false
  }
}

async function handleRemovePolicy(name: string) {
  savingPolicies.value = true
  try {
    await store.updatePolicyAllowlist(store.policyAllowlist.value.filter((p) => p !== name))
    message.success(`已移出「${name}」`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    savingPolicies.value = false
  }
}

async function handleCreateToken() {
  if (!tokenName.value.trim()) {
    message.warning('请先填写密钥名称')
    return
  }
  if (tokenScopes.value.length === 0) {
    message.warning('请至少勾选一项权限')
    return
  }
  creatingToken.value = true
  try {
    const res = await store.createApiToken({
      name: tokenName.value.trim(),
      scopes: tokenScopes.value,
      expiresInDays: tokenExpireDays.value,
    })
    tokenModalOpen.value = false
    tokenName.value = ''
    tokenReveal.value = {
      show: true,
      title: `密钥「${res.token.name}」已生成`,
      value: res.oneTimeSecret,
      desc: '请复制保存好，以后页面上只会显示打码后的部分字符。',
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    creatingToken.value = false
  }
}

async function handleRevokeToken(id: string, name: string) {
  try {
    await store.revokeApiToken(id)
    message.success(`已停用「${name}」`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  }
}

async function copyMcpConfig() {
  const ok = await copyTextToClipboard(mcpConfigSnippet)
  if (ok) {
    message.success('已复制 MCP 配置示例')
  } else {
    message.warning('自动复制失败，请手动选中上方配置复制')
  }
}

async function handleProbeMeta() {
  probing.value = true
  try {
    const status = await store.refreshMeta()
    if (status.backendOnline) {
      message.success(`已连上后端服务 (${status.meta.version})`)
    } else {
      message.warning('无法连接到后端服务')
    }
  } finally {
    probing.value = false
  }
}

async function handleResetDemo() {
  resetting.value = true
  try {
    await store.resetDemoData()
    message.success('已恢复到初始演示数据')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    resetting.value = false
  }
}

function outcomeTagType(outcome: string): 'success' | 'warning' | 'error' | 'default' | 'info' {
  if (outcome === 'published') return 'success'
  if (outcome === 'paused') return 'warning'
  if (outcome === 'failed') return 'error'
  if (outcome === 'skipped') return 'info'
  return 'default'
}
</script>

<template>
  <NSpace vertical :size="16">
    <div>
      <h1 style="margin: 0; font-size: 22px; font-weight: 700">设置</h1>
    </div>

    <NTabs v-model:value="activeTab" type="line">
      <!-- Unattended Mode -->
      <NTabPane name="unattended" tab="无人值守">
        <NSpace vertical :size="14">
          <NCard size="small" title="定时检查与更新">
            <template #header-extra>
              <NSpace align="center" :size="10">
                <NSwitch
                  aria-label="无人值守"
                  :value="Boolean(store.unattendedStatus.value?.enabled)"
                  :loading="togglingUnattended"
                  @update:value="handleToggleUnattended($event)"
                />
                <NButton
                  size="small"
                  type="primary"
                  :disabled="!store.unattendedStatus.value?.enabled || togglingUnattended || store.unattendedStatus.value?.running"
                  :loading="triggeringRun"
                  @click="handleTriggerRun"
                >
                  立即巡检一次
                </NButton>
              </NSpace>
            </template>

            <NSpace vertical :size="10">
              <NSpace align="center" justify="space-between">
                <span>免确认直接更新</span>
                <NSwitch
                  aria-label="免确认直接更新"
                  :value="Boolean(store.unattendedStatus.value?.direct_update)"
                  :disabled="!store.unattendedStatus.value?.enabled || togglingUnattended"
                  @update:value="handleToggleUnattended(true, $event)"
                />
              </NSpace>
              <NAlert :type="store.unattendedStatus.value?.direct_update ? 'warning' : 'info'" :show-icon="false">
                <template v-if="store.unattendedStatus.value?.direct_update">
                  所有 URL 模块将自动更新，包括新增脚本、扩大 MITM 范围、关闭证书校验和输出敏感参数等变更。仅建议对可信来源开启。
                </template>
                <template v-else>定时检查 URL 模块，自动应用低风险更新。风险变更默认需确认，开启免确认后也会自动应用新增脚本、扩大 MITM 范围等变更。</template>
                订阅需选择「跟随无人值守策略自动发布」并完成首次发布。人工草稿会暂停发布。
              </NAlert>

              <NDescriptions bordered :column="isMobile ? 1 : 3" size="small" label-placement="left">
                <NDescriptionsItem label="当前状态">
                  <NTag :type="store.unattendedStatus.value?.enabled ? 'success' : 'default'" size="small">
                    {{ store.unattendedStatus.value?.enabled ? '已开启' : '已关闭' }}
                  </NTag>
                </NDescriptionsItem>
                <NDescriptionsItem label="巡检周期">
                  <span class="mono">
                    {{ store.unattendedStatus.value ? formatInterval(store.unattendedStatus.value.interval_seconds) : '-' }}
                  </span>
                </NDescriptionsItem>
                <NDescriptionsItem label="运行中">
                  <NTag :type="store.unattendedStatus.value?.running ? 'warning' : 'default'" size="small">
                    {{ store.unattendedStatus.value?.running ? '巡检中...' : '空闲' }}
                  </NTag>
                </NDescriptionsItem>
              </NDescriptions>
            </NSpace>
          </NCard>

          <NCard size="small" :title="`最近巡检记录 (${store.unattendedRuns.value.length})`">
            <NEmpty
              v-if="store.unattendedRuns.value.length === 0"
              description="还没有无人值守巡检记录"
              size="small"
            />
            <div v-else style="display: flex; flex-direction: column; gap: 8px">
              <div
                v-for="run in store.unattendedRuns.value"
                :key="run.id"
                class="modora-surface-card"
                style="padding: 10px 14px; display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap"
              >
                <div>
                  <NSpace align="center" :size="8" wrap>
                    <NTag size="tiny" :type="run.status === 'completed' ? 'success' : run.status === 'failed' ? 'error' : 'warning'">
                      {{ run.status }}
                    </NTag>
                    <NTag size="tiny" :bordered="false">{{ run.trigger === 'manual' ? '手动触发' : '定时触发' }}</NTag>
                    <NText class="mono" style="font-size: 12px">{{ formatLocalTime(run.started_at) }}</NText>
                  </NSpace>
                  <div style="font-size: 12px; color: var(--modora-text-muted); margin-top: 4px">
                    发布 {{ run.published_count }} · 暂停 {{ run.paused_count }} · 跳过 {{ run.skipped_count }} · 失败 {{ run.failed_count }} · 无变化 {{ run.noop_count }}
                  </div>
                </div>
                <NButton size="tiny" secondary :loading="loadingRunId === run.id" @click="openRunDetail(run)">
                  查看决策详情
                </NButton>
              </div>
            </div>
          </NCard>
        </NSpace>
      </NTabPane>

      <!-- Notifications -->
      <NTabPane name="notifications" tab="通知推送">
        <NSpace vertical :size="14">
          <NAlert type="info" :show-icon="false">
            支持通过 Bark（iPhone 推送）或通用 HTTPS Webhook 发送关键事件提醒。所有推送地址均使用主密钥加密保存，页面仅显示掩码，且内置 SSRF 防护。
          </NAlert>

          <NCard size="small" title="通知渠道配置">
            <NForm label-placement="top" :show-feedback="false">
              <NSpace align="center" :size="10" style="margin-bottom: 14px">
                <NSwitch v-model:value="notifEnabled" />
                <NText strong>启用事件通知推送</NText>
              </NSpace>

              <NFormItem label="Bark 推送地址（仅支持 https://）">
                <NInput
                  v-model:value="notifBarkUrl"
                  class="mono"
                  placeholder="https://api.day.app/你的DeviceKey"
                />
              </NFormItem>

              <NFormItem label="通用 Webhook 地址（仅支持 https://）" style="margin-top: 12px">
                <NInput
                  v-model:value="notifWebhookUrl"
                  class="mono"
                  placeholder="https://hooks.example.com/modora"
                />
              </NFormItem>

              <NFormItem label="订阅的事件" style="margin-top: 14px">
                <NCheckboxGroup v-model:value="notifEvents">
                  <NSpace vertical :size="6">
                    <NCheckbox
                      v-for="ev in notifEventOptions"
                      :key="ev.value"
                      :value="ev.value"
                    >
                      {{ ev.label }}
                    </NCheckbox>
                  </NSpace>
                </NCheckboxGroup>
              </NFormItem>

              <NSpace justify="end" style="margin-top: 18px">
                <NButton secondary :loading="testingNotif" @click="handleTestNotifications">
                  发送测试通知
                </NButton>
                <NButton type="primary" :loading="savingNotif" @click="handleSaveNotifications">
                  保存通知配置
                </NButton>
              </NSpace>
            </NForm>
          </NCard>

          <NCard v-if="testResults.length > 0" size="small" title="测试发送结果">
            <NSpace vertical :size="6">
              <div v-for="res in testResults" :key="res.channel" style="display: flex; align-items: center; gap: 8px">
                <NTag size="small" :type="res.success ? 'success' : 'error'">
                  {{ res.channel }} · {{ res.success ? '成功' : '失败' }}
                </NTag>
                <NText depth="3" class="mono" style="font-size: 12px">
                  {{ res.status ? `HTTP ${res.status}` : '' }} {{ res.error || '' }}
                </NText>
              </div>
            </NSpace>
          </NCard>
        </NSpace>
      </NTabPane>

      <!-- Policies -->
      <NTabPane name="policies" tab="常用策略名">
        <NSpace vertical :size="14">
          <NAlert type="info" title="这是用来做什么的？">
            不用上传你的完整 Surge 配置文件。把你 Surge 里常用的策略组名字写在这里，发布订阅时如果模块写错了策略名，系统就能提前提醒你。
          </NAlert>

          <NCard size="small" title="我的 Surge 策略名">
            <NSpace vertical :size="12">
              <NSpace :size="8" wrap>
                <NTag
                  v-for="pol in store.policyAllowlist.value"
                  :key="pol"
                  closable
                  type="info"
                  class="mono"
                  @close="handleRemovePolicy(pol)"
                >
                  {{ pol }}
                </NTag>
              </NSpace>

              <NSpace align="center">
                <NInput
                  v-model:value="newPolicy"
                  size="small"
                  class="mono"
                  style="width: 240px"
                  placeholder="输入策略名，例如 CustomLabPolicy"
                  @keyup.enter="handleAddPolicy"
                />
                <NButton
                  size="small"
                  type="primary"
                  :loading="savingPolicies"
                  @click="handleAddPolicy"
                >
                  添加
                </NButton>
              </NSpace>
            </NSpace>
          </NCard>
        </NSpace>
      </NTabPane>

      <!-- API Tokens & MCP -->
      <NTabPane name="tokens" tab="自动化密钥">
        <NSpace vertical :size="14">
          <div
            style="
              display: flex;
              align-items: center;
              justify-content: space-between;
              gap: 10px;
              flex-wrap: wrap;
            "
          >
            <NText depth="2" style="font-size: 13px">
              如果你想用脚本或 AI 助手（MCP）帮你改模块参数，可以在这里发一把专用密钥并限制权限。
            </NText>
            <NButton size="small" type="primary" @click="tokenModalOpen = true">
              <template #icon>
                <AppIcons name="key" :size="14" />
              </template>
              生成新密钥
            </NButton>
          </div>

          <NEmpty
            v-if="store.apiTokens.value.length === 0"
            description="还没有生成自动化密钥"
            size="small"
          />

          <div v-else style="display: flex; flex-direction: column; gap: 10px">
            <div
              v-for="tok in store.apiTokens.value"
              :key="tok.id"
              class="modora-surface-card"
              style="
                padding: 12px 14px;
                display: flex;
                align-items: center;
                justify-content: space-between;
                gap: 12px;
                flex-wrap: wrap;
              "
            >
              <div>
                <NSpace align="center" :size="8">
                  <NText strong>{{ tok.name }}</NText>
                  <NTag size="tiny" :bordered="false" class="mono">{{ tok.mask }}</NTag>
                  <NTag v-if="tok.revokedAt" size="tiny" type="error">已停用</NTag>
                  <NTag v-else-if="isTokenExpired(tok.expiresAt)" size="tiny" type="warning">已过期</NTag>
                  <NTag v-else size="tiny" type="success">使用中</NTag>
                </NSpace>
                <NSpace :size="6" style="margin-top: 6px" wrap>
                  <NTag v-for="sc in tok.scopes" :key="sc" size="tiny" type="info">
                    {{ scopeLabelMap[sc] || sc }}
                  </NTag>
                  <NText depth="3" style="font-size: 12px">
                    创建于 {{ formatLocalTime(tok.createdAt) }}
                  </NText>
                  <NText v-if="tok.expiresAt" depth="3" style="font-size: 12px">
                    · 过期于 {{ formatLocalTime(tok.expiresAt) }}
                  </NText>
                  <NText v-if="tok.lastUsedAt" depth="3" style="font-size: 12px">
                    · 最近使用 {{ formatLocalTime(tok.lastUsedAt) }}
                  </NText>
                </NSpace>
              </div>

              <NButton
                v-if="!tok.revokedAt && !isTokenExpired(tok.expiresAt)"
                size="small"
                type="error"
                secondary
                @click="handleRevokeToken(tok.id, tok.name)"
              >
                停用
              </NButton>
            </div>
          </div>

          <NCard size="small" title="MCP 接入说明（AI Agent）">
            <template #header-extra>
              <NButton size="tiny" secondary @click="copyMcpConfig">复制配置</NButton>
            </template>
            <NSpace vertical :size="8">
              <NText depth="2" style="font-size: 12.5px">
                支持 HTTP（<code>POST /api/v1/mcp</code>，携带 <code>Authorization: Bearer &lt;token&gt;</code>）与 stdio（<code>modora mcp</code>）两种模式，并严格按令牌权限校验每个工具调用。
              </NText>
              <pre
                class="mono"
                style="
                  margin: 0;
                  padding: 12px;
                  border-radius: 8px;
                  background: var(--modora-code-bg);
                  overflow-x: auto;
                  font-size: 12px;
                "
              >{{ mcpConfigSnippet }}</pre>
            </NSpace>
          </NCard>
        </NSpace>
      </NTabPane>

      <!-- Audit Log -->
      <NTabPane name="audit" tab="操作记录">
        <NSpace vertical :size="12">
          <NInput
            v-model:value="auditSearch"
            clearable
            placeholder="搜索操作记录..."
            style="max-width: 340px"
          />

          <NAlert v-if="store.auditEvents.value.length >= 200" type="info" :show-icon="false">
            当前页面展示最近 200 条操作记录；如需检索更早日志，请使用 CLI：<code>modora audit list --offset 200</code>。
          </NAlert>

          <div class="modora-surface-card" style="overflow: hidden">
            <NEmpty
              v-if="filteredAudits.length === 0"
              description="暂无匹配的操作记录"
              style="padding: 28px 0"
            />
            <div
              v-for="evt in filteredAudits"
              :key="evt.id"
              style="
                padding: 11px 14px;
                border-bottom: 1px solid var(--modora-border);
                display: flex;
                align-items: flex-start;
                justify-content: space-between;
                gap: 12px;
                flex-wrap: wrap;
                font-size: 12.5px;
              "
            >
              <div>
                <NSpace align="center" :size="6" wrap>
                  <NText strong>{{ evt.targetLabel }}</NText>
                  <NTag size="tiny" :bordered="false" class="mono">{{ evt.action }}</NTag>
                  <NTag v-if="evt.outcome" size="tiny" :type="evt.outcome === 'success' ? 'success' : evt.outcome === 'error' ? 'error' : 'warning'">
                    {{ evt.outcome }}
                  </NTag>
                  <NText v-if="evt.actor" depth="3" style="font-size: 11.5px">
                    操作人：{{ evt.actor }}
                  </NText>
                </NSpace>
                <div style="margin-top: 3px; color: var(--modora-text-muted)">
                  {{ evt.detail }}
                </div>
                <div v-if="evt.requestId" class="mono" style="margin-top: 2px; font-size: 11px; color: var(--modora-text-subtle)">
                  request_id: {{ evt.requestId }}
                </div>
              </div>
              <NText depth="3" class="mono" style="font-size: 11.5px">
                {{ formatLocalTime(evt.createdAt) }}
              </NText>
            </div>
          </div>
        </NSpace>
      </NTabPane>

      <!-- Backend Status & Health -->
      <NTabPane name="backend" tab="服务与连接">
        <NSpace vertical :size="16">
          <NCard size="small" title="运行状态与就绪检查">
            <template #header-extra>
              <NSpace :size="8">
                <NButton size="tiny" secondary :loading="probing" @click="handleProbeMeta">
                  检测后端连接
                </NButton>
                <NButton
                  v-if="store.metaStatus.value.mode === 'mock'"
                  size="tiny"
                  type="warning"
                  secondary
                  :loading="resetting"
                  @click="handleResetDemo"
                >
                  恢复初始示例数据
                </NButton>
              </NSpace>
            </template>

            <NDescriptions bordered :column="isMobile ? 1 : 2" label-placement="left" size="small">
              <NDescriptionsItem label="后端服务">
                <NTag :type="store.metaStatus.value.backendOnline ? 'success' : 'error'" size="small">
                  {{ store.metaStatus.value.backendOnline ? '已连接' : '离线' }}
                </NTag>
              </NDescriptionsItem>
              <NDescriptionsItem label="当前数据来源">
                {{ store.metaStatus.value.mode === 'http' ? '真实后端 API' : '浏览器本地演示数据' }}
              </NDescriptionsItem>
              <NDescriptionsItem label="程序版本">
                <span class="mono">{{ store.metaStatus.value.meta.version }}</span>
              </NDescriptionsItem>
              <NDescriptionsItem label="Git 提交">
                <span class="mono">{{ store.metaStatus.value.meta.commit }}</span>
              </NDescriptionsItem>
              <NDescriptionsItem label="数据库结构版本">
                <span class="mono">{{ store.metaStatus.value.meta.schema_version || '-' }}</span>
              </NDescriptionsItem>
              <NDescriptionsItem label="嵌入前端资源">
                {{ store.metaStatus.value.meta.webui_embedded ? '是（单二进制）' : '否（开发模式）' }}
              </NDescriptionsItem>
              <NDescriptionsItem label="数据库状态 (/readyz)">
                <NTag size="small" :type="store.readyzStatus.value?.checks?.database === 'ok' ? 'success' : 'default'">
                  {{ store.readyzStatus.value?.checks?.database || '-' }}
                </NTag>
              </NDescriptionsItem>
              <NDescriptionsItem label="主密钥状态 (/readyz)">
                <NTag size="small" :type="store.readyzStatus.value?.checks?.key?.valid ? 'success' : 'error'">
                  {{
                    store.readyzStatus.value?.checks?.key?.valid
                      ? (store.readyzStatus.value.checks.key.configured ? '已配置且校验通过' : '开发临时密钥')
                      : (store.readyzStatus.value?.checks?.key?.error || '未校验')
                  }}
                </NTag>
              </NDescriptionsItem>
            </NDescriptions>
          </NCard>
        </NSpace>
      </NTabPane>
    </NTabs>

    <!-- Run Decisions Modal -->
    <NModal
      :show="Boolean(runDetail)"
      preset="card"
      :title="`巡检决策详情 · ${runDetail?.run.id ?? ''}`"
      style="width: 680px; max-width: 95vw"
      @update:show="(v) => !v && (runDetail = null)"
    >
      <NSpace v-if="runDetail" vertical :size="12">
        <NText depth="3" style="font-size: 12.5px">
          开始于 {{ formatLocalTime(runDetail.run.started_at) }} · 状态：{{ runDetail.run.status }}
        </NText>
        <NEmpty
          v-if="runDetail.decisions.length === 0"
          description="本次巡检没有产生目标决策记录"
          size="small"
        />
        <div v-else style="display: flex; flex-direction: column; gap: 8px; max-height: 420px; overflow: auto">
          <div
            v-for="(dec, idx) in runDetail.decisions"
            :key="dec.id ?? idx"
            class="modora-surface-card"
            style="padding: 10px 12px"
          >
            <NSpace align="center" justify="space-between" wrap>
              <NSpace align="center" :size="6" wrap>
                <NTag size="tiny" :type="outcomeTagType(dec.outcome)">{{ dec.outcome }}</NTag>
                <NText strong>{{ dec.target_label || dec.target_id }}</NText>
                <NTag size="tiny" :bordered="false" class="mono">{{ dec.reason_code }}</NTag>
              </NSpace>
              <NText depth="3" class="mono" style="font-size: 11px">{{ dec.target_type }}</NText>
            </NSpace>
            <NSpace v-if="dec.risk_flags?.length" :size="4" style="margin-top: 6px" wrap>
              <NTag v-for="flag in dec.risk_flags" :key="flag" size="tiny" type="error">
                {{ flag }}
              </NTag>
            </NSpace>
          </div>
        </div>
      </NSpace>
    </NModal>

    <!-- Create Token Modal -->
    <NModal
      v-model:show="tokenModalOpen"
      preset="card"
      title="生成自动化密钥"
      style="width: 460px; max-width: 94vw"
    >
      <NForm label-placement="top" :show-feedback="false">
        <NFormItem label="给密钥起个名字">
          <NInput v-model:value="tokenName" placeholder="例如：AI 助手专用" />
        </NFormItem>

        <NFormItem label="允许它做什么" style="margin-top: 12px">
          <NCheckboxGroup v-model:value="tokenScopes">
            <NSpace vertical :size="6">
              <NCheckbox value="read">查看模块和订阅</NCheckbox>
              <NCheckbox value="write_draft">导入模块、改参数、调顺序（存为草稿）</NCheckbox>
              <NCheckbox value="publish">直接发布到线上</NCheckbox>
              <NCheckbox value="rollback">恢复历史版本</NCheckbox>
            </NSpace>
          </NCheckboxGroup>
        </NFormItem>

        <NFormItem label="有效期（天，留空表示长期有效）" style="margin-top: 12px">
          <NInputNumber v-model:value="tokenExpireDays" :min="1" :max="3650" clearable style="width: 100%" />
        </NFormItem>

        <NSpace justify="end" style="margin-top: 18px">
          <NButton @click="tokenModalOpen = false">取消</NButton>
          <NButton type="primary" :loading="creatingToken" @click="handleCreateToken">
            生成密钥
          </NButton>
        </NSpace>
      </NForm>
    </NModal>

    <TokenRevealModal
      v-model:show="tokenReveal.show"
      :title="tokenReveal.title"
      :secret-value="tokenReveal.value"
      :description="tokenReveal.desc"
      kind="token"
    />
  </NSpace>
</template>
