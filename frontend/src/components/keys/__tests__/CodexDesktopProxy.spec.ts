import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import CodexDesktopProxy from '../CodexDesktopProxy.vue'

const { get, remove, copy } = vi.hoisted(() => ({
  get: vi.fn(),
  remove: vi.fn(),
  copy: vi.fn(),
}))
vi.mock('@/api/client', () => ({ apiClient: { get, delete: remove }, buildApiUrl: (path: string) => `/api/v1${path}` }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: copy, copied: false }) }))
vi.mock('vue-i18n', async () => {
  const { ref } = await import('vue')
  return { useI18n: () => ({ t: (key: string, args?: unknown) => key + (args ? JSON.stringify(args) : ''), locale: ref('en-US') }) }
})

describe('CodexDesktopProxy', () => {
  const apiKey = 'existing-key'
  afterEach(() => vi.unstubAllGlobals())
  beforeEach(() => {
    vi.resetAllMocks()
    vi.restoreAllMocks()
  })

  it('hides the feature until the backend enables it', async () => {
    get.mockRejectedValueOnce({ status: 404 })
    const wrapper = mount(CodexDesktopProxy, { props: { apiKey } })
    await flushPromises()
    expect(wrapper.find('section').exists()).toBe(false)
  })

  it('copies both platform installers with one shared code, and revokes only the selected device', async () => {
    const url = 'https://example.org/codex.zip'
    const digest = 'd'.repeat(64)
    const macURL = 'https://example.org/codex-mac.zip'
    const macDigest = 'e'.repeat(64)
    const id = 'a'.repeat(64)
    get
      .mockResolvedValueOnce({ data: { download_url: url, download_sha256: digest, mac_download_url: macURL, mac_download_sha256: macDigest, blocked: false, devices: [{ id, created_at: 1796510000 }] } })
      .mockResolvedValueOnce({ data: { download_url: url, download_sha256: digest, mac_download_url: macURL, mac_download_sha256: macDigest, blocked: false, devices: [] } })
    const code = 'c'.repeat(43)
    const issue = vi.fn().mockResolvedValue({ ok: true, json: async () => ({ data: { setup_code: code } }) })
    vi.stubGlobal('fetch', issue)
    copy.mockResolvedValue(true)
    remove.mockResolvedValueOnce({})
    vi.spyOn(window, 'confirm').mockReturnValueOnce(true)
    const wrapper = mount(CodexDesktopProxy, { props: { apiKey } })
    await flushPromises()
    await wrapper.findAll('button')[0].trigger('click')
    await flushPromises()
    expect(issue).toHaveBeenCalledWith('/api/v1/desktop-proxy/setup-code', expect.objectContaining({
      method: 'POST', headers: { Authorization: `Bearer ${apiKey}` }, redirect: 'error'
    }))
    const prompt = copy.mock.calls[0][0] as string
    expect(prompt).toContain(url)
    expect(prompt).toContain(digest)
    expect(prompt).toContain(macURL)
    expect(prompt).toContain(macDigest)
    expect(prompt).toContain(JSON.stringify(`printf '%s\\n' '${code}' | ./AixLauCodexDesktopSetup.app/Contents/MacOS/AixLauCodexDesktopSetup install`))
    expect(issue).toHaveBeenCalledTimes(1)
    expect(prompt).toContain(JSON.stringify(`"${code}" | & ".\\AixLauCodexDesktopSetup.exe" install`))
    expect(prompt).not.toContain(apiKey)
    await wrapper.findAll('button')[1].trigger('click')
    await flushPromises()
    expect(remove).toHaveBeenCalledWith(`/desktop-proxy/devices/${id}`)
    expect(wrapper.find('li').exists()).toBe(false)
  })
})
