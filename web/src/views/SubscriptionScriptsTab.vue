<script setup lang="ts">
import { ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NEmpty,
  NSpace,
  NSpin,
  NTag,
  NText,
  useMessage,
} from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import { useModoraStore } from '../composables/useModoraStore'
import type { Subscription, SubscriptionScriptView } from '../types/domain'
import { formatLocalTime, shortHash } from '../utils/format'
import { getModuleDisplayName } from '../utils/moduleDisplay'

const props = defineProps<{
  subscription: Subscription
}>()

const store = useModoraStore()
const message = useMessage()

const loading = ref(false)
const lockingAll = ref(false)
const busyUrl = ref<string | null>(null)
const scripts = ref<SubscriptionScriptView[]>([])

let scriptsSeq = 0
let lastScriptSubId = ''

async function loadScripts() {
  const reqId = ++scriptsSeq
  const subId = props.subscription.id
  if (subId !== lastScriptSubId) {
    scripts.value = []
    lastScriptSubId = subId
  }
  loading.value = true
  try {
    const res = await store.listSubscriptionScripts(subId)
    if (reqId !== scriptsSeq || props.subscription.id !== subId) return
    scripts.value = res
  } catch (err) {
    if (reqId !== scriptsSeq || props.subscription.id !== subId) return
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    if (reqId === scriptsSeq) {
      loading.value = false
    }
  }
}

watch(
  () => [props.subscription.id, props.subscription.draftRevision],
  loadScripts,
  { immediate: true },
)

async function handleLockOne(item: SubscriptionScriptView) {
  busyUrl.value = item.originalUrl
  try {
    await store.lockSubscriptionScript(props.subscription.id, {
      scriptName: item.scriptName,
      originalUrl: item.originalUrl,
    })
    message.success(`已锁定「${item.scriptName}」当前版本，记得去「检查并发布」生效`)
    await loadScripts()
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    busyUrl.value = null
  }
}

async function handleLockAll() {
  lockingAll.value = true
  try {
    await store.lockSubscriptionScript(props.subscription.id, { lockAll: true })
    message.success('已锁定全部外部脚本当前版本')
    await loadScripts()
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    lockingAll.value = false
  }
}

async function handleUnlock(item: SubscriptionScriptView) {
  if (!item.lockId) return
  busyUrl.value = item.originalUrl
  try {
    await store.unlockSubscriptionScript(props.subscription.id, item.lockId)
    message.success(`已解除「${item.scriptName}」锁定（历史快照仍可供回滚使用）`)
    await loadScripts()
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    busyUrl.value = null
  }
}

function displayModuleAlias(instanceId?: string, fallback?: string): string {
  if (instanceId) {
    const mod = store.modulesById.value.get(instanceId)
    if (mod) return getModuleDisplayName(mod)
  }
  return fallback || ''
}

function formatBytes(bytes?: number): string {
  if (!bytes) return '-'
  if (bytes < 1024) return `${bytes} B`
  return `${(bytes / 1024).toFixed(1)} KiB`
}
</script>

<template>
  <NSpin :show="loading">
    <NSpace vertical :size="14">
      <NAlert type="info" :show-icon="false">
        默认情况下 Surge 会直接请求上游脚本 URL。锁定后，Modora 会加密保存一份不可变快照并通过受保护的 <code>/sub-asset/</code> 地址提供，回滚订阅时脚本内容也能一并恢复。
      </NAlert>

      <div style="display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap">
        <NText depth="2" style="font-size: 13px">
          检测到 {{ scripts.length }} 个外部脚本引用
        </NText>
        <NSpace :size="8">
          <NButton size="small" secondary @click="loadScripts">
            <template #icon><AppIcons name="refresh" :size="14" /></template>
            刷新
          </NButton>
          <NButton
            size="small"
            type="primary"
            :disabled="scripts.length === 0"
            :loading="lockingAll"
            @click="handleLockAll"
          >
            一键锁定全部
          </NButton>
        </NSpace>
      </div>

      <NEmpty
        v-if="scripts.length === 0"
        description="当前订阅没有引用外部 HTTPS 脚本"
        style="padding: 36px 0"
      />

      <div v-else style="display: flex; flex-direction: column; gap: 10px">
        <NCard v-for="item in scripts" :key="item.originalUrl + item.scriptName" size="small">
          <div style="display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; flex-wrap: wrap">
            <div style="min-width: 0; flex: 1">
              <NSpace align="center" :size="6" wrap>
                <NText strong class="mono">{{ item.scriptName }}</NText>
                <NTag v-if="item.locked" size="tiny" type="success">已锁定</NTag>
                <NTag v-else size="tiny">未锁定</NTag>
                <NTag v-if="item.instanceAlias || item.instanceId" size="tiny" :bordered="false">
                  来自 {{ displayModuleAlias(item.instanceId, item.instanceAlias) }}
                </NTag>
              </NSpace>
              <div class="mono" style="font-size: 12px; color: var(--modora-text-muted); margin-top: 6px; word-break: break-all">
                {{ item.originalUrl }}
              </div>
              <div v-if="item.locked" style="margin-top: 6px; font-size: 12px; color: var(--modora-text-muted)">
                SHA-256: <span class="mono">{{ shortHash(item.sha256 || '', 12) }}</span>
                · 大小: {{ formatBytes(item.sizeBytes) }}
                · 锁定于 {{ formatLocalTime(item.lockedAt || null) }}
              </div>
            </div>

            <NSpace :size="6">
              <NButton
                size="tiny"
                :type="item.locked ? 'default' : 'primary'"
                :secondary="item.locked"
                :loading="busyUrl === item.originalUrl"
                @click="handleLockOne(item)"
              >
                {{ item.locked ? '刷新锁定' : '锁定版本' }}
              </NButton>
              <NButton
                v-if="item.locked && item.lockId"
                size="tiny"
                type="error"
                quaternary
                :loading="busyUrl === item.originalUrl"
                @click="handleUnlock(item)"
              >
                解除锁定
              </NButton>
            </NSpace>
          </div>
        </NCard>
      </div>
    </NSpace>
  </NSpin>
</template>
