<template>
  <section v-if="state && (state.download_url || state.devices.length)" class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h3 class="text-sm font-medium">{{ t('keys.useKeyModal.desktopProxy.title') }}</h3>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('keys.useKeyModal.desktopProxy.description') }}</p>
      </div>
      <div v-if="state.download_url && !state.blocked" class="flex flex-wrap gap-2">
        <button type="button" class="btn btn-primary text-xs" @click="copyInstall">
          {{ copied ? t('keys.useKeyModal.copied') : t('keys.useKeyModal.desktopProxy.copyInstall') }}
        </button>
        <a :href="state.download_url" class="btn btn-secondary text-xs" target="_blank" rel="noopener noreferrer">
          {{ t('keys.useKeyModal.desktopProxy.download') }}
        </a>
      </div>
    </div>
    <p v-if="state.blocked" class="text-sm text-red-600">{{ t('keys.useKeyModal.desktopProxy.blocked') }}</p>
    <ul v-if="state.devices.length" class="divide-y divide-gray-200 text-sm dark:divide-dark-700">
      <li v-for="device in state.devices" :key="device.id" class="flex flex-wrap items-center justify-between gap-2 py-2">
        <span>{{ t('keys.useKeyModal.desktopProxy.device', { id: device.id.slice(0, 8) }) }} · {{ dateFormat.format(new Date(device.created_at * 1000)) }}</span>
        <button type="button" class="btn btn-secondary text-xs" :disabled="Boolean(revoking)" @click="revoke(device.id)">
          {{ t('keys.useKeyModal.desktopProxy.revoke') }}
        </button>
      </li>
    </ul>
    <p v-if="failed" role="alert" class="text-sm text-red-600">{{ t('keys.useKeyModal.desktopProxy.error') }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'
import { useClipboard } from '@/composables/useClipboard'

interface ProxyState {
  download_url: string
  download_sha256: string
  blocked: boolean
  devices: { id: string; created_at: number }[]
}

const { t, locale } = useI18n()
const dateFormat = computed(() => new Intl.DateTimeFormat(locale.value, { dateStyle: 'medium', timeStyle: 'short' }))
const state = ref<ProxyState>()
const { copyToClipboard, copied } = useClipboard()
const revoking = ref('')
const failed = ref(false)
const controller = new AbortController()
onUnmounted(() => controller.abort())

async function load() {
  const { data } = await apiClient.get<ProxyState>('/desktop-proxy/devices', { signal: controller.signal })
  state.value = data
}

void load().catch(() => { state.value = undefined })

async function copyInstall() {
  if (!state.value) return
  await copyToClipboard(t('keys.useKeyModal.desktopProxy.installPrompt', {
    url: state.value.download_url,
    sha: state.value.download_sha256
  }))
}

async function revoke(id: string) {
  if (!window.confirm(t('keys.useKeyModal.desktopProxy.confirmRevoke'))) return
  revoking.value = id
  failed.value = false
  try {
    await apiClient.delete(`/desktop-proxy/devices/${id}`)
    await load()
  } catch {
    failed.value = true
  } finally {
    revoking.value = ''
  }
}
</script>
