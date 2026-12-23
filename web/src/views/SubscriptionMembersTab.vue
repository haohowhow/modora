<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NCheckbox,
  NDrawer,
  NDrawerContent,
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
import { useBreakpoint } from '../composables/useBreakpoint'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo } from '../composables/useRouter'
import { formatSingleLineDesc, parseArgumentsDesc } from '../utils/argumentsDesc'
import { getModuleDisplayName } from '../utils/moduleDisplay'
import type { Subscription, SubscriptionMember } from '../types/domain'

const props = defineProps<{
  subscription: Subscription
}>()

const emit = defineEmits<{
  goPublish: []
}>()

const store = useModoraStore()
const { isMobile } = useBreakpoint(960)
const message = useMessage()

const draftMembers = ref<SubscriptionMember[]>([])
const saving = ref(false)
const addModalOpen = ref(false)
const dragIndex = ref<number | null>(null)
const dragOverIndex = ref<number | null>(null)

const overrideMemberIndex = ref<number | null>(null)
const overrideInputs = ref<Record<string, string>>({})
const overrideEnabled = ref<Record<string, boolean>>({})
const storedMaskedOverride = ref<Record<string, boolean>>({})
const dirtySensitiveOverride = ref<Record<string, boolean>>({})
const SENSITIVE_MASK = '••••••••'

const emptyConfirmOpen = ref(false)
const emptyAckChecked = ref(false)
const pendingRemoveIndex = ref<number | null>(null)

function syncFromProps() {
  draftMembers.value = [...props.subscription.members]
    .sort((a, b) => a.position - b.position)
    .map((m, idx) => ({
      instanceId: m.instanceId,
      position: idx,
      enabled: m.enabled,
      overrides: { ...m.overrides },
    }))
}

watch(
  () => [props.subscription.id, props.subscription.draftRevision],
  syncFromProps,
  { immediate: true },
)

const isDirty = computed(() => {
  const orig = [...props.subscription.members].sort((a, b) => a.position - b.position)
  return JSON.stringify(orig) !== JSON.stringify(draftMembers.value)
})

const availableToAdd = computed(() => {
  const presentIds = new Set(draftMembers.value.map((m) => m.instanceId))
  return store.modules.value.filter((m) => !presentIds.has(m.id))
})

const overrideTargetModule = computed(() => {
  if (overrideMemberIndex.value === null) return null
  const mem = draftMembers.value[overrideMemberIndex.value]
  return mem ? store.modulesById.value.get(mem.instanceId) ?? null : null
})

const overrideArgsDoc = computed(() => {
  const mod = overrideTargetModule.value
  if (!mod) return null
  return parseArgumentsDesc(
    mod.argumentsDesc,
    mod.argumentDefs.map((d) => d.name),
  )
})

function memberDisplayName(instanceId: string): string {
  const mod = store.modulesById.value.get(instanceId)
  return mod ? getModuleDisplayName(mod) : instanceId
}

function memberSingleLineDesc(instanceId: string): string {
  const mod = store.modulesById.value.get(instanceId)
  return mod ? formatSingleLineDesc(mod.upstreamDesc) : ''
}

function moveMember(fromIdx: number, toIdx: number) {
  if (toIdx < 0 || toIdx >= draftMembers.value.length || fromIdx === toIdx) return
  const next = [...draftMembers.value]
  const [moved] = next.splice(fromIdx, 1)
  next.splice(toIdx, 0, moved)
  draftMembers.value = next.map((m, idx) => ({ ...m, position: idx }))
}

function onDragStart(idx: number) {
  dragIndex.value = idx
}

function onDragOver(e: DragEvent, idx: number) {
  e.preventDefault()
  dragOverIndex.value = idx
}

function onDrop(idx: number) {
  if (dragIndex.value !== null) {
    moveMember(dragIndex.value, idx)
  }
  dragIndex.value = null
  dragOverIndex.value = null
}

function onDragEnd() {
  dragIndex.value = null
  dragOverIndex.value = null
}

function requestRemoveMember(idx: number) {
  if (draftMembers.value.length === 1) {
    pendingRemoveIndex.value = idx
    emptyAckChecked.value = false
    emptyConfirmOpen.value = true
    return
  }
  draftMembers.value.splice(idx, 1)
  draftMembers.value = draftMembers.value.map((m, i) => ({ ...m, position: i }))
}

