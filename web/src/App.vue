<script setup lang="ts">
import { computed, watchEffect } from 'vue'
import {
  NConfigProvider,
  NDialogProvider,
  NGlobalStyle,
  NMessageProvider,
  darkTheme,
  dateZhCN,
  zhCN,
  type GlobalThemeOverrides,
} from 'naive-ui'
import { useModoraStore } from './composables/useModoraStore'
import AppRoot from './views/AppRoot.vue'

const store = useModoraStore()

const theme = computed(() => (store.isDark.value ? darkTheme : null))

const themeOverrides = computed<GlobalThemeOverrides>(() => ({
  common: {
    primaryColor: store.isDark.value ? '#3b82f6' : '#2563eb',
    primaryColorHover: store.isDark.value ? '#60a5fa' : '#1d4ed8',
    primaryColorPressed: store.isDark.value ? '#2563eb' : '#1e40af',
    borderRadius: '12px',
    fontFamily: "-apple-system, BlinkMacSystemFont, 'SF Pro Display', 'PingFang SC', 'Microsoft YaHei', sans-serif",
    fontSize: '14px',
    fontSizeSmall: '13px',
    fontSizeMedium: '14px',
    fontSizeLarge: '15px',
    heightSmall: '30px',
    heightMedium: '36px',
    heightLarge: '44px',
  },
}))

watchEffect(() => {
  if (typeof document !== 'undefined') {
    document.documentElement.classList.toggle('modora-dark', store.isDark.value)
  }
})
</script>

<template>
  <NConfigProvider
    :theme="theme"
    :theme-overrides="themeOverrides"
    :locale="zhCN"
    :date-locale="dateZhCN"
  >
    <NGlobalStyle />
    <NMessageProvider>
      <NDialogProvider>
        <AppRoot />
      </NDialogProvider>
    </NMessageProvider>
  </NConfigProvider>
</template>
