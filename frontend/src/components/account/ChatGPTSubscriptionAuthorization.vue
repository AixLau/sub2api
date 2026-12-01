<template>
  <div class="space-y-4" data-testid="chatgpt-subscription-authorization">
    <p class="text-sm text-gray-600 dark:text-gray-300">{{ t('admin.accounts.chatgptSubscription.callbackHelp') }}</p>
    <div class="flex flex-wrap items-center gap-3">
      <button type="button" class="btn btn-secondary" :disabled="busy" @click="generate">
        {{ t('admin.accounts.chatgptSubscription.generate') }}
      </button>
      <a v-if="authUrl" :href="authUrl" target="_blank" rel="noopener noreferrer" class="btn btn-secondary">
        {{ t('admin.accounts.chatgptSubscription.open') }}
      </a>
    </div>
    <label v-if="sessionId" class="block">
      <span class="input-label">{{ t('admin.accounts.chatgptSubscription.callback') }}</span>
      <input v-model="callback" class="input" type="text" dir="ltr" autocomplete="off" :disabled="busy"
        placeholder="http://127.0.0.1:1455/auth/callback?…" @keydown.enter.prevent="submit" />
    </label>
    <p v-if="error" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ error }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { ChatGPTSubscriptionAccountSettings } from '@/api/admin/accounts'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = defineProps<{
  proxyId?: number | null
  accountId?: number
  settings?: ChatGPTSubscriptionAccountSettings
}>()
const emit = defineEmits<{ authorized: [] }>()
const { t } = useI18n()
const authUrl = ref('')
const sessionId = ref('')
const callback = ref('')
const error = ref('')
const busy = ref(false)
const canSubmit = computed(() => !!sessionId.value && !!callback.value.trim() && !busy.value)

async function generate() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  authUrl.value = ''
  sessionId.value = ''
  callback.value = ''
  try {
    const result = await adminAPI.accounts.generateChatGPTSubscriptionURL(props.proxyId, props.accountId)
    const auth = new URL(result.auth_url)
    if (auth.origin !== 'https://auth.openai.com' || auth.pathname !== '/api/accounts/authorize') throw new Error('Invalid authorization URL')
    authUrl.value = auth.href
    sessionId.value = result.session_id
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('admin.accounts.oauth.openai.failedToGenerateUrl'))
  } finally {
    busy.value = false
  }
}

async function submit() {
  if (!canSubmit.value || (props.accountId == null && !props.settings)) return
  busy.value = true
  error.value = ''
  try {
    if (props.accountId != null) {
      await adminAPI.accounts.reauthorizeChatGPTSubscription(props.accountId, sessionId.value, callback.value.trim())
    } else if (props.settings) {
      await adminAPI.accounts.createChatGPTSubscriptionAccount(props.settings, sessionId.value, callback.value.trim())
    }
    callback.value = ''
    sessionId.value = ''
    authUrl.value = ''
    emit('authorized')
  } catch (err) {
    error.value = extractApiErrorMessage(err, t('admin.accounts.oauth.openai.failedToExchangeCode'))
  } finally {
    busy.value = false
  }
}

defineExpose({ busy, canSubmit, submit })
</script>
