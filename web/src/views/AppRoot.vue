<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { NButton, NResult, NSpin, NText } from 'naive-ui'
import AppShell from '../components/AppShell.vue'
import LoginView from '../components/LoginView.vue'
import { useModoraStore } from '../composables/useModoraStore'
import { useRouter } from '../composables/useRouter'
import ModuleDetailView from './ModuleDetailView.vue'
import ModulesView from './ModulesView.vue'
import OverviewView from './OverviewView.vue'
import SubscriptionsView from './SubscriptionsView.vue'
import SystemView from './SystemView.vue'

const store = useModoraStore()
const { route } = useRouter()

onMounted(() => {
  store.bootstrap()
})

const showLogin = computed(
  () => (store.passwordLogin.value && route.value.section === 'login') || !store.authenticated.value,
)
</script>

<template>
  <div v-if="!store.initialized.value" style="padding: 80px 16px; text-align: center">
    <NResult
      v-if="store.bootstrapError.value"
      status="error"
      title="无法连接到后端服务"
      :description="store.bootstrapError.value"
    >
      <template #footer>
        <NButton type="primary" @click="store.bootstrap()">重试连接</NButton>
      </template>
    </NResult>
    <template v-else>
      <NSpin size="medium" />
      <NText depth="3" style="display: block; margin-top: 12px">正在加载 Modora 控制台...</NText>
    </template>
  </div>
  <NResult v-else-if="showLogin && !store.passwordLogin.value" status="warning"
    title="未获取到代理登录身份" description="请通过认证代理访问控制台，或重新登录认证服务。">
    <template #footer><NButton tag="a" href="/">重新访问</NButton></template>
  </NResult>
  <LoginView v-else-if="showLogin" />
  <AppShell v-else>
    <OverviewView v-if="route.section === 'overview'" />
    <SubscriptionsView v-else-if="route.section === 'subscriptions'" />
    <ModuleDetailView v-else-if="route.section === 'modules' && route.id" />
    <ModulesView v-else-if="route.section === 'modules'" />
    <SystemView v-else-if="route.section === 'system'" />
  </AppShell>
</template>
