<script setup lang="ts">
import { computed, ref } from 'vue'
import { NAlert, NButton, NCard, NEmpty, NModal, NSpace, NTag, NText, useMessage } from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import CodeViewer from '../components/CodeViewer.vue'
import DiffViewer from '../components/DiffViewer.vue'
import { computeDiff } from '../api'
import { useBreakpoint } from '../composables/useBreakpoint'
import { useModoraStore } from '../composables/useModoraStore'
import type { ReleaseRecord, Subscription } from '../types/domain'
import { formatLocalTime, shortHash } from '../utils/format'

const props = defineProps<{
  subscription: Subscription
}>()

const store = useModoraStore()
const { isMobile } = useBreakpoint(960)
const message = useMessage()

const detailRelease = ref<ReleaseRecord | null>(null)
const rollbackTarget = ref<ReleaseRecord | null>(null)
const rollingBack = ref(false)

const releases = computed(() => store.releasesBySub.value[props.subscription.id] ?? [])
const activeRelease = computed(
  () => releases.value.find((r) => r.id === props.subscription.activeReleaseId) ?? null,
)

const rollbackDiff = computed(() => {
  if (!rollbackTarget.value) return []
  return computeDiff(activeRelease.value?.artifact ?? '', rollbackTarget.value.artifact)
})

const detailDiff = computed(() => {
  if (!detailRelease.value) return []
  return computeDiff(activeRelease.value?.artifact ?? '', detailRelease.value.artifact)
})

