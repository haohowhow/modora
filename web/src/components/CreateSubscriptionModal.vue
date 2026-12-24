<script setup lang="ts">
import { ref, watch } from 'vue'
import {
  NButton,
  NForm,
  NFormItem,
  NInput,
  NModal,
  NSelect,
  NSpace,
  NText,
  useMessage,
} from 'naive-ui'
import type { AutoPublishPolicy } from '../types/domain'
import { useModoraStore } from '../composables/useModoraStore'

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  'update:show': [val: boolean]
  created: [payload: { subscriptionId: string; oneTimeUrl: string; name: string }]
}>()

const store = useModoraStore()
const message = useMessage()

const name = ref('')
const slug = ref('')
const slugEdited = ref(false)
const platform = ref<'ios' | 'macos' | 'tvos'>('ios')
const coreVersion = ref('5.24')
const autoPublishPolicy = ref<AutoPublishPolicy>('manual')
const submitting = ref(false)

watch(name, (val) => {
  if (!slugEdited.value) {
    slug.value = val
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 40)
      .replace(/-+$/g, '')
  }
})

watch(
  () => props.show,
  (open) => {
    if (open) {
      name.value = ''
      slug.value = ''
      slugEdited.value = false
      platform.value = 'ios'
      coreVersion.value = '5.24'
      autoPublishPolicy.value = 'manual'
    }
  },
)

async function handleSubmit() {
  if (!name.value.trim()) {
    message.warning('请先填写订阅名称')
    return
  }
  const normalizedSlug = slug.value.trim().toLowerCase()
  if (!normalizedSlug || !/^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$/.test(normalizedSlug)) {
    message.warning('链接后缀仅支持小写字母、数字和连字符（2~40 位，且不能以连字符开头或结尾）')
    return
  }
  submitting.value = true
  try {
    const res = await store.createSubscription({
      name: name.value.trim(),
      slug: slug.value.trim(),
      platform: platform.value,
      coreVersion: coreVersion.value.trim() || '5.24',
      autoPublishPolicy: autoPublishPolicy.value,
    })
    emit('update:show', false)
    emit('created', {
      subscriptionId: res.subscription.id,
      oneTimeUrl: res.oneTimeDownloadUrl,
      name: res.subscription.name,
    })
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
    title="新建订阅"
    style="width: 480px; max-width: 94vw"
    @update:show="emit('update:show', $event)"
  >
    <NForm label-placement="top" :show-feedback="false">
      <NFormItem label="订阅名称（会显示在手机 Surge 模块列表里）">
        <NInput v-model:value="name" placeholder="例如：日常使用" />
      </NFormItem>

      <NFormItem label="链接后缀（英文或数字，方便区分不同设备）" style="margin-top: 12px">
        <NInput
          v-model:value="slug"
          class="mono"
          placeholder="例如：my-iphone"
          @input="slugEdited = true"
        />
      </NFormItem>
      <NText depth="3" class="mono" style="font-size: 12px; display: block; margin-top: 4px">
        生成的地址格式：/sub/专属密码/{{ slug || 'my-iphone' }}.sgmodule
      </NText>

      <div style="display: grid; grid-template-columns: 1fr 1fr; gap: 12px; margin-top: 12px">
        <NFormItem label="使用设备">
          <NSelect
            v-model:value="platform"
            :options="[
              { label: 'Surge iOS (iPhone / iPad)', value: 'ios' },
              { label: 'Surge Mac', value: 'macos' },
              { label: 'Surge tvOS (Apple TV)', value: 'tvos' },
            ]"
          />
        </NFormItem>
        <NFormItem label="Surge 版本">
          <NInput v-model:value="coreVersion" placeholder="5.24" />
        </NFormItem>
      </div>

      <NFormItem label="更新方式" style="margin-top: 12px">
        <NSelect
          v-model:value="autoPublishPolicy"
          :options="[
            { label: '手动确认后再发布（推荐）', value: 'manual' },
            { label: '跟随无人值守策略自动发布', value: 'safe' },
            { label: '暂停自动更新', value: 'paused' },
          ]"
        />
      </NFormItem>

      <NSpace justify="end" style="margin-top: 18px">
        <NButton @click="emit('update:show', false)">取消</NButton>
        <NButton type="primary" :loading="submitting" @click="handleSubmit">
          创建并获取链接
        </NButton>
      </NSpace>
    </NForm>
  </NModal>
</template>
