<script setup lang="ts">
import { NAlert, NButton, NModal, NSpace, NText, useMessage } from 'naive-ui'
import AppIcons from './AppIcons.vue'
import { copyTextToClipboard } from '../utils/format'

const props = withDefaults(
  defineProps<{
    show: boolean
    title: string
    secretValue: string
    description?: string
    kind?: 'subscription' | 'token'
  }>(),
  {
    description: undefined,
    kind: 'subscription',
  },
)

const emit = defineEmits<{
  'update:show': [val: boolean]
}>()

const message = useMessage()

async function handleCopy() {
  const ok = await copyTextToClipboard(props.secretValue)
  if (ok) {
    message.success(
      props.kind === 'token' ? '已复制完整 API 密钥' : '已复制完整链接，请直接粘贴到 Surge 中',
    )
  } else {
    message.warning('自动复制失败，请手动选中上方文字复制')
  }
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="title"
    style="width: 540px; max-width: 94vw"
    :mask-closable="false"
    @update:show="emit('update:show', $event)"
  >
    <NSpace vertical :size="14">
      <NAlert type="warning" title="请立即复制保存">
        {{
          kind === 'token'
            ? '为了保护隐私，这个包含完整密钥的 API 令牌只显示这一次。关闭弹窗后页面上只会显示打码后的前缀，请不要泄露给他人。'
            : '为了保护隐私，这个包含完整密钥的地址只显示这一次。关闭弹窗后页面上只会显示打码后的地址，请不要把它发给他人。'
        }}
      </NAlert>

      <NText v-if="description" depth="2" style="font-size: 13px">
        {{ description }}
      </NText>

      <div
        class="mono"
        style="
          padding: 12px 14px;
          border-radius: 8px;
          border: 1px solid var(--modora-border-strong);
          background: var(--modora-code-bg);
          word-break: break-all;
          font-size: 13px;
          user-select: all;
        "
      >
        {{ secretValue }}
      </div>

      <NSpace justify="end">
        <NButton type="primary" @click="handleCopy">
          <template #icon>
            <AppIcons name="copy" :size="15" />
          </template>
          {{ kind === 'token' ? '复制密钥' : '复制地址' }}
        </NButton>
        <NButton @click="emit('update:show', false)">我已保存，关闭</NButton>
      </NSpace>
    </NSpace>
  </NModal>
</template>
