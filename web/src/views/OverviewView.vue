<script setup lang="ts">
import { computed, ref } from 'vue'
import { NButton, NCard, NEmpty, NSpace, NTag, NText, NTooltip, useMessage } from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import ImportModuleModal from '../components/ImportModuleModal.vue'
import { compileSubscriptionPreview } from '../api'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo } from '../composables/useRouter'
import { copyTextToClipboard, formatShortTime } from '../utils/format'
import { getModuleDisplayName } from '../utils/moduleDisplay'

const store = useModoraStore()
const message = useMessage()
const checkingUpdates = ref(false)
const importModalOpen = ref(false)

const candidateModules = computed(() =>
  store.modules.value.filter((m) => Boolean(m.candidateUpdate)),
)

const subscriptionSummaries = computed(() =>
  store.subscriptions.value.map((sub) => {
    const releases = store.releasesBySub.value[sub.id] ?? []
    const activeRel = releases.find((r) => r.id === sub.activeReleaseId) ?? null
    let errorCount = 0
    if (typeof sub.blockingErrorCount === 'number') {
      errorCount = sub.blockingErrorCount
    } else {
      const preview = compileSubscriptionPreview({
        subscription: sub,
        modulesById: store.modulesById.value,
        activeRelease: activeRel,
        policyAllowlist: store.policyAllowlist.value,
      })
      errorCount = preview.diagnostics.filter((d) => d.severity === 'error').length
    }
    return {
      sub,
      activeRel,
      errorCount,
    }
  }),
)

const todoCount = computed(
  () =>
    candidateModules.value.length +
    subscriptionSummaries.value.filter((s) => s.errorCount > 0).length,
)

async function handleCheckAllUpdates() {
  checkingUpdates.value = true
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
    checkingUpdates.value = false
  }
}

async function copyDownloadPreview(url: string) {
  const ok = await copyTextToClipboard(url)
  if (ok) {
    message.info('已复制链接预览（如需完整私密链接，请新建或重置链接）')
  } else {
    message.warning('自动复制失败，请手动选中链接复制')
  }
}
</script>

