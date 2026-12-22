<script setup lang="ts">
import { computed, ref } from 'vue'
import { NBadge, NButton, NDrawer, NDrawerContent, NSpace, NTag, NText, useMessage } from 'naive-ui'
import AppIcons, { type IconName } from './AppIcons.vue'
import ImportModuleModal from './ImportModuleModal.vue'
import { useBreakpoint } from '../composables/useBreakpoint'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo, useRouter, type RouteSection } from '../composables/useRouter'

const store = useModoraStore()
const { route } = useRouter()
const { isMobile } = useBreakpoint(960)
const message = useMessage()

const mobileMenuOpen = ref(false)
const importModalOpen = ref(false)

interface NavItem {
  key: RouteSection
  label: string
  path: string
  icon: IconName
  badge?: number
  badgeType?: 'warning' | 'info'
}

const navItems = computed<NavItem[]>(() => [
  {
    key: 'overview',
    label: '首页',
    path: '/overview',
    icon: 'dashboard',
  },
  {
    key: 'subscriptions',
    label: '我的订阅',
    path: '/subscriptions',
    icon: 'layers',
    badge: store.pendingDraftCount.value || undefined,
    badgeType: 'warning',
  },
  {
    key: 'modules',
    label: '模块库',
    path: '/modules',
    icon: 'package',
    badge: store.pendingUpdateCount.value || undefined,
    badgeType: 'info',
  },
  {
    key: 'system',
    label: '设置',
    path: '/system',
    icon: 'shield',
  },
])

function go(path: string) {
  mobileMenuOpen.value = false
  navigateTo(path)
}

async function handleLockPreview() {
  try {
    await store.logout()
  } catch (err) {
    message.warning(err instanceof Error ? err.message : '退出请求失败，已清除本地登录状态')
  }
  message.info(
    store.metaStatus.value.mode === 'mock' ? '已锁定，输入任意密码可再次进入' : '已退出登录',
  )
  navigateTo('/login')
}
</script>

