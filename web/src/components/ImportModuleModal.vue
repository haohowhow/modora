<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  NAlert,
  NButton,
  NForm,
  NFormItem,
  NInput,
  NModal,
  NSpace,
  NTabPane,
  NTabs,
  NTag,
  NText,
  useMessage,
} from 'naive-ui'
import AppIcons from './AppIcons.vue'
import { parseModuleSource } from '../api'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo } from '../composables/useRouter'
import type { BatchImportLineResult } from '../types/domain'

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  'update:show': [val: boolean]
}>()

const store = useModoraStore()
const message = useMessage()

const activeTab = ref<'url' | 'text' | 'file'>('url')
const submitting = ref(false)

const urlLines = ref('')
const batchResults = ref<BatchImportLineResult[]>([])
const retryInputs = ref<Record<string, string>>({})
const retryingId = ref<string | null>(null)

const textAlias = ref('')
const textContent = ref('')

const fileAlias = ref('')
const fileAliasTouched = ref(false)
const fileName = ref('')
const fileContent = ref('')

const textPreview = computed(() =>
  textContent.value.trim() ? parseModuleSource(textContent.value) : null,
)
const filePreview = computed(() =>
  fileContent.value.trim() ? parseModuleSource(fileContent.value) : null,
)

function fillDemoUrls() {
  urlLines.value = [
    'https://modules.example.com/surge/privacy-guard.sgmodule',
    'http://insecure.example.com/plain.sgmodule',
    'https://127.0.0.1:8080/internal-ssrf.sgmodule',
    'https://modules.example.com/error-page.html',
    'https://modules.example.com/surge/youtube-enhance.sgmodule',
  ].join('\n')
}

function fillDemoText() {
  textAlias.value = '我的自定义分流'
  textContent.value = `#!name=我的自定义分流
#!desc=演示直接粘贴模块内容并自动识别参数
#!arguments=policy:DIRECT
#!arguments-desc=选择命中该规则后的走法
[Rule]
DOMAIN,custom.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% custom.example.com`
}