<template>
  <NSpace vertical :size="20">
    <!-- Top Header -->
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
        <h1 style="margin: 0; font-size: 22px; font-weight: 700">欢迎回来</h1>
        <NText depth="3" style="font-size: 13.5px">
          把常用的 Surge 模块合在一起，手机安装一次，以后改配置只需点一下发布。
        </NText>
      </div>
      <NSpace :size="8">
        <NButton size="small" :loading="checkingUpdates" @click="handleCheckAllUpdates">
          <template #icon>
            <AppIcons name="refresh" :size="14" />
          </template>
          检查模块更新
        </NButton>
        <NButton size="small" type="primary" @click="importModalOpen = true">
          <template #icon>
            <AppIcons name="plus" :size="14" />
          </template>
          导入模块
        </NButton>
      </NSpace>
    </div>

    <!-- 3-Step Quick Guide -->
    <div
      style="
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
        gap: 12px;
      "
    >
      <div class="modora-kpi-card" @click="importModalOpen = true">
        <NSpace align="center" :size="8">
          <NTag size="small" type="info" :bordered="false">第 1 步</NTag>
          <NText strong>导入模块</NText>
        </NSpace>
        <NText depth="3" style="font-size: 12.5px; display: block; margin-top: 8px">
          把平时用的 Surge 模块链接或文件加进来（当前已有 {{ store.modules.value.length }} 个）
        </NText>
      </div>

      <div class="modora-kpi-card" @click="navigateTo('/subscriptions')">
        <NSpace align="center" :size="8">
          <NTag size="small" type="info" :bordered="false">第 2 步</NTag>
          <NText strong>放进订阅并排序</NText>
        </NSpace>
        <NText depth="3" style="font-size: 12.5px; display: block; margin-top: 8px">
          挑选想要的模块加进同一个订阅，还能随时调整参数和先后顺序
        </NText>
      </div>

      <div
        class="modora-kpi-card"
        @click="
          store.subscriptions.value[0]
            ? navigateTo(`/subscriptions/${store.subscriptions.value[0].id}`, { tab: 'publish' })
            : navigateTo('/subscriptions')
        "
      >
        <NSpace align="center" :size="8">
          <NTag size="small" type="info" :bordered="false">第 3 步</NTag>
          <NText strong>发布，手机点刷新</NText>
        </NSpace>
        <NText depth="3" style="font-size: 12.5px; display: block; margin-top: 8px">
          确认没问题后点「发布到线上」，手机 Surge 刷新一下就会生效
        </NText>
      </div>
    </div>

    <!-- Unattended Mode Summary Strip -->
    <div
      v-if="store.unattendedStatus.value?.enabled || store.unattendedRuns.value.length > 0"
      class="modora-surface-card"
      style="
        padding: 12px 14px;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        flex-wrap: wrap;
      "
    >
      <NSpace align="center" :size="8" wrap>
        <NTag :type="store.unattendedStatus.value?.enabled ? 'success' : 'default'" size="small">
          {{ store.unattendedStatus.value?.enabled ? '无人值守已开启' : '无人值守已关闭' }}
        </NTag>
        <NText v-if="store.unattendedStatus.value?.last_run" depth="2" style="font-size: 12.5px">
          最近巡检：{{ formatShortTime(store.unattendedStatus.value.last_run.started_at) }}
          （发布 {{ store.unattendedStatus.value.last_run.published_count }} · 暂停 {{ store.unattendedStatus.value.last_run.paused_count }} · 失败 {{ store.unattendedStatus.value.last_run.failed_count }}）
        </NText>
        <NText v-else depth="3" style="font-size: 12.5px">尚未执行过自动巡检</NText>
      </NSpace>
      <NButton size="tiny" secondary @click="navigateTo('/system', { tab: 'unattended' })">
        管理无人值守
      </NButton>
    </div>

    <!-- My Subscriptions -->
    <div style="display: flex; flex-direction: column; gap: 12px">
      <div style="display: flex; align-items: center; justify-content: space-between">
        <NText strong style="font-size: 15px">我的订阅 ({{ subscriptionSummaries.length }})</NText>
        <NButton size="tiny" quaternary type="primary" @click="navigateTo('/subscriptions')">
          管理全部订阅 →
        </NButton>
      </div>

      <div class="modora-two-col">
        <NCard
          v-for="item in subscriptionSummaries"
          :key="item.sub.id"
          size="small"
          :title="item.sub.name"
        >
          <template #header-extra>
            <NSpace :size="6">
              <NTag v-if="item.errorCount > 0" size="small" type="error">
                有 {{ item.errorCount }} 个问题待处理
              </NTag>
              <NTag v-else-if="item.sub.hasPendingDraft" size="small" type="warning">
                有改动未发布
              </NTag>
              <NTag v-else-if="item.activeRel" size="small" type="success">
                已上线（第 {{ item.activeRel.seq }} 版）
              </NTag>
              <NTag v-else size="small">还没发布过</NTag>
            </NSpace>
          </template>

          <NSpace vertical :size="12">
            <div
              class="mono"
              style="
                font-size: 12px;
                padding: 8px 10px;
                border-radius: 6px;
                background: var(--modora-bg-subtle);
                display: flex;
                align-items: center;
                justify-content: space-between;
                gap: 8px;
              "
            >
              <span style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap">
                {{ item.sub.downloadUrlPreview }}
              </span>
              <NButton size="tiny" quaternary @click="copyDownloadPreview(item.sub.downloadUrlPreview)">
                <template #icon>
                  <AppIcons name="copy" :size="13" />
                </template>
              </NButton>
            </div>

            <div
              style="
                display: flex;
                align-items: center;
                justify-content: space-between;
                gap: 8px;
                flex-wrap: wrap;
                font-size: 12px;
              "
            >
              <NSpace :size="12" style="color: var(--modora-text-muted)">
                <span>包含 {{ item.sub.members.length }} 个模块</span>
                <span>发布于 {{ formatShortTime(item.sub.lastPublishedAt) }}</span>
                <NTooltip>
                  <template #trigger>
                    <span style="cursor: help; text-decoration: underline dotted">
                      手机拉取 {{ formatShortTime(item.sub.lastDownloadedAt) }}
                    </span>
                  </template>
                  手机曾在这个时间下载过订阅文件；是否成功加载请在手机 Surge 里确认。
                </NTooltip>
              </NSpace>

              <NSpace :size="6">
                <NButton
                  size="small"
                  secondary
                  @click="navigateTo(`/subscriptions/${item.sub.id}`, { tab: 'members' })"
                >
                  管理模块
                </NButton>
                <NButton
                  size="small"
                  :type="item.errorCount > 0 ? 'error' : 'primary'"
                  @click="navigateTo(`/subscriptions/${item.sub.id}`, { tab: 'publish' })"
                >
                  {{ item.errorCount > 0 ? '去修复问题' : '检查并发布' }}
                </NButton>
              </NSpace>
            </div>
          </NSpace>
        </NCard>
      </div>
    </div>

    <!-- Bottom Grid: Actionable Todos + Recent Activity -->
    <div class="modora-two-col">
      <NCard size="small" :title="`待处理事项 (${todoCount})`">
        <NEmpty
          v-if="todoCount === 0"
          description="一切正常，目前没有需要处理的更新或错误"
          size="small"
        />
        <div v-else style="display: flex; flex-direction: column; gap: 10px">
          <div
            v-for="item in subscriptionSummaries.filter((s) => s.errorCount > 0)"
            :key="item.sub.id"
            class="modora-surface-card"
            style="padding: 10px 12px"
          >
            <NSpace align="center" justify="space-between">
              <NSpace align="center" :size="8">
                <NTag size="small" type="error">无法发布</NTag>
                <NText strong>{{ item.sub.name }}</NText>
              </NSpace>
              <NButton
                size="tiny"
                type="error"
                secondary
                @click="navigateTo(`/subscriptions/${item.sub.id}`, { tab: 'publish' })"
              >
                去看看怎么修
              </NButton>
            </NSpace>
            <NText depth="3" style="font-size: 12.5px; display: block; margin-top: 6px">
              有 {{ item.errorCount }} 个问题需要处理（线上正在使用的旧版本不受影响）
            </NText>
          </div>

          <div
            v-for="mod in candidateModules"
            :key="mod.id"
            class="modora-surface-card"
            style="padding: 10px 12px"
          >
            <NSpace align="center" justify="space-between">
              <NSpace align="center" :size="8">
                <NTag size="small" type="info">有新版本</NTag>
                <NText strong>{{ getModuleDisplayName(mod) }}</NText>
              </NSpace>
              <NButton
                size="tiny"
                type="primary"
                secondary
                @click="navigateTo(`/modules/${mod.id}`, { tab: 'updates' })"
              >
                看看改了什么
              </NButton>
            </NSpace>
            <NText depth="3" style="font-size: 12.5px; display: block; margin-top: 6px">
              {{ mod.candidateUpdate?.summary }}
            </NText>
          </div>
        </div>
      </NCard>

      <NCard size="small" title="最近动态">
        <template #header-extra>
          <NButton size="tiny" quaternary @click="navigateTo('/system', { tab: 'audit' })">
            查看全部
          </NButton>
        </template>
        <div style="display: flex; flex-direction: column; gap: 8px">
          <div
            v-for="evt in store.auditEvents.value.slice(0, 5)"
            :key="evt.id"
            style="
              display: flex;
              align-items: flex-start;
              justify-content: space-between;
              gap: 10px;
              padding-bottom: 8px;
              border-bottom: 1px solid var(--modora-border);
              font-size: 12.5px;
            "
          >
            <div>
              <NText strong>{{ evt.targetLabel }}</NText>
              <div style="color: var(--modora-text-muted); font-size: 12px; margin-top: 2px">
                {{ evt.detail }}
              </div>
            </div>
            <NText depth="3" class="mono" style="font-size: 11px; flex-shrink: 0">
              {{ formatShortTime(evt.createdAt) }}
            </NText>
          </div>
        </div>
      </NCard>
    </div>

    <ImportModuleModal v-model:show="importModalOpen" />
  </NSpace>
</template>
