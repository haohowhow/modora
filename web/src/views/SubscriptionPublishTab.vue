<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NCheckbox,
  NSpace,
  NSpin,
  NTabPane,
  NTabs,
  NTag,
  NText,
  useMessage,
} from 'naive-ui'
import { ApiError } from '../api'
import AppIcons from '../components/AppIcons.vue'
import CodeViewer from '../components/CodeViewer.vue'
import DiffViewer from '../components/DiffViewer.vue'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo } from '../composables/useRouter'
import type { DiagnosticItem, Subscription, SubscriptionPreview } from '../types/domain'
import { downloadTextFile, shortHash } from '../utils/format'
import { getModuleDisplayName } from '../utils/moduleDisplay'

const props = defineProps<{
  subscription: Subscription
}>()

const emit = defineEmits<{
  published: []
}>()

const store = useModoraStore()
const message = useMessage()

const loadingPreview = ref(false)
const publishing = ref(false)
const preview = ref<SubscriptionPreview | null>(null)
const confirmedRisks = ref<Record<string, boolean>>({})
const outputTab = ref<'diff' | 'artifact'>('diff')

let previewSeq = 0
let lastPreviewSubId = ''

async function loadPreview() {
  const reqId = ++previewSeq
  const subId = props.subscription.id
  if (subId !== lastPreviewSubId) {
    preview.value = null
    confirmedRisks.value = {}
    lastPreviewSubId = subId
  }
  loadingPreview.value = true
  try {
    const res = await store.createPreview(subId)
    if (reqId !== previewSeq || props.subscription.id !== subId) return
    preview.value = res
    const nextRisks: Record<string, boolean> = {}
    for (const r of res.risks) {
      nextRisks[r.id] = false
    }
    confirmedRisks.value = nextRisks
  } catch (err) {
    if (reqId !== previewSeq || props.subscription.id !== subId) return
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    if (reqId === previewSeq) {
      loadingPreview.value = false
    }
  }
}

watch(
  () => [props.subscription.id, props.subscription.draftRevision, props.subscription.activeReleaseId],
  loadPreview,
  { immediate: true },
)

const blockingDiagnostics = computed(
  () => preview.value?.diagnostics.filter((d) => d.severity === 'error') ?? [],
)
const warningDiagnostics = computed(
  () => preview.value?.diagnostics.filter((d) => d.severity === 'warning') ?? [],
)
const infoDiagnostics = computed(
  () => preview.value?.diagnostics.filter((d) => d.severity === 'info') ?? [],
)

const allRisksConfirmed = computed(() => {
  if (!preview.value) return false
  return preview.value.risks.every((r) => Boolean(confirmedRisks.value[r.id]))
})

const canPublish = computed(() => {
  if (!preview.value) return false
  if (preview.value.blocked) return false
  if (!allRisksConfirmed.value) return false
  return true
})

function displayModuleAlias(instanceId?: string, fallback?: string): string {
  if (instanceId) {
    const mod = store.modulesById.value.get(instanceId)
    if (mod) return getModuleDisplayName(mod)
  }
  return fallback || '模块检查'
}

function jumpToDiagnostic(diag: DiagnosticItem) {
  if (!diag.instanceId || diag.instanceId.startsWith('override:')) return
  navigateTo(`/modules/${diag.instanceId}`, {
    tab: 'raw',
    line: diag.line,
  })
}

