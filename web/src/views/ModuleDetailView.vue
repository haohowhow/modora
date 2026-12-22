<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NCheckbox,
  NEmpty,
  NInput,
  NResult,
  NSpace,
  NSwitch,
  NTabPane,
  NTabs,
  NTag,
  NText,
  useMessage,
} from 'naive-ui'
import AppIcons from '../components/AppIcons.vue'
import CodeViewer from '../components/CodeViewer.vue'
import DiffViewer from '../components/DiffViewer.vue'
import { computeDiff, renderModuleSource } from '../api'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo, useRouter } from '../composables/useRouter'
import { formatLocalTime } from '../utils/format'

const store = useModoraStore()
const { route } = useRouter()
const message = useMessage()

const moduleItem = computed(() =>
  route.value.id ? store.modulesById.value.get(route.value.id) ?? null : null,
)
const impactedSubs = computed(() =>
  moduleItem.value ? store.referencingSubscriptions(moduleItem.value.id) : [],
)

const activeTab = ref<'args' | 'raw' | 'rendered' | 'updates'>('args')
const highlightLine = ref<number | undefined>(undefined)

const editingAlias = ref(false)
const aliasDraft = ref('')

const SENSITIVE_MASK = '••••••••'

const argModeMap = ref<Record<string, 'inherit' | 'custom'>>({})
const argInputMap = ref<Record<string, string>>({})
const sensitiveSet = ref<Record<string, boolean>>({})
const dirtySensitiveArgs = ref<Record<string, boolean>>({})
const showSecretMap = ref<Record<string, boolean>>({})
const savingArgs = ref(false)
const previewUseUnsaved = ref(true)
const checkingUpdate = ref(false)
const actingCandidate = ref(false)

function isStoredMasked(name: string): boolean {
  const mod = moduleItem.value
  if (!mod) return false
  return (
    mod.sensitiveArgs.includes(name) &&
    mod.customValues[name] === SENSITIVE_MASK &&
    !dirtySensitiveArgs.value[name]
  )
}

function syncFormFromModule() {
  const mod = moduleItem.value
  if (!mod) return
  editingAlias.value = false
  aliasDraft.value = mod.alias
  const nextModes: Record<string, 'inherit' | 'custom'> = {}
  const nextInputs: Record<string, string> = {}
  const nextSens: Record<string, boolean> = {}
  for (const def of mod.argumentDefs) {
    const hasCustom = Object.prototype.hasOwnProperty.call(mod.customValues, def.name)
    const isSens = mod.sensitiveArgs.includes(def.name)
    nextModes[def.name] = hasCustom ? 'custom' : 'inherit'
    if (hasCustom && isSens && mod.customValues[def.name] === SENSITIVE_MASK) {
      nextInputs[def.name] = ''
    } else {
      nextInputs[def.name] = hasCustom ? mod.customValues[def.name] : def.defaultValue ?? ''
    }
    nextSens[def.name] = isSens
  }
  argModeMap.value = nextModes
  argInputMap.value = nextInputs
  sensitiveSet.value = nextSens
  dirtySensitiveArgs.value = {}
}

watch(
  () => moduleItem.value?.id,
  () => syncFormFromModule(),
  { immediate: true },
)

watch(
  () => [route.value.query.tab, route.value.query.line] as const,
  ([tab, line]) => {
    if (tab === 'args' || tab === 'raw' || tab === 'rendered' || tab === 'updates') {
      activeTab.value = tab
    }
    const parsedLine = line ? Number(line) : undefined
    highlightLine.value = parsedLine && !Number.isNaN(parsedLine) ? parsedLine : undefined
  },
  { immediate: true },
)

const isArgsDirty = computed(() => {
  const mod = moduleItem.value
  if (!mod) return false
  for (const def of mod.argumentDefs) {
    const wasCustom = Object.prototype.hasOwnProperty.call(mod.customValues, def.name)
    const curMode = argModeMap.value[def.name] ?? 'inherit'
    if (wasCustom !== (curMode === 'custom')) return true
    if (curMode === 'custom') {
      if (isStoredMasked(def.name)) {
        // untouched encrypted secret
      } else if (mod.customValues[def.name] !== (argInputMap.value[def.name] ?? '')) {
        return true
      }
    }
    if (Boolean(sensitiveSet.value[def.name]) !== mod.sensitiveArgs.includes(def.name)) {
      return true
    }
  }
  return false
})

