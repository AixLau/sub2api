import type { Account } from '@/types'

export function isChatGPTSubscription(account?: Pick<Account, 'platform' | 'type' | 'credentials'> | null): boolean {
  return account?.platform === 'openai' && account.type === 'oauth' && account.credentials?.auth_mode === 'chatgpt_subscription'
}
