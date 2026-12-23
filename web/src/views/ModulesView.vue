<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NEmpty,
  NInput,
  NModal,
  NSpace,
  NSwitch,
  NTag,
  NText,
  useMessage,
} from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import ImportModuleModal from '../components/ImportModuleModal.vue'
import { ApiError } from '../api'
import { useBreakpoint } from '../composables/useBreakpoint'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo, useRouter } from '../composables/useRouter'
import type { ModuleInstance } from '../types/domain'
import { formatSingleLineDesc } from '../utils/argumentsDesc'
import { formatShortTime } from '../utils/format'
import {
  getModuleDisplayName,
  getModuleSecondaryUpstreamName,
} from '../utils/moduleDisplay'

const store = useModoraStore()
const { route } = useRouter()
const { isMobile } = useBreakpoint(960)
const message = useMessage()

const searchQuery = ref('')
const filterMode = ref<'all' | 'enabled' | 'disabled' | 'has_update'>('all')
const importModalOpen = ref(false)
const checkingAll = ref(false)
const checkingId = ref<string | null>(null)

const cloneTarget = ref<ModuleInstance | null>(null)
const cloneAlias = ref('')
const cloning = ref(false)

const conflictInfo = ref<{
  module: ModuleInstance
  subscriptions: Array<{ id: string; name: string; slug: string }>
} | null>(null)

watch(
  () => route.value.query.filter,
  (val) => {
    if (val === 'enabled' || val === 'disabled' || val === 'has_update' || val === 'all') {
      filterMode.value = val
    }
  },
  { immediate: true },
)

const filteredModules = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  return store.modules.value.filter((mod) => {
    if (filterMode.value === 'enabled' && !mod.enabled) return false
    if (filterMode.value === 'disabled' && mod.enabled) return false
    if (filterMode.value === 'has_update' && !mod.candidateUpdate) return false
    if (!q) return true
    return (
      getModuleDisplayName(mod).toLowerCase().includes(q) ||
      mod.alias.toLowerCase().includes(q) ||
      mod.upstreamName.toLowerCase().includes(q) ||
      mod.sourceLabel.toLowerCase().includes(q)
    )
  })
})

function kindLabel(kind: ModuleInstance['kind']): string {
  if (kind === 'url') return '网络链接'
  if (kind === 'file') return '本地文件'
  return '手动粘贴'
}