async function handleBatchUrlImport() {
  const lines = urlLines.value
    .split('\n')
    .map((l) => l.trim())
    .filter(Boolean)
  if (lines.length === 0) {
    message.warning('请先粘贴至少一行模块链接')
    return
  }
  submitting.value = true
  try {
    const res = await store.importModulesFromUrls(lines)
    batchResults.value = res
    const nextRetries: Record<string, string> = {}
    for (const row of res) {
      if (row.status === 'error') {
        nextRetries[row.id] = row.input
      }
    }
    retryInputs.value = nextRetries

    const okCount = res.filter((r) => r.status === 'success').length
    const errCount = res.length - okCount
    if (errCount === 0) {
      message.success(`已成功导入 ${okCount} 个模块`)
    } else {
      message.warning(`已导入 ${okCount} 个，${errCount} 个失败（可在下方修改后重试）`)
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    submitting.value = false
  }
}

async function handleRetryLine(row: BatchImportLineResult) {
  const updatedUrl = (retryInputs.value[row.id] ?? row.input).trim()
  if (!updatedUrl) return
  retryingId.value = row.id
  try {
    const res = await store.importModulesFromUrls([updatedUrl])
    if (res[0]) {
      batchResults.value = batchResults.value.map((item) =>
        item.id === row.id ? { ...res[0], id: row.id } : item,
      )
      if (res[0].status === 'success') {
        message.success(`重试成功：${res[0].alias}`)
      } else {
        message.error(res[0].errorMessage || '还是无法导入，请检查链接')
      }
    }
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    retryingId.value = null
  }
}

async function handleTextImport() {
  if (!textContent.value.trim()) {
    message.warning('请先粘贴模块内容')
    return
  }
  submitting.value = true
  try {
    const created = await store.importModuleFromText({
      kind: 'text',
      alias: textAlias.value.trim() || undefined,
      sourceLabel: '手动粘贴',
      rawContent: textContent.value,
    })
    message.success(`已导入「${created.alias}」`)
    textAlias.value = ''
    textContent.value = ''
    emit('update:show', false)
    navigateTo(`/modules/${created.id}`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    submitting.value = false
  }
}

async function handleFileSelect(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  fileName.value = file.name
  fileContent.value = await file.text()
  if (!fileAliasTouched.value) {
    const parsed = parseModuleSource(fileContent.value)
    fileAlias.value =
      parsed.upstreamName !== '未命名模块'
        ? parsed.upstreamName
        : file.name.replace(/\.(sgmodule|conf|txt|module)$/i, '')
  }
  input.value = ''
}

async function handleFileImport() {
  if (!fileContent.value.trim()) {
    message.warning('请先选择一个 .sgmodule 文件')
    return
  }
  submitting.value = true
  try {
    const created = await store.importModuleFromText({
      kind: 'file',
      alias: fileAlias.value.trim() || undefined,
      sourceLabel: fileName.value || '本地文件',
      rawContent: fileContent.value,
    })
    message.success(`已导入「${created.alias}」`)
    fileAlias.value = ''
    fileAliasTouched.value = false
    fileName.value = ''
    fileContent.value = ''
    emit('update:show', false)
    navigateTo(`/modules/${created.id}`)
  } catch (err) {
    message.error(err instanceof Error ? err.message : String(err))
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <NModal
    :show="props.show"
    preset="card"
    title="导入 Surge 模块"
    style="width: 680px; max-width: 95vw"
    @update:show="(v) => { if (!v) { urlLines = ''; batchResults = []; fileAliasTouched = false }; emit('update:show', v) }"
  >
    <NTabs v-model:value="activeTab" type="line" animated>
      <NTabPane name="url" tab="粘贴链接">
        <NSpace vertical :size="12">
          <NSpace align="center" justify="space-between">
            <NText depth="2" style="font-size: 13px">
              把模块下载地址贴在下面，支持一次粘贴多行（每行一个 https:// 链接）。
            </NText>
            <NButton v-if="store.metaStatus.value.mode === 'mock'" size="tiny" secondary @click="fillDemoUrls">填入示例试试</NButton>
          </NSpace>

          <NInput
            v-model:value="urlLines"
            type="textarea"
            :rows="5"
            class="mono"
            placeholder="https://example.com/module-a.sgmodule&#10;https://example.com/module-b.sgmodule"
          />

          <NSpace justify="end">
            <NButton type="primary" :loading="submitting" @click="handleBatchUrlImport">
              <template #icon>
                <AppIcons name="link" :size="15" />
              </template>
              开始导入
            </NButton>
          </NSpace>

          <div v-if="batchResults.length > 0" style="display: flex; flex-direction: column; gap: 8px">
            <NText strong style="font-size: 13px">导入结果</NText>
            <div
              v-for="row in batchResults"
              :key="row.id"
              class="modora-surface-card"
              style="padding: 10px 12px"
            >
              <div
                v-if="row.status === 'success'"
                style="display: flex; align-items: center; justify-content: space-between; gap: 8px"
              >
                <NSpace align="center" :size="8">
                  <NTag type="success" size="small">已导入</NTag>
                  <NText strong>{{ row.alias }}</NText>
                </NSpace>
                <NButton
                  size="tiny"
                  tertiary
                  type="primary"
                  @click="
                    () => {
                      emit('update:show', false)
                      navigateTo(`/modules/${row.instanceId}`)
                    }
                  "
                >
                  去设置
                </NButton>
              </div>

              <NSpace v-else vertical :size="6">
                <NSpace align="center" :size="8">
                  <NTag type="error" size="small">导入失败</NTag>
                  <NText type="error" style="font-size: 12.5px">{{ row.errorMessage }}</NText>
                </NSpace>
                <NSpace align="center" :wrap="false">
                  <NInput
                    v-model:value="retryInputs[row.id]"
                    size="small"
                    class="mono"
                    style="flex: 1"
                    placeholder="修改链接后点右侧重试"
                  />
                  <NButton
                    size="small"
                    type="primary"
                    secondary
                    :loading="retryingId === row.id"
                    @click="handleRetryLine(row)"
                  >
                    重试
                  </NButton>
                </NSpace>
              </NSpace>
            </div>
          </div>
        </NSpace>
      </NTabPane>

      <NTabPane name="text" tab="粘贴文本">
        <NSpace vertical :size="12">
          <NSpace align="center" justify="space-between">
            <NText depth="2" style="font-size: 13px">
              把 .sgmodule 文件的内容直接复制粘贴到这里。
            </NText>
            <NButton size="tiny" secondary @click="fillDemoText">填入示例试试</NButton>
          </NSpace>

          <NForm label-placement="top" :show-feedback="false">
            <NFormItem label="给它起个名字（不填就用模块原名）">
              <NInput v-model:value="textAlias" placeholder="例如：去广告规则" />
            </NFormItem>
            <NFormItem label="模块内容" style="margin-top: 10px">
              <NInput
                v-model:value="textContent"
                type="textarea"
                :rows="8"
                class="mono"
                placeholder="#!name=我的模块&#10;[Rule]&#10;DOMAIN,example.com,DIRECT"
              />
            </NFormItem>
          </NForm>

          <NAlert v-if="textPreview" type="info" :show-icon="false">
            已识别：{{ textPreview.upstreamName }} · 包含 {{ textPreview.argumentDefs.length }} 个可调参数
          </NAlert>

          <NSpace justify="end">
            <NButton type="primary" :loading="submitting" @click="handleTextImport">
              <template #icon>
                <AppIcons name="fileText" :size="15" />
              </template>
              导入模块
            </NButton>
          </NSpace>
        </NSpace>
      </NTabPane>

      <NTabPane name="file" tab="上传文件">
        <NSpace vertical :size="12">
          <label
            style="
              display: flex;
              flex-direction: column;
              align-items: center;
              justify-content: center;
              gap: 8px;
              padding: 26px 16px;
              border: 1.5px dashed var(--modora-border-strong);
              border-radius: 10px;
              background: var(--modora-bg-subtle);
              cursor: pointer;
            "
          >
            <AppIcons name="upload" :size="24" />
            <NText strong>点击选择电脑里的 .sgmodule 文件</NText>
            <NText depth="3" style="font-size: 12px">
              {{ fileName ? `已选文件：${fileName}` : '支持 .sgmodule、.conf 或 .txt 文件' }}
            </NText>
            <input
              type="file"
              accept=".sgmodule,.conf,.txt,text/plain"
              style="display: none"
              @change="handleFileSelect"
            />
          </label>

          <NForm label-placement="top" :show-feedback="false">
            <NFormItem label="模块名称">
              <NInput
                v-model:value="fileAlias"
                placeholder="留空或选文件后自动识别 #!name"
                @update:value="fileAliasTouched = true"
              />
            </NFormItem>
          </NForm>

          <NAlert v-if="filePreview" type="info" :show-icon="false">
            已识别：{{ filePreview.upstreamName }} · 包含 {{ filePreview.argumentDefs.length }} 个可调参数
          </NAlert>

          <NSpace justify="end">
            <NButton
              type="primary"
              :disabled="!fileContent.trim()"
              :loading="submitting"
              @click="handleFileImport"
            >
              确认导入
            </NButton>
          </NSpace>
        </NSpace>
      </NTabPane>
    </NTabs>
  </NModal>
</template>