async function handlePublish() {
  if (!preview.value) return
  publishing.value = true
  try {
    const confirmedRiskIds = Object.entries(confirmedRisks.value)
      .filter(([, checked]) => checked)
      .map(([id]) => id)
    const idempotencyKey = `pub_${props.subscription.id}_${preview.value.id}_${Date.now()}`
    const res = await store.publishRelease(props.subscription.id, {
      previewId: preview.value.id,
      expectedInputDigest: preview.value.inputDigest,
      expectedArtifactDigest: preview.value.artifactDigest,
      confirmedRiskIds,
      idempotencyKey,
    })
    if (res.skippedDuplicate) {
      message.info('内容和手机上正在用的完全一样，不用重复发布')
    } else if (res.release) {
      message.success(`已发布第 ${res.release.seq} 版！现在去手机 Surge 刷新订阅即可`)
    }
    emit('published')
  } catch (err) {
    if (err instanceof ApiError && err.status === 409 && (err.code === 'PREVIEW_STALE' || err.code === 'PREVIEW_EXPIRED')) {
      message.warning('预览已过期或草稿已变化，正在自动重新检查...')
      await loadPreview()
    } else {
      message.error(err instanceof Error ? err.message : String(err))
    }
  } finally {
    publishing.value = false
  }
}
</script>