async function handleToggleEnabled(mod: ModuleInstance, nextVal: boolean) {
  try {
    await store.updateModule(mod.id, { enabled: nextVal })
    message.success(`已${nextVal ? '开启' : '关闭'}「${getModuleDisplayName(mod)}」（记得去对应订阅点发布才会同步到手机）`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  }
}

async function handleCheckOne(mod: ModuleInstance) {
  checkingId.value = mod.id
  try {
    const updated = await store.checkModuleUpdates(mod.id)
    if (updated.candidateUpdate) {
      message.info(`「${getModuleDisplayName(mod)}」有新版本，点击即可对比查看`)
    } else {
      message.success(`「${getModuleDisplayName(mod)}」已经是最新版`)
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    checkingId.value = null
  }
}

async function handleCheckAll() {
  checkingAll.value = true
  try {
    const res = await store.checkAllUpdates()
    if (res.failed && res.failed > 0) {
      message.warning(`检查完成：${res.withUpdates} 个有新版本，${res.failed} 个来源检查失败`)
    } else {
      message.success(`检查完成：共有 ${res.withUpdates} 个模块有新版本`)
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    checkingAll.value = false
  }
}

function openCloneModal(mod: ModuleInstance) {
  cloneTarget.value = mod
  cloneAlias.value = `${getModuleDisplayName(mod)}（副本）`
}

async function submitClone() {
  if (!cloneTarget.value) return
  cloning.value = true
  try {
    const created = await store.duplicateInstance(cloneTarget.value.id, cloneAlias.value)
    message.success(`已复制一份「${created.alias}」，可以单独改参数给其他订阅用`)
    cloneTarget.value = null
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    cloning.value = false
  }
}

async function handleArchive(mod: ModuleInstance) {
  try {
    await store.archiveModule(mod.id)
    message.success(`已删除「${getModuleDisplayName(mod)}」`)
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) {
      const subs = (err.details?.subscriptions as Array<{ id: string; name: string; slug: string }>) ?? []
      conflictInfo.value = { module: mod, subscriptions: subs }
    } else {
      message.error(err instanceof Error ? err.message : String(err))
    }
  }
}
</script>

<template>
  <NSpace vertical :size="16">
    <div
      style="
        display: flex;
        align-items: flex-start;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
      "
    >
      <div>
        <h1 style="margin: 0; font-size: 22px; font-weight: 700">模块库</h1>
        <NText depth="3" style="font-size: 13px">
          把平时用的 Surge 模块导入这里，可以单独调参数、开关，再放进不同的订阅里。
        </NText>
      </div>
      <NSpace :size="8">
        <NButton size="small" :loading="checkingAll" @click="handleCheckAll">
          <template #icon>
            <AppIcons name="refresh" :size="14" />
          </template>
          检查全部更新
        </NButton>
        <NButton size="small" type="primary" @click="importModalOpen = true">
          <template #icon>
            <AppIcons name="plus" :size="14" />
          </template>
          导入模块
        </NButton>
      </NSpace>
    </div>

    <!-- Filters -->
    <div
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
      <NInput
        v-model:value="searchQuery"
        clearable
        placeholder="搜索模块名称或链接..."
        style="width: 280px; max-width: 100%"
      />
      <NSpace :size="6" wrap>
        <NButton
          size="small"
          :type="filterMode === 'all' ? 'primary' : 'default'"
          :secondary="filterMode !== 'all'"
          @click="filterMode = 'all'"
        >
          全部 ({{ store.modules.value.length }})
        </NButton>
        <NButton
          size="small"
          :type="filterMode === 'enabled' ? 'primary' : 'default'"
          :secondary="filterMode !== 'enabled'"
          @click="filterMode = 'enabled'"
        >
          使用中
        </NButton>
        <NButton
          size="small"
          :type="filterMode === 'disabled' ? 'primary' : 'default'"
          :secondary="filterMode !== 'disabled'"
          @click="filterMode = 'disabled'"
        >
          已关闭
        </NButton>
        <NButton
          size="small"
          :type="filterMode === 'has_update' ? 'primary' : 'default'"
          :secondary="filterMode !== 'has_update'"
          @click="filterMode = 'has_update'"
        >
          有新版本 ({{ store.pendingUpdateCount.value }})
        </NButton>
      </NSpace>
    </div>

    <NEmpty
      v-if="filteredModules.length === 0"
      description="没有找到符合条件的模块"
      style="padding: 40px 0"
    />

    <!-- Desktop List -->
    <div v-else-if="!isMobile" class="modora-surface-card" style="overflow-x: auto">
      <table style="width: 100%; border-collapse: collapse; font-size: 13px">
        <thead>
          <tr
            style="
              text-align: left;
              border-bottom: 1px solid var(--modora-border);
              background: var(--modora-bg-subtle);
              color: var(--modora-text-muted);
            "
          >
            <th style="padding: 11px 14px">模块名称与来源</th>
            <th style="padding: 11px 10px">开关</th>
            <th style="padding: 11px 10px">可调参数</th>
            <th style="padding: 11px 10px">正在用于</th>
            <th style="padding: 11px 10px">上次检查</th>
            <th style="padding: 11px 14px; text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="mod in filteredModules"
            :key="mod.id"
            style="border-bottom: 1px solid var(--modora-border)"
          >
            <td style="padding: 12px 14px; max-width: 340px">
              <NSpace align="center" :size="6" wrap>
                <NButton
                  text
                  type="primary"
                  style="
                    font-weight: 600;
                    font-size: 13.5px;
                    text-align: left;
                    white-space: normal;
                    height: auto;
                  "
                  @click="navigateTo(`/modules/${mod.id}`)"
                >
                  {{ getModuleDisplayName(mod) }}
                </NButton>
                <NTag
                  v-if="mod.candidateUpdate"
                  size="tiny"
                  type="info"
                  style="cursor: pointer"
                  @click="navigateTo(`/modules/${mod.id}`, { tab: 'updates' })"
                >
                  有新版本
                </NTag>
              </NSpace>
              <NText
                v-if="getModuleSecondaryUpstreamName(mod)"
                depth="3"
                style="font-size: 11.5px; display: block; margin-top: 2px"
              >
                原名：{{ getModuleSecondaryUpstreamName(mod) }}
              </NText>
              <div style="margin-top: 4px; display: flex; align-items: center; gap: 6px">
                <NTag size="tiny" :bordered="false">{{ kindLabel(mod.kind) }}</NTag>
                <NText
                  depth="3"
                  style="
                    font-size: 12px;
                    min-width: 0;
                    flex: 1;
                    overflow: hidden;
                    text-overflow: ellipsis;
                    white-space: nowrap;
                  "
                >
                  {{ formatSingleLineDesc(mod.upstreamDesc) || mod.maskedUrl || mod.sourceLabel }}
                </NText>
              </div>
            </td>

            <td style="padding: 12px 10px">
              <NSwitch
                :value="mod.enabled"
                size="small"
                @update:value="(val) => handleToggleEnabled(mod, val)"
              />
            </td>

            <td style="padding: 12px 10px">
              <NText depth="2" style="font-size: 12.5px">
                {{ mod.argumentDefs.length > 0 ? `${mod.argumentDefs.length} 个` : '无' }}
              </NText>
            </td>

            <td style="padding: 12px 10px">
              <NSpace :size="4" wrap>
                <NTag
                  v-for="sub in store.referencingSubscriptions(mod.id)"
                  :key="sub.id"
                  size="small"
                  style="cursor: pointer"
                  @click="navigateTo(`/subscriptions/${sub.id}`, { tab: 'members' })"
                >
                  {{ sub.name }}
                </NTag>
                <NText
                  v-if="store.referencingSubscriptions(mod.id).length === 0"
                  depth="3"
                  style="font-size: 12px"
                >
                  暂未使用
                </NText>
              </NSpace>
            </td>

            <td style="padding: 12px 10px">
              <NText depth="3" class="mono" style="font-size: 12px">
                {{ formatShortTime(mod.checkedAt) }}
              </NText>
            </td>

            <td style="padding: 12px 14px; text-align: right; white-space: nowrap">
              <NSpace justify="end" :size="6">
                <NButton size="tiny" secondary @click="navigateTo(`/modules/${mod.id}`)">
                  设置参数
                </NButton>
                <NButton
                  size="tiny"
                  quaternary
                  :loading="checkingId === mod.id"
                  @click="handleCheckOne(mod)"
                >
                  检查更新
                </NButton>
                <NButton size="tiny" quaternary @click="openCloneModal(mod)">
                  复制一份
                </NButton>
                <NButton size="tiny" quaternary type="error" @click="handleArchive(mod)">
                  删除
                </NButton>
              </NSpace>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- Mobile Card View -->
    <NSpace v-else vertical :size="12">
      <NCard v-for="mod in filteredModules" :key="mod.id" size="small">
        <template #header>
          <NButton
            text
            type="primary"
            style="font-weight: 600; text-align: left; white-space: normal; height: auto"
            @click="navigateTo(`/modules/${mod.id}`)"
          >
            {{ getModuleDisplayName(mod) }}
          </NButton>
        </template>
        <template #header-extra>
          <NSwitch
            :value="mod.enabled"
            size="small"
            @update:value="(val) => handleToggleEnabled(mod, val)"
          />
        </template>

        <NSpace vertical :size="8">
          <NText
            v-if="getModuleSecondaryUpstreamName(mod)"
            depth="3"
            style="font-size: 11.5px; display: block"
          >
            原名：{{ getModuleSecondaryUpstreamName(mod) }}
          </NText>
          <NSpace :size="6" wrap>
            <NTag size="tiny">{{ kindLabel(mod.kind) }}</NTag>
            <NTag size="tiny" :bordered="false">参数 {{ mod.argumentDefs.length }} 个</NTag>
            <NTag
              v-if="mod.candidateUpdate"
              size="tiny"
              type="info"
              @click="navigateTo(`/modules/${mod.id}`, { tab: 'updates' })"
            >
              有新版本
            </NTag>
          </NSpace>

          <NText depth="3" style="font-size: 12px">
            {{ formatSingleLineDesc(mod.upstreamDesc) || mod.maskedUrl || mod.sourceLabel }}
          </NText>

          <NSpace :size="4" wrap>
            <NTag
              v-for="sub in store.referencingSubscriptions(mod.id)"
              :key="sub.id"
              size="tiny"
              @click="navigateTo(`/subscriptions/${sub.id}`, { tab: 'members' })"
            >
              {{ sub.name }}
            </NTag>
          </NSpace>

          <NSpace justify="end" :size="6">
            <NButton
              v-if="mod.kind === 'url'"
              size="tiny"
              quaternary
              :loading="checkingId === mod.id"
              @click="handleCheckOne(mod)"
            >
              检查更新
            </NButton>
            <NButton size="tiny" secondary @click="navigateTo(`/modules/${mod.id}`)">设置参数</NButton>
            <NButton size="tiny" quaternary @click="openCloneModal(mod)">复制一份</NButton>
            <NButton size="tiny" quaternary type="error" @click="handleArchive(mod)">删除</NButton>
          </NSpace>
        </NSpace>
      </NCard>
    </NSpace>

    <!-- Clone Modal -->
    <NModal
      :show="Boolean(cloneTarget)"
      preset="card"
      title="复制一份独立配置"
      style="width: 440px; max-width: 94vw"
      @update:show="(v) => !v && (cloneTarget = null)"
    >
      <NSpace vertical :size="12">
        <NAlert type="info" :show-icon="false">
          复制后两份模块可以设置不同的参数和开关，适合给不同订阅使用（如一个走直连、一个走代理）。
        </NAlert>
        <NInput v-model:value="cloneAlias" placeholder="给新副本起个名字" />
        <NSpace justify="end">
          <NButton @click="cloneTarget = null">取消</NButton>
          <NButton type="primary" :loading="cloning" @click="submitClone">确认复制</NButton>
        </NSpace>
      </NSpace>
    </NModal>

    <!-- 409 In-Use Modal -->
    <NModal
      :show="Boolean(conflictInfo)"
      preset="card"
      title="暂时不能删除"
      style="width: 480px; max-width: 94vw"
      @update:show="(v) => !v && (conflictInfo = null)"
    >
      <NSpace vertical :size="12">
        <NAlert type="warning" :show-icon="true">
          「{{ conflictInfo ? getModuleDisplayName(conflictInfo.module) : '' }}」还在以下订阅中使用，请先点进去把它从订阅中移出，再来删除。
        </NAlert>
        <div
          v-for="sub in conflictInfo?.subscriptions ?? []"
          :key="sub.id"
          class="modora-surface-card"
          style="
            padding: 10px 12px;
            display: flex;
            align-items: center;
            justify-content: space-between;
          "
        >
          <NText strong>{{ sub.name }}</NText>
          <NButton
            size="tiny"
            type="primary"
            @click="
              () => {
                conflictInfo = null
                navigateTo(`/subscriptions/${sub.id}`, { tab: 'members' })
              }
            "
          >
            去移出
          </NButton>
        </div>
      </NSpace>
    </NModal>

    <ImportModuleModal v-model:show="importModalOpen" />
  </NSpace>
</template>