function confirmRemoveLastMember() {
  if (pendingRemoveIndex.value !== null) {
    draftMembers.value.splice(pendingRemoveIndex.value, 1)
  }
  emptyConfirmOpen.value = false
  pendingRemoveIndex.value = null
}

function addModuleToDraft(instanceId: string) {
  draftMembers.value.push({
    instanceId,
    position: draftMembers.value.length,
    enabled: true,
    overrides: {},
  })
  addModalOpen.value = false
}

function openOverrideDrawer(idx: number) {
  const mem = draftMembers.value[idx]
  const mod = store.modulesById.value.get(mem.instanceId)
  if (!mod) return
  overrideMemberIndex.value = idx
  const nextEn: Record<string, boolean> = {}
  const nextIn: Record<string, string> = {}
  const nextMasked: Record<string, boolean> = {}
  const nextDirty: Record<string, boolean> = {}
  for (const def of mod.argumentDefs) {
    const hasOv = Object.prototype.hasOwnProperty.call(mem.overrides, def.name)
    const isSens = mod.sensitiveArgs.includes(def.name)
    nextEn[def.name] = hasOv
    nextDirty[def.name] = false
    if (isSens) {
      const ovVal = hasOv ? mem.overrides[def.name] : ''
      nextMasked[def.name] = hasOv && ovVal === SENSITIVE_MASK
      nextIn[def.name] = hasOv && ovVal !== SENSITIVE_MASK ? ovVal : ''
    } else {
      nextMasked[def.name] = false
      const instVal = Object.prototype.hasOwnProperty.call(mod.customValues, def.name)
        ? mod.customValues[def.name]
        : def.defaultValue ?? ''
      nextIn[def.name] = hasOv ? mem.overrides[def.name] : instVal
    }
  }
  overrideEnabled.value = nextEn
  overrideInputs.value = nextIn
  storedMaskedOverride.value = nextMasked
  dirtySensitiveOverride.value = nextDirty
}

function updateOverrideInput(name: string, val: string) {
  overrideInputs.value[name] = val
  if (storedMaskedOverride.value[name]) {
    dirtySensitiveOverride.value[name] = true
  }
}

function applyOverridesToDraft() {
  if (overrideMemberIndex.value === null) return
  const mem = draftMembers.value[overrideMemberIndex.value]
  const mod = store.modulesById.value.get(mem.instanceId)
  if (!mod) return

  const nextOverrides: Record<string, string> = {}
  for (const def of mod.argumentDefs) {
    if (!overrideEnabled.value[def.name]) continue
    const isSens = mod.sensitiveArgs.includes(def.name)
    if (isSens && storedMaskedOverride.value[def.name] && !dirtySensitiveOverride.value[def.name]) {
      nextOverrides[def.name] = SENSITIVE_MASK
      continue
    }
    const val = overrideInputs.value[def.name] ?? ''
    if (isSens && val === SENSITIVE_MASK) {
      message.warning(`敏感参数「${def.name}」不能填入占位掩码，请输入真实值或点击留空`)
      return
    }
    nextOverrides[def.name] = val
  }
  mem.overrides = nextOverrides
  overrideMemberIndex.value = null
  message.info('已更新此订阅的专用参数，记得点击下方「保存草稿」')
}

async function saveMembers() {
  saving.value = true
  try {
    await store.updateSubscriptionMembers(
      props.subscription.id,
      draftMembers.value,
      props.subscription.draftRevision,
    )
    message.success('模块顺序已保存（点击「检查并发布」才会推送到手机）')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    saving.value = false
  }
}
</script>

