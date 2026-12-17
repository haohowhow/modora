<script setup lang="ts">
import { onMounted, ref } from 'vue'
import {
  NAlert,
  NCard,
  NConfigProvider,
  NDescriptions,
  NDescriptionsItem,
  NLayout,
  NLayoutContent,
  NLayoutHeader,
  NSpace,
  NSpin,
  NTag,
  NText,
} from 'naive-ui'
import { fetchBackendMeta, type BackendMeta } from './api/client'

const loading = ref(true)
const error = ref<string | null>(null)
const meta = ref<BackendMeta | null>(null)

onMounted(async () => {
  try {
    meta.value = await fetchBackendMeta()
  } catch (err) {
    error.value = err instanceof Error ? err.message : String(err)
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <NConfigProvider>
    <NLayout style="min-height: 100vh">
      <NLayoutHeader bordered style="padding: 16px 24px">
        <NSpace align="center" justify="space-between">
          <NSpace align="center">
            <strong style="font-size: 18px">Modora</strong>
            <NTag size="small" type="info">M0 Skeleton</NTag>
          </NSpace>
          <NText depth="3">Self-hosted Surge Module Aggregator</NText>
        </NSpace>
      </NLayoutHeader>

      <NLayoutContent content-style="max-width: 760px; margin: 32px auto; padding: 0 16px">
        <NCard title="Backend Status">
          <NSpin :show="loading">
            <NAlert v-if="error" type="error" title="Unable to reach Modora backend">
              {{ error }}
            </NAlert>
            <NDescriptions v-else-if="meta" bordered :column="1" label-placement="left">
              <NDescriptionsItem label="Service">{{ meta.name }}</NDescriptionsItem>
              <NDescriptionsItem label="Version">{{ meta.version }}</NDescriptionsItem>
              <NDescriptionsItem label="Commit">{{ meta.commit }}</NDescriptionsItem>
              <NDescriptionsItem label="Build Time">{{ meta.build_time }}</NDescriptionsItem>
              <NDescriptionsItem label="Schema Version">{{ meta.schema_version }}</NDescriptionsItem>
              <NDescriptionsItem label="WebUI Embedded">
                {{ meta.webui_embedded ? 'Yes' : 'No (Vite dev proxy)' }}
              </NDescriptionsItem>
            </NDescriptions>
          </NSpin>
        </NCard>
      </NLayoutContent>
    </NLayout>
  </NConfigProvider>
</template>
