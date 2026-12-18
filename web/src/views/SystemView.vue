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
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NModal,
  NSpace,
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
import type { ApiTokenScope } from '../types/domain'
import { formatLocalTime } from '../utils/format'

const store = useModoraStore()
const { route } = useRouter()
const message = useMessage()

const activeTab = ref<'policies' | 'tokens' | 'audit' | 'backend'>('policies')

const newPolicy = ref('')
const savingPolicies = ref(false)

const tokenModalOpen = ref(false)
const tokenName = ref('')
const tokenScopes = ref<ApiTokenScope[]>(['read', 'write_draft'])
const tokenExpireDays = ref<number | null>(180)
const creatingToken = ref(false)
const tokenReveal = ref({ show: false, title: '', value: '', desc: '' })

const auditSearch = ref('')

const probing = ref(false)
const resetting = ref(false)

watch(
  () => route.value.query.tab,
  (tab) => {
    if (tab === 'policies' || tab === 'tokens' || tab === 'audit' || tab === 'backend') {
      activeTab.value = tab
    }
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

const apiContracts = [
  { method: 'GET', path: '/healthz · /readyz · /api/v1/meta', status: '已连通 (M0)', note: '探测后端程序版本与数据库状态' },
  { method: 'POST / DELETE', path: '/api/v1/sessions', status: '本地模拟 (待接 M3)', note: '管理员登录与退出' },
  { method: 'GET / POST / PATCH / DELETE', path: '/api/v1/modules', status: '本地模拟 (待接 M2)', note: '导入模块、改名、开关、删除校验' },
  { method: 'POST', path: '/api/v1/modules/{id}/updates', status: '本地模拟 (待接 M2)', note: '检查模块有没有新版本' },
  { method: 'GET / PATCH', path: '/api/v1/modules/{id}/arguments', status: '本地模拟 (待接 M2)', note: '保存模块参数设置' },
  { method: 'GET / POST / PUT', path: '/api/v1/subscriptions/{id}/members', status: '本地模拟 (待接 M3)', note: '创建订阅与调整包含模块顺序' },
  { method: 'POST', path: '/api/v1/subscriptions/{id}/previews', status: '本地模拟 (待接 M3)', note: '检查冲突与预览最终文件' },
  { method: 'POST / GET', path: '/api/v1/subscriptions/{id}/releases · /rollback', status: '本地模拟 (待接 M3)', note: '发布新版与恢复历史版本' },
  { method: 'GET', path: '/sub/{token}/{slug}.sgmodule', status: '本地模拟 (待接 M3)', note: '给手机 Surge 下载使用的订阅地址' },
]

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
  } finally {
    savingPolicies.value = false
  }
}

