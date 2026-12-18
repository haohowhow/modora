<script setup lang="ts">
import { computed } from 'vue'
import { NEmpty, NSpace, NTag, NText } from 'naive-ui'
import AppIcons from './AppIcons.vue'
import type { DiffLine } from '../types/domain'

const props = withDefaults(
  defineProps<{
    lines: DiffLine[]
    title?: string
    maxHeight?: string
    emptyText?: string
  }>(),
  {
    title: '改动对比',
    maxHeight: '420px',
    emptyText: '和现在线上使用的版本完全一样，没有任何改动',
  },
)

const stats = computed(() => {
  let added = 0
  let removed = 0
  for (const line of props.lines) {
    if (line.type === 'add') added += 1
    if (line.type === 'remove') removed += 1
  }
  return { added, removed, hasChanges: added > 0 || removed > 0 }
})
</script>

<template>
  <div class="modora-surface-card" style="overflow: hidden">
    <div
      style="
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 10px 14px;
        border-bottom: 1px solid var(--modora-border);
        background: var(--modora-bg-subtle);
        flex-wrap: wrap;
      "
    >
      <NSpace align="center" :size="8">
        <AppIcons name="diff" :size="15" />
        <NText strong style="font-size: 13px">{{ title }}</NText>
      </NSpace>
      <NSpace align="center" :size="6">
        <NTag size="small" type="success" :bordered="false">+{{ stats.added }} 新增</NTag>
        <NTag size="small" type="error" :bordered="false">-{{ stats.removed }} 删除</NTag>
      </NSpace>
    </div>

    <div v-if="!stats.hasChanges" style="padding: 28px 16px">
      <NEmpty :description="emptyText" size="small" />
    </div>

    <div
      v-else
      class="mono"
      :style="{
        maxHeight,
        overflow: 'auto',
        background: 'var(--modora-code-bg)',
        fontSize: '12.5px',
        lineHeight: '1.6',
        padding: '6px 0',
      }"
    >
      <div
        v-for="(line, idx) in lines"
        :key="idx"
        :style="{
          display: 'flex',
          minWidth: 'max-content',
          padding: '0 14px',
          background:
            line.type === 'add'
              ? 'var(--modora-diff-add-bg)'
              : line.type === 'remove'
                ? 'var(--modora-diff-del-bg)'
                : 'transparent',
          color:
            line.type === 'add'
              ? 'var(--modora-diff-add-text)'
              : line.type === 'remove'
                ? 'var(--modora-diff-del-text)'
                : 'var(--modora-text)',
        }"
      >
        <span
          style="
            width: 38px;
            flex-shrink: 0;
            user-select: none;
            text-align: right;
            padding-right: 8px;
            color: var(--modora-text-subtle);
          "
        >
          {{ line.oldLine ?? '' }}
        </span>
        <span
          style="
            width: 38px;
            flex-shrink: 0;
            user-select: none;
            text-align: right;
            padding-right: 10px;
            color: var(--modora-text-subtle);
          "
        >
          {{ line.newLine ?? '' }}
        </span>
        <span style="width: 16px; flex-shrink: 0; user-select: none; font-weight: 700">
          {{ line.type === 'add' ? '+' : line.type === 'remove' ? '-' : ' ' }}
        </span>
        <span style="white-space: pre">{{ line.text || ' ' }}</span>
      </div>
    </div>
  </div>
</template>
