<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { NAlert, NButton, NEmpty, NSelect, NSpace, NTabPane, NTabs, NTag, NText, NTooltip, useMessage } from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import CreateSubscriptionModal from '../components/CreateSubscriptionModal.vue'
import TokenRevealModal from '../components/TokenRevealModal.vue'
import SubscriptionMembersTab from './SubscriptionMembersTab.vue'
import SubscriptionPublishTab from './SubscriptionPublishTab.vue'
import SubscriptionReleasesTab from './SubscriptionReleasesTab.vue'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo, useRouter } from '../composables/useRouter'
import type { AutoPublishPolicy } from '../types/domain'
import { copyTextToClipboard, formatLocalTime } from '../utils/format'

const store = useModoraStore()
const { route } = useRouter()
const message = useMessage()

const activeSubId = ref<string>('')
const activeTab = ref<'members' | 'publish' | 'releases'>('members')
const createModalOpen = ref(false)
const tokenReveal = ref({ show: false, title: '', value: '', desc: '' })
const rotatingToken = ref(false)

watch(
  () => [route.value.id, route.value.query.tab, store.subscriptions.value.length] as const,
  ([idParam, tabParam]) => {
    const subs = store.subscriptions.value
    if (subs.length === 0) {
      activeSubId.value = ''
      return
    }
    if (idParam && subs.some((s) => s.id === idParam)) {
      activeSubId.value = idParam
    } else if (!activeSubId.value || !subs.some((s) => s.id === activeSubId.value)) {
      activeSubId.value = subs[0].id
    }

    if (tabParam === 'members' || tabParam === 'publish' || tabParam === 'releases') {
      activeTab.value = tabParam
    }
  },
  { immediate: true },
)

const currentSub = computed(
  () => store.subscriptions.value.find((s) => s.id === activeSubId.value) ?? null,
)

const currentActiveRelease = computed(() => {
  if (!currentSub.value) return null
  const list = store.releasesBySub.value[currentSub.value.id] ?? []
  return list.find((r) => r.id === currentSub.value!.activeReleaseId) ?? null
})

function selectSubscription(id: string) {
  activeSubId.value = id
  navigateTo(`/subscriptions/${id}`, { tab: activeTab.value })
}

async function handlePolicyChange(val: AutoPublishPolicy) {
  if (!currentSub.value) return
  await store.updateSubscription(currentSub.value.id, { autoPublishPolicy: val })
  message.success('更新方式已保存')
}

async function handleCopyMaskedUrl() {
  if (!currentSub.value) return
  const ok = await copyTextToClipboard(currentSub.value.downloadUrlPreview)
  if (ok) {
    message.info('已复制链接预览（如需用于 Surge 的完整私密链接，请点击右侧重置链接）')
  }
}

async function handleRotateToken() {
  if (!currentSub.value) return
  rotatingToken.value = true
  try {
    const res = await store.rotateSubscriptionToken(currentSub.value.id)
    tokenReveal.value = {
      show: true,
      title: `已生成「${res.subscription.name}」的新链接`,
      value: res.oneTimeDownloadUrl,
      desc: '原来的旧链接已经失效，请把新链接复制到手机 Surge 中替换。',
    }
  } finally {
    rotatingToken.value = false
  }
}

function handleSubscriptionCreated(payload: {
  subscriptionId: string
  oneTimeUrl: string
  name: string
}) {
  tokenReveal.value = {
    show: true,
    title: `订阅「${payload.name}」已创建`,
    value: payload.oneTimeUrl,
    desc: '请复制下面的链接，在手机 Surge 里添加为远程模块即可。',
  }
  navigateTo(`/subscriptions/${payload.subscriptionId}`, { tab: 'members' })
}
</script>