const hasInvalidInput = computed(() => {
  const mod = moduleItem.value
  if (!mod) return false
  return mod.argumentDefs.some(
    (def) => argModeMap.value[def.name] === 'custom' && /[\r\n\0]/.test(argInputMap.value[def.name] ?? ''),
  )
})

const hasSensitiveCustom = computed(() => {
  const mod = moduleItem.value
  if (!mod) return false
  return mod.argumentDefs.some(
    (def) =>
      sensitiveSet.value[def.name] &&
      argModeMap.value[def.name] === 'custom' &&
      (isStoredMasked(def.name) || (argInputMap.value[def.name] ?? '') !== ''),
  )
})

const renderedOutput = computed(() => {
  const mod = moduleItem.value
  if (!mod) return ''
  if (!previewUseUnsaved.value) {
    return renderModuleSource(mod.rawContent, mod.customValues)
  }
  const values: Record<string, string> = {}
  for (const def of mod.argumentDefs) {
    if (argModeMap.value[def.name] === 'custom') {
      values[def.name] = isStoredMasked(def.name) ? SENSITIVE_MASK : argInputMap.value[def.name] ?? ''
    }
  }
  return renderModuleSource(mod.rawContent, values)
})

const candidateDiff = computed(() => {
  const mod = moduleItem.value
  if (!mod?.candidateUpdate) return []
  return computeDiff(mod.rawContent, mod.candidateUpdate.rawContent)
})

function setArgCustomValue(name: string, val: string) {
  argModeMap.value[name] = 'custom'
  argInputMap.value[name] = val
  dirtySensitiveArgs.value[name] = true
}

function setArgEmptyString(name: string) {
  argModeMap.value[name] = 'custom'
  argInputMap.value[name] = ''
  dirtySensitiveArgs.value[name] = true
}

function resetArgToInherit(name: string, defaultValue?: string) {
  argModeMap.value[name] = 'inherit'
  argInputMap.value[name] = defaultValue ?? ''
  dirtySensitiveArgs.value[name] = false
}

function jumpToRawLine(line: number) {
  highlightLine.value = line
  activeTab.value = 'raw'
}

async function saveAlias() {
  if (!moduleItem.value) return
  try {
    await store.updateModule(moduleItem.value.id, { alias: aliasDraft.value })
    editingAlias.value = false
    message.success('模块名称已修改')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  }
}

