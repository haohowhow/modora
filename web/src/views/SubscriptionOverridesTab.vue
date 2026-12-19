<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NEmpty,
  NInput,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  NText,
  useMessage,
} from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import { useModoraStore } from '../composables/useModoraStore'
import type { OverrideRule, Subscription } from '../types/domain'

const props = defineProps<{
  subscription: Subscription
}>()

const emit = defineEmits<{
  goPublish: []
}>()

const store = useModoraStore()
const message = useMessage()

const draftRules = ref<OverrideRule[]>([])
const saving = ref(false)

const sectionOptions = [
  'Rule',
  'URL Rewrite',
  'Header Rewrite',
  'Body Rewrite',
  'Map Local',
  'Host',
  'Script',
  'MITM',
  'General',
  'Panel',
  'SSID Setting',
].map((s) => ({ label: s, value: s }))

const actionOptions = [
  { label: '追加 (append)', value: 'append' },
  { label: '替换 (replace)', value: 'replace' },
  { label: '移除 (remove)', value: 'remove' },
]

const matchTypeOptions = [
  { label: '包含 (contains)', value: 'contains' },
  { label: '精确 (exact)', value: 'exact' },
  { label: '正则 (regex)', value: 'regex' },
]

function syncFromProps() {
  draftRules.value = (props.subscription.overrides ?? []).map((r) => ({ ...r }))
}

watch(
  () => [props.subscription.id, props.subscription.draftRevision],
  syncFromProps,
  { immediate: true },
)

const isDirty = computed(
  () => JSON.stringify(props.subscription.overrides ?? []) !== JSON.stringify(draftRules.value),
)

function addRule() {
  draftRules.value.push({
    id: `ov_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`,
    enabled: true,
    section: 'Rule',
    action: 'append',
    matchType: 'contains',
    match: '',
    value: '',
    comment: '',
  })
}

function removeRule(idx: number) {
  draftRules.value.splice(idx, 1)
}

function moveRule(from: number, to: number) {
  if (to < 0 || to >= draftRules.value.length || from === to) return
  const next = [...draftRules.value]
  const [moved] = next.splice(from, 1)
  next.splice(to, 0, moved)
  draftRules.value = next
}

async function saveOverrides() {
  saving.value = true
  try {
    await store.updateSubscriptionOverrides(
      props.subscription.id,
      draftRules.value,
      props.subscription.draftRevision,
    )
    message.success('本地覆写已保存，去「检查并发布」可查看命中统计')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <NSpace vertical :size="14">
    <NAlert type="info" :show-icon="false">
      在不改动上游模块原文的前提下，对合并后的最终结果做局部追加、替换或删除。预览发布时会显示每条规则的命中次数。
    </NAlert>

    <div style="display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap">
      <NText depth="2" style="font-size: 13px">
        共 {{ draftRules.length }} 条本地覆写规则（按从上到下顺序执行）
      </NText>
      <NSpace :size="8">
        <NButton size="small" secondary @click="addRule">
          <template #icon>
            <AppIcons name="plus" :size="14" />
          </template>
          新增覆写规则
        </NButton>
        <NButton v-if="!isDirty" size="small" type="primary" @click="emit('goPublish')">
          去预览命中统计 →
        </NButton>
      </NSpace>
    </div>

    <NEmpty
      v-if="draftRules.length === 0"
      description="还没有本地覆写规则，点击右上角即可添加"
      style="padding: 36px 0"
    />

    <div v-else style="display: flex; flex-direction: column; gap: 10px">
      <div
        v-for="(rule, idx) in draftRules"
        :key="rule.id"
        class="modora-surface-card"
        style="padding: 12px 14px; display: flex; flex-direction: column; gap: 10px"
      >
        <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap">
          <NSpace align="center" :size="8">
            <NTag size="small" :bordered="false" class="mono">#{{ idx + 1 }}</NTag>
            <NSwitch v-model:value="rule.enabled" size="small" />
            <NSelect v-model:value="rule.section" size="small" :options="sectionOptions" style="width: 145px" />
            <NSelect v-model:value="rule.action" size="small" :options="actionOptions" style="width: 145px" />
          </NSpace>
          <NSpace :size="4">
            <NButton size="tiny" quaternary :disabled="idx === 0" @click="moveRule(idx, idx - 1)">
              <template #icon><AppIcons name="arrowUp" :size="13" /></template>
            </NButton>
            <NButton size="tiny" quaternary :disabled="idx === draftRules.length - 1" @click="moveRule(idx, idx + 1)">
              <template #icon><AppIcons name="arrowDown" :size="13" /></template>
            </NButton>
            <NButton size="tiny" quaternary type="error" @click="removeRule(idx)">删除</NButton>
          </NSpace>
        </div>

        <div
          v-if="rule.action === 'remove' || rule.action === 'replace'"
          style="display: flex; gap: 8px; flex-wrap: wrap; align-items: center"
        >
          <NSelect v-model:value="rule.matchType" size="small" :options="matchTypeOptions" style="width: 150px" />
          <NInput
            v-model:value="rule.match"
            size="small"
            class="mono"
            style="flex: 1; min-width: 220px"
            placeholder="匹配内容或正则，例如 ad.example.com"
          />
        </div>

        <NInput
          v-if="rule.action === 'append' || rule.action === 'replace'"
          v-model:value="rule.value"
          size="small"
          class="mono"
          :placeholder="
            rule.action === 'append'
              ? '要追加的配置行，例如 DOMAIN,extra.example.com,REJECT'
              : '替换后的内容'
          "
        />

        <NInput
          v-model:value="rule.comment"
          size="small"
          placeholder="备注说明（可选，会显示在命中统计中）"
        />
      </div>
    </div>

    <div
      v-if="isDirty"
      class="modora-surface-card"
      style="
        padding: 12px 14px;
        border-color: var(--modora-accent);
        background: var(--modora-accent-soft);
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
      "
    >
      <NText strong style="font-size: 13px">覆写规则有改动，保存后再去「检查并发布」预览效果</NText>
      <NSpace :size="8">
        <NButton size="small" @click="syncFromProps">撤销调整</NButton>
        <NButton size="small" type="primary" :loading="saving" @click="saveOverrides">
          保存覆写
        </NButton>
      </NSpace>
    </div>
  </NSpace>
</template>
