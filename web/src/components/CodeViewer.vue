<script setup lang="ts">
import { computed, nextTick, onBeforeUpdate, onMounted, ref, watch } from 'vue'
import { NButton, NSpace, NTag, NText, useMessage } from 'naive-ui'
import AppIcons from './AppIcons.vue'
import { copyTextToClipboard } from '../utils/format'

const props = withDefaults(
  defineProps<{
    content: string
    highlightLine?: number
    maxHeight?: string
    title?: string
  }>(),
  {
    highlightLine: undefined,
    maxHeight: '440px',
    title: undefined,
  },
)

const message = useMessage()
const lineRefs = ref<Record<number, HTMLElement>>({})

const lines = computed(() => props.content.replace(/\r\n/g, '\n').split('\n'))

function setLineRef(lineNumber: number, el: unknown): void {
  if (el instanceof HTMLElement) {
    lineRefs.value[lineNumber] = el
  }
}

async function scrollToHighlight() {
  if (!props.highlightLine) return
  await nextTick()
  const el = lineRefs.value[props.highlightLine]
  if (el && typeof el.scrollIntoView === 'function') {
    el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }
}

onBeforeUpdate(() => {
  lineRefs.value = {}
})

onMounted(scrollToHighlight)
watch(() => [props.highlightLine, props.content], scrollToHighlight)

async function handleCopy() {
  const ok = await copyTextToClipboard(props.content)
  if (ok) {
    message.success('已复制纯文本内容到剪贴板')
  } else {
    message.warning('当前环境不支持自动剪贴板写入，请手动复制')
  }
}
</script>

<template>
  <div class="modora-surface-card" style="overflow: hidden">
    <div
      style="
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 10px 14px;
        border-bottom: 1px solid var(--modora-border);
        background: var(--modora-bg-subtle);
      "
    >
      <NSpace align="center" :size="8">
        <AppIcons name="code" :size="15" />
        <NText strong style="font-size: 13px">{{ title || '模块源码' }}</NText>
        <NTag size="small" :bordered="false">共 {{ lines.length }} 行</NTag>
        <NTag v-if="highlightLine" size="small" type="warning">
          第 {{ highlightLine }} 行
        </NTag>
      </NSpace>
      <NButton size="tiny" secondary @click="handleCopy">
        <template #icon>
          <AppIcons name="copy" :size="13" />
        </template>
        复制全部
      </NButton>
    </div>

    <div
      class="mono"
      :style="{
        maxHeight,
        overflow: 'auto',
        background: 'var(--modora-code-bg)',
        fontSize: '12.5px',
        lineHeight: '1.65',
        padding: '8px 0',
      }"
    >
      <div
        v-for="(lineText, idx) in lines"
        :key="idx"
        :ref="(el) => setLineRef(idx + 1, el)"
        :class="{ 'modora-code-line-highlighted': highlightLine === idx + 1 }"
        style="display: flex; min-width: max-content; padding: 0 14px"
      >
        <span
          style="
            width: 44px;
            flex-shrink: 0;
            user-select: none;
            text-align: right;
            padding-right: 14px;
            color: var(--modora-text-subtle);
          "
        >
          {{ idx + 1 }}
        </span>
        <span style="white-space: pre; color: var(--modora-text)">{{ lineText || ' ' }}</span>
      </div>
    </div>
  </div>
</template>