async function saveArguments() {
  const mod = moduleItem.value
  if (!mod) return
  const set: Record<string, string> = {}
  const unset: string[] = []
  const sensitiveArgs: string[] = []

  for (const def of mod.argumentDefs) {
    if (sensitiveSet.value[def.name]) {
      sensitiveArgs.push(def.name)
    }
    if (argModeMap.value[def.name] === 'custom') {
      if (!isStoredMasked(def.name)) {
        set[def.name] = argInputMap.value[def.name] ?? ''
      }
    } else if (Object.prototype.hasOwnProperty.call(mod.customValues, def.name)) {
      unset.push(def.name)
    }
  }

  savingArgs.value = true
  try {
    const res = await store.patchModuleArguments(mod.id, { set, unset, sensitiveArgs })
    syncFormFromModule()
    if (res.impactedSubscriptions.length > 0) {
      message.success(
        `参数已保存！请去「${res.impactedSubscriptions.map((s) => s.name).join('、')}」发布，手机刷新后生效`,
      )
    } else {
      message.success('参数已保存')
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    savingArgs.value = false
  }
}

async function handleToggleModuleEnabled(v: boolean) {
  if (!moduleItem.value) return
  try {
    await store.updateModule(moduleItem.value.id, { enabled: v })
    message.success(v ? '已启用模块' : '已停用模块')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  }
}

async function handleCheckUpdate() {
  if (!moduleItem.value) return
  checkingUpdate.value = true
  try {
    const updated = await store.checkModuleUpdates(moduleItem.value.id)
    if (updated.candidateUpdate) {
      message.info('发现新版本，可以对比差异')
      activeTab.value = 'updates'
    } else {
      message.success('当前已经是最新版本')
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    checkingUpdate.value = false
  }
}

async function handleAcceptCandidate() {
  if (!moduleItem.value) return
  actingCandidate.value = true
  try {
    await store.acceptModuleCandidate(moduleItem.value.id)
    syncFormFromModule()
    message.success('已更新到新版本，记得去对应订阅点发布')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    actingCandidate.value = false
  }
}

async function handleDismissCandidate() {
  if (!moduleItem.value) return
  actingCandidate.value = true
  try {
    await store.dismissModuleCandidate(moduleItem.value.id)
    message.info('已忽略本次更新')
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    actingCandidate.value = false
  }
}
</script>

<template>
  <NResult
    v-if="!moduleItem"
    status="404"
    title="找不到这个模块"
    description="它可能已经被删除，或者地址有误"
  >
    <template #footer>
      <NButton type="primary" @click="navigateTo('/modules')">回到模块库</NButton>
    </template>
  </NResult>

  <NSpace v-else vertical :size="16">
    <!-- Top Header -->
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
        <div style="display: flex; flex-direction: column; gap: 8px">
          <NSpace align="center" :size="8">
            <NButton size="tiny" quaternary @click="navigateTo('/modules')">
              <template #icon>
                <AppIcons name="arrowLeft" :size="14" />
              </template>
              返回模块库
            </NButton>
            <NTag v-if="moduleItem.candidateUpdate" size="tiny" type="info">有新版本</NTag>
          </NSpace>

          <NSpace v-if="!editingAlias" align="center" :size="10">
            <h1 style="margin: 0; font-size: 20px; font-weight: 700">{{ moduleItem.alias }}</h1>
            <NButton size="tiny" quaternary @click="editingAlias = true">改名</NButton>
          </NSpace>
          <NSpace v-else align="center" :size="8">
            <NInput v-model:value="aliasDraft" size="small" style="width: 240px" />
            <NButton size="small" type="primary" @click="saveAlias">保存</NButton>
            <NButton
              size="small"
              @click="
                () => {
                  aliasDraft = moduleItem!.alias
                  editingAlias = false
                }
              "
            >
              取消
            </NButton>
          </NSpace>

          <NText depth="3" style="font-size: 12.5px">
            {{ moduleItem.upstreamDesc || moduleItem.maskedUrl || moduleItem.sourceLabel }}
          </NText>
        </div>

        <NSpace align="center" :size="10" wrap>
          <NSpace align="center" :size="6">
            <NText depth="2" style="font-size: 13px">启用此模块</NText>
            <NSwitch
              :value="moduleItem.enabled"
              @update:value="handleToggleModuleEnabled"
            />
          </NSpace>
          <NButton size="small" :loading="checkingUpdate" @click="handleCheckUpdate">
            <template #icon>
              <AppIcons name="refresh" :size="14" />
            </template>
            检查更新
          </NButton>
        </NSpace>
      </div>

      <div
        v-if="impactedSubs.length > 0"
        style="
          margin-top: 12px;
          padding-top: 10px;
          border-top: 1px solid var(--modora-border);
          display: flex;
          align-items: center;
          gap: 8px;
          flex-wrap: wrap;
        "
      >
        <NText depth="3" style="font-size: 12px">正在用于以下订阅（改完参数后需前往发布）：</NText>
        <NTag
          v-for="sub in impactedSubs"
          :key="sub.id"
          size="small"
          type="info"
          style="cursor: pointer"
          @click="navigateTo(`/subscriptions/${sub.id}`, { tab: 'publish' })"
        >
          {{ sub.name }}
        </NTag>
      </div>
    </div>

    <!-- Tabs -->
    <NTabs v-model:value="activeTab" type="line">
      <NTabPane name="args" tab="参数设置">
        <NSpace vertical :size="14">
          <NAlert v-if="moduleItem.argumentsDesc" type="info" :show-icon="false">
            <strong>作者说明：</strong>{{ moduleItem.argumentsDesc }}
          </NAlert>

          <NAlert v-if="hasSensitiveCustom" type="warning" title="密钥安全提示">
            你填写的密钥参数会直接写进订阅文件里。订阅发布后，请不要把订阅链接分享给其他人。
          </NAlert>

          <NEmpty
            v-if="moduleItem.argumentDefs.length === 0"
            description="这个模块没有需要设置的参数，可以直接使用"
            style="padding: 30px 0"
          />

          <NCard
            v-for="def in moduleItem.argumentDefs"
            :key="def.name"
            size="small"
          >
            <template #header>
              <NSpace align="center" :size="8">
                <span class="mono" style="font-weight: 700">{{ def.name }}</span>
                <NTag
                  v-if="argModeMap[def.name] === 'custom'"
                  size="tiny"
                  type="info"
                >
                  已修改
                </NTag>
                <NTag v-else-if="def.hasDefault" size="tiny" :bordered="false">
                  使用默认值
                </NTag>
                <NTag v-else size="tiny" type="error">需要填写</NTag>
              </NSpace>
            </template>

            <template #header-extra>
              <NSpace align="center" :size="6">
                <NButton
                  v-for="lineNo in def.referencedLines"
                  :key="lineNo"
                  size="tiny"
                  tertiary
                  @click="jumpToRawLine(lineNo)"
                >
                  看第 {{ lineNo }} 行
                </NButton>
              </NSpace>
            </template>

            <NSpace vertical :size="10">
              <div style="display: flex; align-items: center; gap: 10px; flex-wrap: wrap">
                <NInput
                  :value="argInputMap[def.name]"
                  :type="sensitiveSet[def.name] && !showSecretMap[def.name] ? 'password' : 'text'"
                  class="mono"
                  style="flex: 1; min-width: 220px"
                  :placeholder="
                    isStoredMasked(def.name)
                      ? '已加密保存（输入新值以替换）'
                      : def.hasDefault
                        ? `默认：${def.defaultValue || '空'}`
                        : '请在这里填入参数值'
                  "
                  @update:value="(val) => setArgCustomValue(def.name, val)"
                />

                <NButton
                  v-if="sensitiveSet[def.name]"
                  size="small"
                  secondary
                  @click="showSecretMap[def.name] = !showSecretMap[def.name]"
                >
                  {{ showSecretMap[def.name] ? '隐藏' : '显示' }}
                </NButton>

                <NButton size="small" secondary @click="setArgEmptyString(def.name)">
                  留空
                </NButton>

                <NButton
                  size="small"
                  quaternary
                  :disabled="argModeMap[def.name] !== 'custom'"
                  @click="resetArgToInherit(def.name, def.defaultValue)"
                >
                  恢复默认
                </NButton>
              </div>

              <div
                style="
                  display: flex;
                  align-items: center;
                  justify-content: space-between;
                  gap: 10px;
                  flex-wrap: wrap;
                  font-size: 12px;
                "
              >
                <NText depth="3">
                  默认值：{{
                    def.hasDefault ? (def.defaultValue === '' ? '（空）' : def.defaultValue) : '无'
                  }}
                  · 当前使用：{{
                    argModeMap[def.name] === 'custom'
                      ? (isStoredMasked(def.name)
                          ? '••••••••（已加密保存）'
                          : argInputMap[def.name] === ''
                            ? '（已设为空）'
                            : sensitiveSet[def.name] && !showSecretMap[def.name]
                              ? '••••••••'
                              : argInputMap[def.name])
                      : (def.hasDefault ? (def.defaultValue === '' ? '（空）' : def.defaultValue) : '未填写')
                  }}
                </NText>
                <NCheckbox v-model:checked="sensitiveSet[def.name]">
                  这是密码/密钥（输入时隐藏显示）
                </NCheckbox>
              </div>

              <NText
                v-if="argModeMap[def.name] === 'custom' && /[\r\n\0]/.test(argInputMap[def.name] ?? '')"
                type="error"
                style="font-size: 12px"
              >
                不能输入换行或特殊控制字符，请修改后再保存。
              </NText>
            </NSpace>
          </NCard>

          <NCard
            v-if="moduleItem.argumentDefs.length > 0 && impactedSubs.length > 0"
            size="small"
            title="多设备 / 订阅参数对比"
          >
            <div style="overflow-x: auto">
              <table style="width: 100%; border-collapse: collapse; font-size: 12.5px">
                <thead>
                  <tr style="text-align: left; border-bottom: 1px solid var(--modora-border); color: var(--modora-text-muted)">
                    <th style="padding: 8px 10px">参数</th>
                    <th style="padding: 8px 10px">默认</th>
                    <th style="padding: 8px 10px">模块库</th>
                    <th v-for="sub in impactedSubs" :key="sub.id" style="padding: 8px 10px">
                      <NButton text size="tiny" type="primary" @click="navigateTo(`/subscriptions/${sub.id}`, { tab: 'members' })">
                        {{ sub.name }}
                      </NButton>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="def in moduleItem.argumentDefs" :key="def.name" style="border-bottom: 1px solid var(--modora-border)">
                    <td class="mono" style="padding: 8px 10px; font-weight: 600">{{ def.name }}</td>
                    <td class="mono" style="padding: 8px 10px">{{ def.hasDefault ? (def.defaultValue || '（空）') : '-' }}</td>
                    <td class="mono" style="padding: 8px 10px">
                      {{
                        Object.prototype.hasOwnProperty.call(moduleItem.customValues, def.name)
                          ? (moduleItem.customValues[def.name] || '（空）')
                          : '继承默认'
                      }}
                    </td>
                    <td v-for="sub in impactedSubs" :key="sub.id" class="mono" style="padding: 8px 10px">
                      <NTag
                        v-if="
                          Object.prototype.hasOwnProperty.call(
                            sub.members.find((m) => m.instanceId === moduleItem!.id)?.overrides ?? {},
                            def.name,
                          )
                        "
                        size="tiny"
                        type="info"
                      >
                        覆写：{{ sub.members.find((m) => m.instanceId === moduleItem!.id)?.overrides[def.name] || '（空）' }}
                      </NTag>
                      <NText v-else depth="3">沿用模块库</NText>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </NCard>

          <div
            v-if="moduleItem.argumentDefs.length > 0"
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
            <NText depth="2" style="font-size: 12.5px">
              {{ isArgsDirty ? '参数已修改，点击右侧保存（保存后需去订阅页面发布才会生效）' : '当前参数已保存' }}
            </NText>
            <NSpace :size="8">
              <NButton size="small" :disabled="!isArgsDirty" @click="syncFormFromModule">
                取消修改
              </NButton>
              <NButton
                size="small"
                type="primary"
                :disabled="!isArgsDirty || hasInvalidInput"
                :loading="savingArgs"
                @click="saveArguments"
              >
                保存参数
              </NButton>
            </NSpace>
          </div>
        </NSpace>
      </NTabPane>

      <NTabPane name="raw" tab="查看源码">
        <NSpace vertical :size="12">
          <NSpace :size="8" wrap>
            <NTag size="small" :bordered="false">上次检查：{{ formatLocalTime(moduleItem.checkedAt) }}</NTag>
            <NTag v-if="moduleItem.system" size="small" type="info">
              适用系统：{{ moduleItem.system }}
            </NTag>
            <NTag v-if="moduleItem.requirement" size="small" type="info">
              要求：{{ moduleItem.requirement }}
            </NTag>
          </NSpace>
          <CodeViewer
            :content="moduleItem.rawContent"
            :highlight-line="highlightLine"
            title="模块原始文件"
          />
        </NSpace>
      </NTabPane>

      <NTabPane name="rendered" tab="预览效果">
        <NSpace vertical :size="12">
          <div style="display: flex; align-items: center; justify-content: space-between; gap: 10px">
            <NText depth="2" style="font-size: 13px">
              这是把你填写的参数替换进去之后，最终生成的配置内容。
            </NText>
            <NSpace align="center" :size="8">
              <NText depth="3" style="font-size: 12.5px">包含页面上未保存的改动</NText>
              <NSwitch v-model:value="previewUseUnsaved" size="small" />
            </NSpace>
          </div>
          <CodeViewer
            :content="renderedOutput"
            title="参数生效后的模块内容"
          />
        </NSpace>
      </NTabPane>

      <NTabPane
        name="updates"
        :tab="moduleItem.candidateUpdate ? '版本更新 (1)' : '版本更新'"
      >
        <NSpace vertical :size="12">
          <NEmpty
            v-if="!moduleItem.candidateUpdate"
            description="目前没有新版本"
            style="padding: 36px 0"
          >
            <template #extra>
              <NButton size="small" :loading="checkingUpdate" @click="handleCheckUpdate">
                检查一下有没有更新
              </NButton>
            </template>
          </NEmpty>

          <template v-else>
            <NAlert type="warning" title="原作者发布了新版本">
              <NSpace vertical :size="6">
                <div>{{ moduleItem.candidateUpdate.summary }}</div>
                <NSpace v-if="moduleItem.candidateUpdate.riskFlags?.length" :size="6" wrap>
                  <NTag v-for="flag in moduleItem.candidateUpdate.riskFlags" :key="flag" size="tiny" type="error">
                    {{ flag }}
                  </NTag>
                </NSpace>
              </NSpace>
            </NAlert>

            <NSpace justify="end" :size="10">
              <NButton :loading="actingCandidate" @click="handleDismissCandidate">
                暂不更新
              </NButton>
              <NButton type="primary" :loading="actingCandidate" @click="handleAcceptCandidate">
                更新到此版本
              </NButton>
            </NSpace>

            <DiffViewer
              :lines="candidateDiff"
              title="新版与当前版本的区别"
            />
          </template>
        </NSpace>
      </NTabPane>
    </NTabs>
  </NSpace>
</template>
