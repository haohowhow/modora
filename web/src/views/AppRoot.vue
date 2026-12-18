<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { NSpin, NText } from 'naive-ui'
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
  () => route.value.section === 'login' || !store.authenticated.value,
)
</script>

<template>
  <LoginView v-if="showLogin" />
  <AppShell v-else>
    <div v-if="!store.initialized.value" style="padding: 80px 0; text-align: center">
      <NSpin size="medium" />
      <NText depth="3" style="display: block; margin-top: 12px">正在加载 Modora 控制台...</NText>
    </div>

    <template v-else>
      <OverviewView v-if="route.section === 'overview'" />
      <SubscriptionsView v-else-if="route.section === 'subscriptions'" />
      <ModuleDetailView v-else-if="route.section === 'modules' && route.id" />
      <ModulesView v-else-if="route.section === 'modules'" />
      <SystemView v-else-if="route.section === 'system'" />
    </template>
  </AppShell>
</template>