<template>
  <NSpace vertical :size="16">
    <!-- Subscription Selector Bar -->
    <div
      style="
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        flex-wrap: wrap;
      "
    >
      <NSpace :size="8" wrap>
        <NButton
          v-for="sub in store.subscriptions.value"
          :key="sub.id"
          size="small"
          :type="sub.id === activeSubId ? 'primary' : 'default'"
          :secondary="sub.id !== activeSubId"
          @click="selectSubscription(sub.id)"
        >
          {{ sub.name }}
          <NTag
            v-if="sub.hasPendingDraft"
            size="tiny"
            type="warning"
            :bordered="false"
            style="margin-left: 6px"
          >
            有改动
          </NTag>
        </NButton>
      </NSpace>

      <NButton size="small" type="primary" secondary @click="createModalOpen = true">
        <template #icon>
          <AppIcons name="plus" :size="14" />
        </template>
        新建订阅
      </NButton>
    </div>

    <NEmpty
      v-if="!currentSub"
      description="还没有订阅，点右上角新建一个吧"
      style="padding: 48px 0"
    />

    <template v-else>
      <!-- Subscription Header Card -->
      <div class="modora-surface-card" style="padding: 16px 18px">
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
            <NSpace align="center" :size="8" wrap>
              <h1 style="margin: 0; font-size: 20px; font-weight: 700">{{ currentSub.name }}</h1>
              <NTag size="small" type="info" :bordered="false">
                Surge {{ currentSub.platform === 'ios' ? 'iOS' : 'Mac' }}
              </NTag>
              <NTag v-if="currentActiveRelease" size="small" type="success">
                第 {{ currentActiveRelease.seq }} 版已上线
              </NTag>
              <NTag v-else size="small">还没发布过</NTag>
              <NTag v-if="currentSub.hasPendingDraft" size="small" type="warning">
                有改动未发布
              </NTag>
            </NSpace>

            <div
              class="mono"
              style="
                margin-top: 10px;
                padding: 8px 10px;
                border-radius: 7px;
                background: var(--modora-bg-subtle);
                display: flex;
                align-items: center;
                gap: 8px;
                flex-wrap: wrap;
                font-size: 12.5px;
              "
            >
              <span style="color: var(--modora-text-muted)">订阅链接：</span>
              <span>{{ currentSub.downloadUrlPreview }}</span>
              <NButton size="tiny" secondary @click="handleCopyMaskedUrl">
                <template #icon>
                  <AppIcons name="copy" :size="13" />
                </template>
                复制
              </NButton>
              <NButton
                size="tiny"
                type="warning"
                secondary
                :loading="rotatingToken"
                @click="handleRotateToken"
              >
                <template #icon>
                  <AppIcons name="rotate" :size="13" />
                </template>
                重置链接
              </NButton>
            </div>
          </div>

          <div style="min-width: 190px">
            <NText depth="3" style="font-size: 12px; display: block; margin-bottom: 4px">
              自动更新设置
            </NText>
            <NSelect
              size="small"
              :value="currentSub.autoPublishPolicy"
              :options="[
                { label: '手动确认后再发布（推荐）', value: 'manual' },
                { label: '模块小更新时自动发布', value: 'safe' },
                { label: '已暂停自动发布', value: 'paused' },
              ]"
              @update:value="handlePolicyChange"
            />
          </div>
        </div>

        <div
          style="
            margin-top: 14px;
            padding-top: 12px;
            border-top: 1px solid var(--modora-border);
            display: grid;
            grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
            gap: 10px;
            font-size: 12px;
          "
        >
          <div>
            <NText depth="3" style="display: block">上次检查模块更新</NText>
            <span>{{ formatLocalTime(currentSub.lastUpstreamCheckAt) }}</span>
          </div>
          <div>
            <NText depth="3" style="display: block">上次发布上线</NText>
            <span>{{ formatLocalTime(currentSub.lastPublishedAt) }}</span>
          </div>
          <div>
            <NTooltip>
              <template #trigger>
                <span style="cursor: help">
                  <NText depth="3" style="display: block; text-decoration: underline dotted">
                    手机最近拉取
                  </NText>
                  <span>{{ formatLocalTime(currentSub.lastDownloadedAt) }}</span>
                </span>
              </template>
              指 Surge 客户端最近一次下载这个链接的时间；手机上有没有加载成功，请在 Surge App 里确认。
            </NTooltip>
          </div>
        </div>
      </div>

      <NAlert
        v-if="currentSub.autoPublishPolicy === 'paused'"
        type="info"
        :show-icon="false"
      >
        自动更新已暂停，需要你手动点「检查并发布」才会推送新内容给手机。
      </NAlert>

      <NTabs v-model:value="activeTab" type="line">
        <NTabPane name="members" :tab="`包含的模块 (${currentSub.members.length})`">
          <SubscriptionMembersTab
            :subscription="currentSub"
            @go-publish="activeTab = 'publish'"
          />
        </NTabPane>

        <NTabPane name="publish" tab="检查并发布">
          <SubscriptionPublishTab
            :subscription="currentSub"
            @published="activeTab = 'releases'"
          />
        </NTabPane>

        <NTabPane
          name="releases"
          :tab="`历史版本 (${(store.releasesBySub.value[currentSub.id] ?? []).length})`"
        >
          <SubscriptionReleasesTab :subscription="currentSub" />
        </NTabPane>
      </NTabs>
    </template>

    <CreateSubscriptionModal
      v-model:show="createModalOpen"
      @created="handleSubscriptionCreated"
    />

    <TokenRevealModal
      v-model:show="tokenReveal.show"
      :title="tokenReveal.title"
      :secret-value="tokenReveal.value"
      :description="tokenReveal.desc"
    />
  </NSpace>
</template>
