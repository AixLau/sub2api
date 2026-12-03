import { afterEach, expect, it, vi } from 'vitest'
import html from '../../../../../backend/plugins/openai-bps-local/ui/index.html?raw'
import script from '../../../../../backend/plugins/openai-bps-local/ui/assets/warmup.js?raw'

const element = <T extends HTMLElement>(id: string) => document.getElementById(`warmup-${id}`) as T
function mount(request: ReturnType<typeof vi.fn>) {
  document.body.innerHTML = new DOMParser().parseFromString(html, 'text/html').body.innerHTML
  const host = { sub2apiPluginBridge: { request }, addEventListener: vi.fn(), configureBPSWarmup: (_: boolean) => {} }
  new Function('window', 'document', script)(host, document)
  host.configureBPSWarmup(true)
  element<HTMLButtonElement>('refresh').click()
}
const accounts = [{id: 7, name: 'first', schedulable: true}, {id: 9, name: 'second', schedulable: true}, {id: 11, name: 'paused', schedulable: false}]
afterEach(() => { vi.useRealTimers(); document.body.replaceChildren() })

it('sends only the selected schedulable account, and stops it on the first failure', async () => {
  vi.useFakeTimers()
  const request = vi.fn().mockResolvedValueOnce({accounts}).mockResolvedValueOnce({result: {completed:true}}).mockRejectedValueOnce(new Error('HTTP 429'))
  mount(request); await Promise.resolve()
  const inputs = element('accounts').querySelectorAll('input'); expect(inputs[2].disabled).toBe(true)
  expect(element<HTMLButtonElement>('start').disabled).toBe(true)
  inputs[1].click(); const count = element<HTMLInputElement>('count'); count.value='3'; count.dispatchEvent(new Event('input',{bubbles:true}))
  element<HTMLButtonElement>('start').click(); await vi.runAllTimersAsync()
  expect(request.mock.calls.slice(1)).toEqual(Array(2).fill(['plugin.bps.warmup.run', {account_id:9, model:'gpt-6.2-astra'}]))
  expect(element('progress').textContent).toContain('1/3，失败：HTTP 429')
})

it('stops queued accounts without replaying the completed request', async () => {
  vi.useFakeTimers(); const request=vi.fn().mockResolvedValueOnce({accounts}).mockResolvedValue({result:{completed:true}})
  mount(request); await Promise.resolve(); const inputs=element('accounts').querySelectorAll('input');inputs[0].click();inputs[1].click();element<HTMLButtonElement>('start').click();await Promise.resolve();element<HTMLButtonElement>('stop').click();await vi.runAllTimersAsync()
  expect(request).toHaveBeenCalledTimes(2);expect(element('message').textContent).toContain('已停止。完成 1/2')
})