<template>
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
        排在越上面的规则优先级越高。调整后先点保存，再去「检查并发布」推送给手机。
      </NText>
      <NSpace :size="8">
        <NButton size="small" secondary @click="addModalOpen = true">
          <template #icon>
            <AppIcons name="plus" :size="14" />
          </template>
          添加模块
        </NButton>
        <NButton v-if="!isDirty" size="small" type="primary" @click="emit('goPublish')">
          去检查并发布 →
        </NButton>
      </NSpace>
    </div>

    <NEmpty
      v-if="draftMembers.length === 0"
      description="这个订阅里还没有任何模块"
      style="padding: 36px 0"
    >
      <template #extra>
        <NButton size="small" type="primary" @click="addModalOpen = true">添加一个模块</NButton>
      </template>
    </NEmpty>

    <div v-else style="display: flex; flex-direction: column; gap: 10px">
      <div
        v-for="(mem, idx) in draftMembers"
        :key="mem.instanceId"
        class="modora-member-row"
        :class="{
          'is-dragging': dragIndex === idx,
          'is-drag-over': dragOverIndex === idx && dragIndex !== idx,
        }"
        :draggable="!isMobile"
        @dragstart="onDragStart(idx)"
        @dragover="(e) => onDragOver(e, idx)"
        @drop="onDrop(idx)"
        @dragend="onDragEnd"
      >
        <div style="display: flex; align-items: center; gap: 10px; min-width: 0; flex: 1">
          <span
            v-if="!isMobile"
            style="cursor: grab; color: var(--modora-text-subtle); display: flex"
            title="按住拖动调整顺序"
          >
            <AppIcons name="grip" :size="16" />
          </span>
          <NTag size="small" :bordered="false" class="mono">{{ idx + 1 }}</NTag>

          <div style="min-width: 0; flex: 1">
            <NSpace align="center" :size="6" wrap>
              <NButton
                text
                type="primary"
                style="font-weight: 600; font-size: 13.5px; text-align: left; white-space: normal; height: auto"
                @click="navigateTo(`/modules/${mem.instanceId}`)"
              >
                {{ memberDisplayName(mem.instanceId) }}
              </NButton>
              <NTag
                v-if="!store.modulesById.value.get(mem.instanceId)?.enabled"
                size="tiny"
                type="warning"
              >
                模块库中已关闭
              </NTag>
              <NTag
                v-if="Object.keys(mem.overrides).length > 0"
                size="tiny"
                type="info"
              >
                已单独改 {{ Object.keys(mem.overrides).length }} 个参数
              </NTag>
              <NTag
                v-if="store.modulesById.value.get(mem.instanceId)?.candidateUpdate"
                size="tiny"
                type="info"
              >
                有新版本
              </NTag>
            </NSpace>
            <NText depth="3" style="font-size: 12px; display: block; margin-top: 2px">
              {{ memberSingleLineDesc(mem.instanceId) || '暂无简介' }}
            </NText>
          </div>
        </div>

        <NSpace align="center" :size="6" wrap>
          <NSwitch v-model:value="mem.enabled" size="small" />
          <NButton
            size="tiny"
            secondary
            :disabled="(store.modulesById.value.get(mem.instanceId)?.argumentDefs.length ?? 0) === 0"
            @click="openOverrideDrawer(idx)"
          >
            单独改参数
          </NButton>
          <NButton
            size="tiny"
            quaternary
            :disabled="idx === 0"
            title="上移"
            @click="moveMember(idx, idx - 1)"
          >
            <template #icon>
              <AppIcons name="arrowUp" :size="13" />
            </template>
          </NButton>
          <NButton
            size="tiny"
            quaternary
            :disabled="idx === draftMembers.length - 1"
            title="下移"
            @click="moveMember(idx, idx + 1)"
          >
            <template #icon>
              <AppIcons name="arrowDown" :size="13" />
            </template>
          </NButton>
          <NButton size="tiny" quaternary type="error" @click="requestRemoveMember(idx)">
            移出
          </NButton>
        </NSpace>
      </div>
    </div>

    <!-- Dirty Save Bar -->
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
      <NText strong style="font-size: 13px">
        你调整了模块列表或顺序，记得保存（不会立即影响手机端当前配置）
      </NText>
      <NSpace :size="8">
        <NButton size="small" @click="syncFromProps">撤销调整</NButton>
        <NButton size="small" type="primary" :loading="saving" @click="saveMembers">
          保存草稿
        </NButton>
      </NSpace>
    </div>

    <!-- Add Module Modal -->
    <NModal
      v-model:show="addModalOpen"
      preset="card"
      title="往订阅里添加模块"
      style="width: 500px; max-width: 94vw"
    >
      <NEmpty
        v-if="availableToAdd.length === 0"
        description="模块库里的所有模块都已经在这个订阅里了"
        size="small"
      />
      <div v-else style="display: flex; flex-direction: column; gap: 8px; max-height: 400px; overflow: auto">
        <div
          v-for="mod in availableToAdd"
          :key="mod.id"
          class="modora-surface-card"
          style="
            padding: 10px 12px;
            display: flex;
            align-items: center;
            justify-content: space-between;
            gap: 10px;
          "
        >
          <div style="min-width: 0">
            <NText strong>{{ getModuleDisplayName(mod) }}</NText>
            <NText depth="3" style="font-size: 12px; display: block">
              {{ formatSingleLineDesc(mod.upstreamDesc) || `${mod.argumentDefs.length} 个可调参数` }}
            </NText>
          </div>
          <NButton size="small" type="primary" secondary @click="addModuleToDraft(mod.id)">
            加入
          </NButton>
        </div>
      </div>
    </NModal>

    <!-- Subscription Override Drawer -->
    <NDrawer
      :show="overrideMemberIndex !== null"
      :width="isMobile ? '94vw' : 430"
      @update:show="(v) => !v && (overrideMemberIndex = null)"
    >
      <NDrawerContent
        :title="`单独调整参数 · ${overrideTargetModule ? getModuleDisplayName(overrideTargetModule) : ''}`"
        closable
      >
        <NSpace vertical :size="14">
          <NAlert type="info" :show-icon="false">
            在这里修改只会影响「{{ subscription.name }}」这一个订阅，不会影响其他订阅；关闭开关则会继续沿用模块库的默认设置。
          </NAlert>

          <div
            v-for="def in overrideTargetModule?.argumentDefs ?? []"
            :key="def.name"
            class="modora-surface-card"
            style="padding: 12px"
          >
            <NSpace align="center" justify="space-between" style="margin-bottom: 6px">
              <span class="mono" style="font-weight: 700; word-break: break-word">{{ def.name }}</span>
              <NSwitch v-model:value="overrideEnabled[def.name]" size="small">
                <template #checked>单独设置</template>
                <template #unchecked>用默认</template>
              </NSwitch>
            </NSpace>
            <NText
              v-if="overrideArgsDoc?.byArg[def.name]?.summary"
              depth="2"
              style="font-size: 12px; display: block; margin-bottom: 4px"
            >
              {{ overrideArgsDoc.byArg[def.name].summary }}
            </NText>
            <NText depth="3" style="font-size: 11.5px; display: block; margin-bottom: 6px">
              继承值：{{
                overrideTargetModule &&
                Object.prototype.hasOwnProperty.call(overrideTargetModule.customValues, def.name)
                  ? (overrideTargetModule.customValues[def.name] || '（空）')
                  : (def.hasDefault ? (def.defaultValue || '（空）') : '未填写')
              }}
            </NText>
            <NSpace :wrap="false" align="center" :size="6">
              <NInput
                :value="overrideInputs[def.name]"
                :type="overrideTargetModule?.sensitiveArgs.includes(def.name) ? 'password' : 'text'"
                show-password-on="click"
                size="small"
                class="mono"
                style="flex: 1"
                :disabled="!overrideEnabled[def.name]"
                :placeholder="
                  storedMaskedOverride[def.name] && !dirtySensitiveOverride[def.name]
                    ? '已加密保存（输入新值以替换）'
                    : '输入当前订阅专用的参数值'
                "
                @update:value="(val) => updateOverrideInput(def.name, val)"
              />
              <NButton
                size="small"
                secondary
                :disabled="!overrideEnabled[def.name]"
                @click="updateOverrideInput(def.name, '')"
              >
                留空
              </NButton>
            </NSpace>
          </div>

          <NSpace justify="end">
            <NButton @click="overrideMemberIndex = null">取消</NButton>
            <NButton type="primary" @click="applyOverridesToDraft">应用</NButton>
          </NSpace>
        </NSpace>
      </NDrawerContent>
    </NDrawer>

    <!-- Confirm Removing Last Module -->
    <NModal
      v-model:show="emptyConfirmOpen"
      preset="card"
      title="确认移出最后一个模块"
      style="width: 460px; max-width: 94vw"
    >
      <NSpace vertical :size="14">
        <NAlert type="warning" title="清空订阅提示">
          移出后这个订阅将变成空白订阅（没有任何规则）。发布空白订阅前，建议先在手机 Surge 里关闭这个聚合模块以免异常。
        </NAlert>
        <NCheckbox v-model:checked="emptyAckChecked">
          我知道这会清空当前订阅（模块本身还会保留在「模块库」里，不会删除）
        </NCheckbox>
        <NSpace justify="end">
          <NButton @click="emptyConfirmOpen = false">取消</NButton>
          <NButton
            type="error"
            :disabled="!emptyAckChecked"
            @click="confirmRemoveLastMember"
          >
            确认移出
          </NButton>
        </NSpace>
      </NSpace>
    </NModal>
  </NSpace>
</template>