<template>
  <div style="min-height: 100vh; display: flex; background: var(--modora-bg-canvas)">
    <!-- Desktop Fixed Sidebar -->
    <aside
      v-if="!isMobile"
      style="
        width: 228px;
        flex-shrink: 0;
        border-right: 1px solid var(--modora-border);
        background: var(--modora-bg-surface);
        display: flex;
        flex-direction: column;
        justify-content: space-between;
        padding: 18px 14px;
        position: sticky;
        top: 0;
        height: 100vh;
      "
    >
      <div>
        <div
          style="
            display: flex;
            align-items: center;
            gap: 10px;
            padding: 4px 8px 18px;
            cursor: pointer;
          "
          @click="go('/overview')"
        >
          <div
            style="
              width: 34px;
              height: 34px;
              border-radius: 9px;
              display: flex;
              align-items: center;
              justify-content: center;
              background: var(--modora-accent-soft);
              color: var(--modora-accent);
            "
          >
            <AppIcons name="logo" :size="19" />
          </div>
          <div>
            <div style="font-size: 16px; font-weight: 700; line-height: 1.2">Modora</div>
            <NText depth="3" style="font-size: 11.5px">Surge 模块合集管理</NText>
          </div>
        </div>

        <nav style="display: flex; flex-direction: column; gap: 4px">
          <div
            v-for="item in navItems"
            :key="item.key"
            class="modora-nav-item"
            :class="{ active: route.section === item.key }"
            @click="go(item.path)"
          >
            <NSpace align="center" :size="10">
              <AppIcons :name="item.icon" :size="17" />
              <span>{{ item.label }}</span>
            </NSpace>
            <NBadge
              v-if="item.badge"
              :value="item.badge"
              :type="item.badgeType"
              :max="99"
            />
          </div>
        </nav>
      </div>

      <div
        class="modora-surface-card"
        style="
          padding: 10px 12px;
          background: var(--modora-bg-subtle);
          cursor: pointer;
        "
        @click="navigateTo('/system', { tab: 'backend' })"
      >
        <NSpace align="center" justify="space-between">
          <NText style="font-size: 12px; font-weight: 600">
            {{ store.metaStatus.value.mode === 'mock' ? '演示模式' : '服务状态' }}
          </NText>
          <NTag
            size="tiny"
            :type="store.metaStatus.value.backendOnline ? 'success' : 'warning'"
            :bordered="false"
          >
            {{
              store.metaStatus.value.mode === 'mock'
                ? '本地保存'
                : store.metaStatus.value.backendOnline
                  ? '服务在线'
                  : '服务离线'
            }}
          </NTag>
        </NSpace>
        <NText depth="3" style="font-size: 11.5px; display: block; margin-top: 4px">
          {{
            store.metaStatus.value.mode === 'mock'
              ? '数据保存在浏览器，点此查看连接状态'
              : store.unattendedStatus.value?.enabled
                ? `无人值守运行中 · ${store.metaStatus.value.meta.version}`
                : `版本 ${store.metaStatus.value.meta.version} · 点此查看详情`
          }}
        </NText>
      </div>
    </aside>

    <!-- Main Column -->
    <div style="flex: 1; min-width: 0; display: flex; flex-direction: column">
      <header
        style="
          height: 56px;
          padding: 0 20px;
          border-bottom: 1px solid var(--modora-border);
          background: var(--modora-bg-surface);
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 12px;
          position: sticky;
          top: 0;
          z-index: 20;
        "
      >
        <NSpace align="center" :size="10">
          <NButton v-if="isMobile" quaternary circle @click="mobileMenuOpen = true">
            <template #icon>
              <AppIcons name="menu" :size="18" />
            </template>
          </NButton>
          <NText v-if="isMobile" strong style="font-size: 16px">Modora</NText>
          <NTag
            size="small"
            :type="
              store.metaStatus.value.mode === 'mock'
                ? 'default'
                : store.metaStatus.value.backendOnline
                  ? 'success'
                  : 'error'
            "
            :bordered="false"
            style="cursor: pointer"
            @click="navigateTo('/system', { tab: 'backend' })"
          >
            {{
              store.metaStatus.value.mode === 'mock'
                ? (store.metaStatus.value.backendOnline ? '演示模式 · 服务在线' : '演示模式 · 本地数据')
                : (store.metaStatus.value.backendOnline ? `后端在线 · ${store.metaStatus.value.meta.version}` : '后端离线')
            }}
          </NTag>
        </NSpace>

        <NSpace align="center" :size="8">
          <NButton type="primary" size="small" @click="importModalOpen = true">
            <template #icon>
              <AppIcons name="plus" :size="15" />
            </template>
            导入模块
          </NButton>

          <NButton
            size="small"
            secondary
            circle
            :title="store.isDark.value ? '切换到浅色模式' : '切换到深色模式'"
            @click="store.toggleTheme"
          >
            <template #icon>
              <AppIcons :name="store.isDark.value ? 'sun' : 'moon'" :size="15" />
            </template>
          </NButton>

          <NButton
            size="small"
            quaternary
            circle
            :title="store.metaStatus.value.mode === 'mock' ? '锁定页面' : '退出登录'"
            @click="handleLockPreview"
          >
            <template #icon>
              <AppIcons name="lock" :size="15" />
            </template>
          </NButton>
        </NSpace>
      </header>

      <main style="flex: 1; padding: 20px; max-width: 1180px; width: 100%; margin: 0 auto">
        <slot />
      </main>
    </div>

    <!-- Mobile Navigation Drawer -->
    <NDrawer v-model:show="mobileMenuOpen" placement="left" :width="250">
      <NDrawerContent title="Modora" closable>
        <div style="display: flex; flex-direction: column; gap: 6px">
          <div
            v-for="item in navItems"
            :key="item.key"
            class="modora-nav-item"
            :class="{ active: route.section === item.key }"
            @click="go(item.path)"
          >
            <NSpace align="center" :size="10">
              <AppIcons :name="item.icon" :size="17" />
              <span>{{ item.label }}</span>
            </NSpace>
            <NBadge
              v-if="item.badge"
              :value="item.badge"
              :type="item.badgeType"
              :max="99"
            />
          </div>
        </div>
      </NDrawerContent>
    </NDrawer>

    <ImportModuleModal v-model:show="importModalOpen" />
  </div>
</template>
