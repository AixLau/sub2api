<template>
  <section v-if="state && (hasInstaller || state.devices.length)" class="space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h3 class="text-sm font-medium">{{ t('keys.useKeyModal.desktopProxy.title') }}</h3>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('keys.useKeyModal.desktopProxy.description') }}</p>
      </div>
      <button v-if="hasInstaller && !state.blocked" type="button" class="btn btn-primary text-xs" :disabled="issuing" @click="copyInstall">
        {{ copied ? t('keys.useKeyModal.copied') : t('keys.useKeyModal.desktopProxy.copyInstall') }}
      </button>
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
    <p v-if="setupFailed" role="alert" class="text-sm text-red-600">{{ t('keys.useKeyModal.desktopProxy.setupError') }}</p>
    <textarea v-if="manualCopy" :value="manualCopy" readonly rows="4" class="input text-xs" :aria-label="t('keys.useKeyModal.desktopProxy.copyInstall')" @focus="selectPrompt"></textarea>
    <p v-if="failed" role="alert" class="text-sm text-red-600">{{ t('keys.useKeyModal.desktopProxy.error') }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient, buildApiUrl } from '@/api/client'
import { useClipboard } from '@/composables/useClipboard'

interface ProxyState {
  download_url: string
  download_sha256: string
  mac_download_url?: string
  mac_download_sha256?: string
  blocked: boolean
  devices: { id: string; created_at: number }[]
}

const props = defineProps<{ apiKey: string }>()
const { t, locale } = useI18n()
const dateFormat = computed(() => new Intl.DateTimeFormat(locale.value, { dateStyle: 'medium', timeStyle: 'short' }))
const state = ref<ProxyState>()
const hasInstaller = computed(() => Boolean(state.value?.download_url || state.value?.mac_download_url))
const { copyToClipboard, copied } = useClipboard()
const issuing = ref(false)
const setupFailed = ref(false)
const manualCopy = ref('')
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
  if (!state.value || issuing.value) return
  issuing.value = true
  setupFailed.value = false
  manualCopy.value = ''
  try {
    // The setup endpoint authenticates the selected API key, not the panel JWT.
    const response = await fetch(buildApiUrl('/desktop-proxy/setup-code'), {
      method: 'POST',
      headers: { Authorization: `Bearer ${props.apiKey}` },
      cache: 'no-store',
      redirect: 'error',
      signal: controller.signal
    })
    if (!response.ok) throw new Error('Setup code request failed')
    const payload = await response.json()
    const code: unknown = payload?.data?.setup_code
    if (typeof code !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(code)) throw new Error('Invalid setup code')
    const windows = state.value.download_url ? t('keys.useKeyModal.desktopProxy.windowsSetup', {
      url: state.value.download_url,
      sha: state.value.download_sha256,
      command: `"${code}" | & ".\\AixLauCodexDesktopSetup.exe" install`
    }) : ''
    const mac = state.value.mac_download_url ? t('keys.useKeyModal.desktopProxy.macSetup', {
      url: state.value.mac_download_url,
      sha: state.value.mac_download_sha256,
      command: `printf '%s\\n' '${code}' | ./AixLauCodexDesktopSetup.app/Contents/MacOS/AixLauCodexDesktopSetup install`
    }) : ''
    const prompt = [t('keys.useKeyModal.desktopProxy.installPrompt'), windows, mac,
      t('keys.useKeyModal.desktopProxy.verifySetup')].filter(Boolean).join(' ')
    if (!(await copyToClipboard(prompt))) manualCopy.value = prompt
  } catch {
    if (!controller.signal.aborted) setupFailed.value = true
  } finally {
    issuing.value = false
  }
}

function selectPrompt(event: FocusEvent) {
  (event.currentTarget as HTMLTextAreaElement).select()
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
