import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import CodexDesktopProxy from '../CodexDesktopProxy.vue'

const { get, remove, copy } = vi.hoisted(() => ({
  get: vi.fn(),
  remove: vi.fn(),
  copy: vi.fn(),
}))
vi.mock('@/api/client', () => ({ apiClient: { get, delete: remove } }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: copy, copied: false }) }))
vi.mock('vue-i18n', async () => {
  const { ref } = await import('vue')
  return { useI18n: () => ({ t: (key: string, args?: unknown) => key + (args ? JSON.stringify(args) : ''), locale: ref('en-US') }) }
})

describe('CodexDesktopProxy', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.restoreAllMocks()
  })

  it('hides the feature until the backend enables it', async () => {
    get.mockRejectedValueOnce({ status: 404 })
    const wrapper = mount(CodexDesktopProxy)
    await flushPromises()
    expect(wrapper.find('section').exists()).toBe(false)
  })

  it('copies a download URL and pinned digest, and revokes only the selected device', async () => {
    const url = 'https://example.org/codex.zip'
    const digest = 'd'.repeat(64)
    const id = 'a'.repeat(64)
    get
      .mockResolvedValueOnce({ data: { download_url: url, download_sha256: digest, blocked: false, devices: [{ id, created_at: 1796510000 }] } })
      .mockResolvedValueOnce({ data: { download_url: url, download_sha256: digest, blocked: false, devices: [] } })
    remove.mockResolvedValueOnce({})
    vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    const wrapper = mount(CodexDesktopProxy)
    await flushPromises()
    expect(wrapper.get('a').attributes('href')).toBe(url)
    await wrapper.findAll('button')[0].trigger('click')
    expect(copy).toHaveBeenCalledWith(expect.stringContaining(`"url":"${url}","sha":"${digest}"`))
    await wrapper.findAll('button')[1].trigger('click')
    await flushPromises()
    expect(remove).toHaveBeenCalledWith(`/desktop-proxy/devices/${id}`)
    expect(wrapper.find('li').exists()).toBe(false)
  })
})