async function handleRemovePolicy(name: string) {
  savingPolicies.value = true
  try {
    await store.updatePolicyAllowlist(store.policyAllowlist.value.filter((p) => p !== name))
    message.success(`已移出「${name}」`)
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
  await store.revokeApiToken(id)
  message.success(`已停用「${name}」`)
}

async function handleProbeMeta() {
  probing.value = true
  try {
    const status = await store.refreshMeta()
    if (status.backendOnline) {
      message.success(`已连上本地后端服务 (${status.meta.version})`)
    } else {
      message.info('当前没有启动后端服务，页面数据由浏览器本地演示模式提供')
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
  } finally {
    resetting.value = false
  }
}
</script>

<template>
  <NSpace vertical :size="16">
    <div>
      <h1 style="margin: 0; font-size: 22px; font-weight: 700">设置</h1>
      <NText depth="3" style="font-size: 13px">
        管理常用策略名、自动化密钥、操作记录，以及演示数据重置。
      </NText>
    </div>

    <NTabs v-model:value="activeTab" type="line">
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
              如果你想用脚本或 AI 助手帮你改模块参数，可以在这里发一把专用密钥并限制权限。
            </NText>
            <NButton size="small" type="primary" @click="tokenModalOpen = true">
              <template #icon>
                <AppIcons name="key" :size="14" />
              </template>
              生成新密钥
            </NButton>
          </div>

          <div style="display: flex; flex-direction: column; gap: 10px">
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
                  <NTag v-else size="tiny" type="success">使用中</NTag>
                </NSpace>
                <NSpace :size="6" style="margin-top: 6px" wrap>
                  <NTag v-for="sc in tok.scopes" :key="sc" size="tiny" type="info">
                    {{ scopeLabelMap[sc] || sc }}
                  </NTag>
                  <NText depth="3" style="font-size: 12px">
                    创建于 {{ formatLocalTime(tok.createdAt) }}
                  </NText>
                </NSpace>
              </div>

              <NButton
                v-if="!tok.revokedAt"
                size="small"
                type="error"
                secondary
                @click="handleRevokeToken(tok.id, tok.name)"
              >
                停用
              </NButton>
            </div>
          </div>
        </NSpace>
      </NTabPane>

      <NTabPane name="audit" tab="操作记录">
        <NSpace vertical :size="12">
          <NInput
            v-model:value="auditSearch"
            clearable
            placeholder="搜索操作记录..."
            style="max-width: 340px"
          />

          <div class="modora-surface-card" style="overflow: hidden">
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
                <NText strong>{{ evt.targetLabel }}</NText>
                <div style="margin-top: 3px; color: var(--modora-text-muted)">
                  {{ evt.detail }}
                </div>
              </div>
              <NText depth="3" class="mono" style="font-size: 11.5px">
                {{ formatLocalTime(evt.createdAt) }}
              </NText>
            </div>
          </div>
        </NSpace>
      </NTabPane>

      <NTabPane name="backend" tab="体验模式与连接">
        <NSpace vertical :size="16">
          <NCard size="small" title="运行状态">
            <template #header-extra>
              <NSpace :size="8">
                <NButton size="tiny" secondary :loading="probing" @click="handleProbeMeta">
                  检测后端连接
                </NButton>
                <NButton size="tiny" type="warning" secondary :loading="resetting" @click="handleResetDemo">
                  恢复初始示例数据
                </NButton>
              </NSpace>
            </template>

            <NDescriptions bordered :column="2" label-placement="left" size="small">
              <NDescriptionsItem label="后端服务">
                <NTag :type="store.metaStatus.value.backendOnline ? 'success' : 'default'" size="small">
                  {{ store.metaStatus.value.backendOnline ? '已连接' : '未启动（仅前端演示）' }}
                </NTag>
              </NDescriptionsItem>
              <NDescriptionsItem label="当前数据来源">
                {{ store.metaStatus.value.mode === 'http' ? '真实后端 API' : '浏览器本地演示数据' }}
              </NDescriptionsItem>
              <NDescriptionsItem label="程序版本">
                <span class="mono">{{ store.metaStatus.value.meta.version }}</span>
              </NDescriptionsItem>
              <NDescriptionsItem label="数据库结构版本">
                <span class="mono">{{ store.metaStatus.value.meta.schema_version || '-' }}</span>
              </NDescriptionsItem>
            </NDescriptions>
          </NCard>

          <NCard size="small" title="后端接口对接进度（开发者参考）">
            <div style="display: flex; flex-direction: column; gap: 8px">
              <div
                v-for="(item, idx) in apiContracts"
                :key="idx"
                style="
                  padding: 8px 10px;
                  border-bottom: 1px solid var(--modora-border);
                  display: flex;
                  align-items: center;
                  justify-content: space-between;
                  gap: 10px;
                  flex-wrap: wrap;
                  font-size: 12.5px;
                "
              >
                <div>
                  <NTag size="tiny" :bordered="false" class="mono">{{ item.method }}</NTag>
                  <span class="mono" style="margin-left: 8px; font-weight: 600">{{ item.path }}</span>
                  <div style="color: var(--modora-text-muted); margin-top: 2px">{{ item.note }}</div>
                </div>
                <NTag
                  size="small"
                  :type="item.status.startsWith('已连通') ? 'success' : 'default'"
                  :bordered="false"
                >
                  {{ item.status }}
                </NTag>
              </div>
            </div>
          </NCard>
        </NSpace>
      </NTabPane>
    </NTabs>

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
    />
  </NSpace>
</template>