<template>
  <NSpin :show="loadingPreview">
    <NSpace v-if="preview" vertical :size="16">
      <!-- Top Status & Publish Button -->
      <div
        class="modora-surface-card"
        style="
          padding: 14px 16px;
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 12px;
          flex-wrap: wrap;
        "
      >
        <div style="display: flex; flex-direction: column; gap: 4px">
          <NText v-if="preview.blocked" type="error" strong style="font-size: 15px">
            暂时无法发布：还有 {{ blockingDiagnostics.length }} 个问题需要先处理
          </NText>
          <NText v-else-if="preview.unchangedFromActive" type="success" strong style="font-size: 15px">
            检查通过 · 当前内容和手机正在使用的完全一样
          </NText>
          <NText v-else strong style="font-size: 15px">
            检查通过 · 确认下方改动后即可发布上线
          </NText>
          <NText depth="3" style="font-size: 12.5px">
            {{
              preview.blocked
                ? '别担心，手机端现在还是正常的旧版本，按下面提示修好再点重新检查即可。'
                : '发布后订阅链接不变，去手机 Surge 点一下更新就会生效。'
            }}
          </NText>
        </div>

        <NSpace :size="8">
          <NButton size="small" secondary @click="loadPreview">
            <template #icon>
              <AppIcons name="refresh" :size="14" />
            </template>
            重新检查
          </NButton>
          <NButton
            size="small"
            secondary
            @click="downloadTextFile(`${subscription.slug}.sgmodule`, preview.artifact)"
          >
            下载文件
          </NButton>
          <NButton
            size="small"
            type="primary"
            :disabled="!canPublish"
            :loading="publishing"
            @click="handlePublish"
          >
            {{ preview.unchangedFromActive ? '无新改动' : '发布到线上' }}
          </NButton>
        </NSpace>
      </div>

      <!-- Blocking Diagnostics -->
      <NAlert
        v-if="blockingDiagnostics.length > 0"
        type="error"
        :title="`需要解决的问题（${blockingDiagnostics.length} 项）`"
      >
        <div style="display: flex; flex-direction: column; gap: 10px; margin-top: 8px">
          <div
            v-for="diag in blockingDiagnostics"
            :key="diag.id"
            class="modora-surface-card"
            style="padding: 10px 12px"
          >
            <NSpace align="center" justify="space-between" wrap>
              <NSpace align="center" :size="6">
                <NText strong>{{ displayModuleAlias(diag.instanceId, diag.instanceAlias) }}</NText>
                <NTag v-if="diag.line" size="tiny" type="warning" class="mono">
                  第 {{ diag.line }} 行
                </NTag>
              </NSpace>
              <NSpace :size="6">
                <NButton
                  v-if="diag.instanceId && !diag.instanceId.startsWith('override:')"
                  size="tiny"
                  secondary
                  @click="navigateTo(`/modules/${diag.instanceId}`, { tab: 'args' })"
                >
                  去填参数
                </NButton>
                <NButton
                  v-if="diag.instanceId && !diag.instanceId.startsWith('override:') && diag.line"
                  size="tiny"
                  type="primary"
                  @click="jumpToDiagnostic(diag)"
                >
                  看源码第 {{ diag.line }} 行
                </NButton>
              </NSpace>
            </NSpace>
            <div style="margin-top: 6px; font-size: 13px">{{ diag.message }}</div>
            <NText v-if="diag.related" depth="3" style="font-size: 12px; display: block; margin-top: 2px">
              冲突位置：{{ diag.related }}
            </NText>
            <NText depth="2" style="font-size: 12px; display: block; margin-top: 2px">
              怎么修：{{ diag.suggestion }}
            </NText>
          </div>
        </div>
      </NAlert>

      <!-- Non-blocking Warnings -->
      <NAlert
        v-if="warningDiagnostics.length > 0"
        type="warning"
        :title="`小提醒（不影响发布，共 ${warningDiagnostics.length} 条）`"
      >
        <div style="display: flex; flex-direction: column; gap: 8px; margin-top: 6px">
          <div
            v-for="diag in warningDiagnostics"
            :key="diag.id"
            style="
              display: flex;
              align-items: center;
              justify-content: space-between;
              gap: 8px;
              flex-wrap: wrap;
            "
          >
            <span style="font-size: 12.5px">
              <strong>{{ displayModuleAlias(diag.instanceId, diag.instanceAlias) }}</strong>
              <template v-if="diag.line"> 第 {{ diag.line }} 行</template>：{{ diag.message }}
            </span>
            <NSpace :size="6">
              <NButton
                v-if="diag.instanceId && !diag.instanceId.startsWith('override:') && diag.line"
                size="tiny"
                tertiary
                @click="jumpToDiagnostic(diag)"
              >
                看第 {{ diag.line }} 行
              </NButton>
              <NButton
                v-if="diag.code === 'UNKNOWN_POLICY'"
                size="tiny"
                tertiary
                @click="navigateTo('/system', { tab: 'policies' })"
              >
                管理常用策略
              </NButton>
            </NSpace>
          </div>
        </div>
      </NAlert>

      <!-- Info Diagnostics -->
      <NAlert
        v-if="infoDiagnostics.length > 0"
        type="info"
        :title="`提示信息（${infoDiagnostics.length} 条）`"
      >
        <div style="display: flex; flex-direction: column; gap: 6px; margin-top: 4px">
          <div
            v-for="diag in infoDiagnostics"
            :key="diag.id"
            style="display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; font-size: 12.5px"
          >
            <span>{{ diag.message }}</span>
            <NButton
              v-if="diag.code === 'POLICY_LIST_UNVERIFIED'"
              size="tiny"
              tertiary
              @click="navigateTo('/system', { tab: 'policies' })"
            >
              去维护常用策略清单
            </NButton>
          </div>
        </div>
      </NAlert>

      <!-- Local Override Hit Counts -->
      <NCard
        v-if="preview.overrideHits && preview.overrideHits.length > 0"
        size="small"
        title="本地覆写命中统计"
      >
        <div style="display: flex; flex-direction: column; gap: 8px">
          <div
            v-for="hit in preview.overrideHits"
            :key="hit.overrideId"
            class="modora-surface-card"
            style="padding: 8px 12px; display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap"
          >
            <NSpace align="center" :size="6">
              <NTag size="tiny" class="mono">[{{ hit.section }}]</NTag>
              <NTag size="tiny" :bordered="false" class="mono">{{ hit.action }}</NTag>
              <NText style="font-size: 12.5px">{{ hit.comment || hit.overrideId }}</NText>
            </NSpace>
            <NTag size="small" :type="hit.hits > 0 ? 'success' : 'warning'">
              {{ hit.hits }} 次命中
            </NTag>
          </div>
        </div>
      </NCard>

      <!-- Change Summary Grid -->
      <NCard size="small" title="这次改动了什么（和当前线上版本对比）">
        <div
          style="
            display: grid;
            grid-template-columns: repeat(auto-fit, minmax(170px, 1fr));
            gap: 10px;
          "
        >
          <div class="modora-surface-card" style="padding: 10px 12px">
            <NText depth="3" style="font-size: 12px">分流与重写规则</NText>
            <div style="font-size: 15px; font-weight: 700; margin-top: 4px">
              <span style="color: #059669">+{{ preview.changeSummary.addedRules.length }} 新增</span>
              <span style="margin: 0 6px; color: var(--modora-text-subtle)">/</span>
              <span style="color: #e11d48">-{{ preview.changeSummary.removedRules.length }} 删除</span>
            </div>
          </div>

          <div class="modora-surface-card" style="padding: 10px 12px">
            <NText depth="3" style="font-size: 12px">HTTPS 解密域名</NText>
            <div style="font-size: 15px; font-weight: 700; margin-top: 4px">
              <span style="color: #059669">+{{ preview.changeSummary.addedMitmHostnames.length }} 新增</span>
              <span style="margin: 0 6px; color: var(--modora-text-subtle)">/</span>
              <span style="color: #e11d48">-{{ preview.changeSummary.removedMitmHostnames.length }} 删除</span>
            </div>
          </div>

          <div class="modora-surface-card" style="padding: 10px 12px">
            <NText depth="3" style="font-size: 12px">脚本与后台任务</NText>
            <div style="font-size: 15px; font-weight: 700; margin-top: 4px">
              +{{ preview.changeSummary.addedScripts.length }} / -{{ preview.changeSummary.removedScripts.length }}
              <NText depth="3" style="font-size: 12px; font-weight: 400">
                (定时 {{ preview.changeSummary.cronScripts.length }})
              </NText>
            </div>
          </div>

          <div class="modora-surface-card" style="padding: 10px 12px">
            <NText depth="3" style="font-size: 12px">参数变动</NText>
            <div style="font-size: 15px; font-weight: 700; margin-top: 4px">
              {{ preview.changeSummary.changedArguments.length }} 项
            </div>
          </div>
        </div>

        <div
          v-if="preview.changeSummary.changedArguments.length > 0"
          style="margin-top: 10px; display: flex; gap: 6px; flex-wrap: wrap"
        >
          <NTag
            v-for="(chg, i) in preview.changeSummary.changedArguments"
            :key="i"
            size="small"
            type="info"
            :bordered="false"
            class="mono"
          >
            {{ chg.instanceAlias }}.{{ chg.argName }}: {{ chg.from ?? '无' }} → {{ chg.to ?? '无' }}
          </NTag>
        </div>
      </NCard>

      <!-- Risk Confirmation Checklist -->
      <NCard
        v-if="preview.risks.length > 0"
        size="small"
        title="发布前请勾选确认（涉及脚本、解密域名或密码）"
      >
        <NSpace vertical :size="10">
          <div
            v-for="risk in preview.risks"
            :key="risk.id"
            class="modora-surface-card"
            style="padding: 10px 12px; display: flex; flex-direction: column; gap: 4px"
          >
            <NCheckbox v-model:checked="confirmedRisks[risk.id]">
              <NText strong>{{ risk.title }}</NText>
            </NCheckbox>
            <NText depth="3" style="font-size: 12px; padding-left: 24px">
              {{ risk.detail }}
            </NText>
          </div>
        </NSpace>
      </NCard>

      <!-- Diff and Rendered Artifact Tabs -->
      <NTabs v-model:value="outputTab" type="segment">
        <NTabPane name="diff" tab="查看详细改动">
          <DiffViewer
            :lines="preview.diffLines"
            title="与线上版本的内容对比"
          />
        </NTabPane>
        <NTabPane name="artifact" tab="查看完整模块文件">
          <CodeViewer
            :content="preview.artifact"
            title="最终生成给 Surge 的 .sgmodule 文件"
          />
        </NTabPane>
      </NTabs>

      <NText depth="3" class="mono" style="font-size: 11px; text-align: right">
        校验码：{{ shortHash(preview.artifactDigest, 12) }}
      </NText>
    </NSpace>
  </NSpin>
</template>