async function handleTogglePin(rel: ReleaseRecord) {
  try {
    const updated = await store.togglePinRelease(props.subscription.id, rel.id)
    message.success(updated.pinned ? `已收藏第 ${updated.seq} 版（不会自动清理）` : `已取消收藏第 ${updated.seq} 版`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  }
}

async function confirmRollback() {
  if (!rollbackTarget.value) return
  rollingBack.value = true
  try {
    const res = await store.rollbackSubscription(props.subscription.id, rollbackTarget.value.id)
    message.success(
      `已恢复到第 ${rollbackTarget.value.seq} 版（生成第 ${res.release.seq} 版），手机刷新一下即可回退`,
    )
    rollbackTarget.value = null
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    rollingBack.value = false
  }
}
</script>

<template>
  <NSpace vertical :size="14">
    <NAlert
      :type="subscription.hasPendingDraft ? 'warning' : 'success'"
      :title="
        activeRelease
          ? `手机端当前使用的是：第 ${activeRelease.seq} 版`
          : '这个订阅还没有发布过任何版本'
      "
    >
      {{
        subscription.hasPendingDraft
          ? '你最近有修改还没发布；如果先恢复旧版，你正在改的草稿也会保留下来不会丢失。'
          : '当前线上版本和草稿内容完全一致。'
      }}
    </NAlert>

    <NEmpty
      v-if="releases.length === 0"
      description="还没有历史版本，去「检查并发布」发布第一版吧"
      style="padding: 36px 0"
    />

    <!-- Desktop Release Table -->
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
            <th style="padding: 10px 14px">版本号</th>
            <th style="padding: 10px">包含模块</th>
            <th style="padding: 10px">发布时间</th>
            <th style="padding: 10px 14px; text-align: right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="rel in releases"
            :key="rel.id"
            style="border-bottom: 1px solid var(--modora-border)"
          >
            <td style="padding: 12px 14px">
              <NSpace align="center" :size="6">
                <span style="font-weight: 700">第 {{ rel.seq }} 版</span>
                <NTag v-if="rel.id === subscription.activeReleaseId" size="tiny" type="success">
                  正在使用
                </NTag>
                <NTag v-if="rel.rollbackFromSeq" size="tiny" type="warning">
                  从第 {{ rel.rollbackFromSeq }} 版恢复
                </NTag>
                <NTag v-if="rel.pinned" size="tiny" type="info">已收藏</NTag>
              </NSpace>
            </td>
            <td style="padding: 12px 10px">{{ rel.inputSnapshot.length }} 个模块</td>
            <td style="padding: 12px 10px">{{ formatLocalTime(rel.createdAt) }}</td>
            <td style="padding: 12px 14px; text-align: right; white-space: nowrap">
              <NSpace justify="end" :size="6">
                <NButton size="tiny" secondary @click="detailRelease = rel">查看内容</NButton>
                <NButton size="tiny" quaternary @click="handleTogglePin(rel)">
                  <template #icon>
                    <AppIcons name="pin" :size="13" />
                  </template>
                  {{ rel.pinned ? '取消收藏' : '收藏' }}
                </NButton>
                <NButton
                  v-if="rel.id !== subscription.activeReleaseId"
                  size="tiny"
                  type="warning"
                  secondary
                  @click="rollbackTarget = rel"
                >
                  恢复到此版本
                </NButton>
              </NSpace>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- Mobile Release Cards -->
    <NSpace v-else vertical :size="10">
      <NCard v-for="rel in releases" :key="rel.id" size="small">
        <template #header>
          <NSpace align="center" :size="6">
            <span>第 {{ rel.seq }} 版</span>
            <NTag v-if="rel.id === subscription.activeReleaseId" size="tiny" type="success">
              正在使用
            </NTag>
            <NTag v-if="rel.rollbackFromSeq" size="tiny" type="warning">
              恢复自第 {{ rel.rollbackFromSeq }} 版
            </NTag>
          </NSpace>
        </template>
        <NSpace vertical :size="6">
          <NText depth="3" style="font-size: 12px">
            {{ rel.inputSnapshot.length }} 个模块 · {{ formatLocalTime(rel.createdAt) }}
          </NText>
          <NSpace justify="end" :size="6">
            <NButton size="tiny" secondary @click="detailRelease = rel">查看</NButton>
            <NButton size="tiny" quaternary @click="handleTogglePin(rel)">
              {{ rel.pinned ? '取消收藏' : '收藏' }}
            </NButton>
            <NButton
              v-if="rel.id !== subscription.activeReleaseId"
              size="tiny"
              type="warning"
              secondary
              @click="rollbackTarget = rel"
            >
              恢复到此版
            </NButton>
          </NSpace>
        </NSpace>
      </NCard>
    </NSpace>

    <!-- Release Detail Modal -->
    <NModal
      :show="Boolean(detailRelease)"
      preset="card"
      :title="`第 ${detailRelease?.seq ?? ''} 版内容`"
      style="width: 760px; max-width: 95vw"
      @update:show="(v) => !v && (detailRelease = null)"
    >
      <NSpace v-if="detailRelease" vertical :size="14">
        <CodeViewer
          :content="detailRelease.artifact"
          :title="`第 ${detailRelease.seq} 版文件内容（校验码 ${shortHash(detailRelease.sha256, 8)}）`"
          max-height="280px"
        />
        <DiffViewer
          v-if="detailRelease.id !== subscription.activeReleaseId"
          :lines="detailDiff"
          title="与当前正在使用版本的区别"
          max-height="240px"
        />
      </NSpace>
    </NModal>

    <!-- Rollback Confirmation Modal -->
    <NModal
      :show="Boolean(rollbackTarget)"
      preset="card"
      :title="`确认恢复到第 ${rollbackTarget?.seq ?? ''} 版`"
      style="width: 700px; max-width: 95vw"
      @update:show="(v) => !v && (rollbackTarget = null)"
    >
      <NSpace v-if="rollbackTarget" vertical :size="14">
        <NAlert type="warning" title="恢复说明">
          恢复后订阅链接不用修改，手机 Surge 刷新一次就会切回这个版本。为防止自动更新覆盖，系统会自动暂停定时更新，同时你正在修改的草稿也会保留。
        </NAlert>
        <DiffViewer
          :lines="rollbackDiff"
          :title="`当前版本 → 第 ${rollbackTarget.seq} 版变化预览`"
          max-height="300px"
        />
        <NSpace justify="end">
          <NButton @click="rollbackTarget = null">取消</NButton>
          <NButton type="warning" :loading="rollingBack" @click="confirmRollback">
            确认恢复到此版本
          </NButton>
        </NSpace>
      </NSpace>
    </NModal>
  </NSpace>
</template>
