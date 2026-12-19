<script setup lang="ts">
import { computed, ref } from 'vue'
import { NAlert, NButton, NCard, NForm, NFormItem, NInput, NSpace, NText, useMessage } from 'naive-ui'
import { ApiError } from '../api'
import AppIcons from './AppIcons.vue'
import { useModoraStore } from '../composables/useModoraStore'
import { navigateTo } from '../composables/useRouter'

const store = useModoraStore()
const message = useMessage()

const isMockMode = computed(() => store.metaStatus.value.mode === 'mock')
const password = ref(store.metaStatus.value.mode === 'mock' ? 'modora-demo' : '')
const loading = ref(false)
const loginHint = ref<string | null>(null)

async function handleLogin() {
  loading.value = true
  loginHint.value = null
  try {
    await store.login(password.value)
    message.success('欢迎回来')
    navigateTo('/overview')
  } catch (err) {
    if (err instanceof ApiError && err.status === 429) {
      loginHint.value = '登录失败次数过多，已暂时限流，请稍后再试。'
    } else if (err instanceof ApiError && err.code === 'ADMIN_NOT_INITIALIZED') {
      loginHint.value = '尚未初始化管理员密码，请在服务器执行 modora admin init 后重试。'
    } else {
      loginHint.value = err instanceof Error ? err.message : String(err)
    }
    message.error(loginHint.value)
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div
    style="
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 20px;
      background: var(--modora-bg-canvas);
    "
  >
    <NCard style="width: 400px; max-width: 100%">
      <NSpace vertical :size="16">
        <NSpace align="center" :size="12">
          <div
            style="
              width: 38px;
              height: 38px;
              border-radius: 10px;
              display: flex;
              align-items: center;
              justify-content: center;
              background: var(--modora-accent-soft);
              color: var(--modora-accent);
            "
          >
            <AppIcons name="logo" :size="20" />
          </div>
          <div>
            <div style="font-size: 18px; font-weight: 700">欢迎使用 Modora</div>
            <NText depth="3" style="font-size: 12.5px">把多个 Surge 模块合成一个，手机一次安装长期更新</NText>
          </div>
        </NSpace>

        <NAlert v-if="isMockMode" type="info" :show-icon="false">
          当前为体验模式，直接点击下方按钮或输入任意密码即可进入。
        </NAlert>
        <NAlert v-else-if="!store.metaStatus.value.backendOnline" type="warning" :show-icon="false">
          暂未检测到后端服务，请确认 Go 服务已启动后再登录。
        </NAlert>
        <NAlert v-if="loginHint" type="error" :show-icon="false">
          {{ loginHint }}
        </NAlert>

        <NForm label-placement="top" :show-feedback="false" @submit.prevent="handleLogin">
          <NFormItem label="管理密码">
            <NInput
              v-model:value="password"
              type="password"
              show-password-on="click"
              :placeholder="isMockMode ? '输入任意密码即可进入' : '请输入管理员密码'"
              @keyup.enter="handleLogin"
            />
          </NFormItem>
          <NButton
            type="primary"
            block
            size="large"
            style="margin-top: 16px"
            :loading="loading"
            @click="handleLogin"
          >
            进入控制台
          </NButton>
        </NForm>
      </NSpace>
    </NCard>
  </div>
</template>
