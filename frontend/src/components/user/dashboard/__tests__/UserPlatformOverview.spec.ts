import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import zh from '@/i18n/locales/zh/dashboard'
import { usageAPI, type PlatformDashboard } from '@/api/usage'
import UserPlatformOverview from '../UserPlatformOverview.vue'

vi.mock('@/api/usage', () => ({ usageAPI: { getPlatformDashboard: vi.fn() } }))
const snapshot: PlatformDashboard = {
  as_of: '2026-12-04T16:00:00Z', today_tokens: 3000, yesterday_to_now_tokens: 2000,
  month_tokens: 5000, month_requests: 4, active_users: 2, mean_first_token_ms: null,
  hourly_requests: Array.from({ length: 24 }, (_, i) => ({
    start: new Date(Date.UTC(2026, 11, 3, 16+i)).toISOString(), requests: i,
  })), previous_week_tokens: 14,
  models: [{ family: 'claude', requests: 3 }, {family:'other', requests:1}],
  days: [27,28,29,30,1,2,3].map((day,i) => ({ date:`2026-${day>3?'11':'12'}-${String(day).padStart(2,'0')}`,tokens:i+1 }))
}
function render() {
  return mount(UserPlatformOverview, { global:{plugins:[createI18n({ legacy:false,locale:'zh',messages:{zh:{...zh,errors:{tryAgain:'重试'},common:{loading:'加载中'}}} })]} })
}

describe('platform overview', () => {
  it('renders the API buckets, compares complete weeks and switches to model request shares', async () => {
    vi.mocked(usageAPI.getPlatformDashboard).mockResolvedValue(snapshot)
    const wrapper=render();await flushPromises()
    expect(wrapper.get('.today .total').text()).toBe('15,000')
    expect(wrapper.get('.rate strong').text()).toBe('115')
    expect(wrapper.get('.rate h3').text()).toContain('近 24 小时')
    expect(wrapper.get('.rate').text()).not.toContain('次/秒')
    expect(wrapper.findAll('.hour-hits button')).toHaveLength(24)
    expect(wrapper.findAll('.hour-ticks span').map(el => el.text())).toEqual(['16:00', '04:00', '15:00'])
    await wrapper.findAll('.hour-hits button')[3].trigger('focus')
    expect(wrapper.get('.hour-tooltip').text()).toBe('12-03 19:00 · 15 次')
    expect(wrapper.get('.today .comparison').text()).toContain('+50%')
    expect(wrapper.get('.week-summary').text()).toContain('+100%')
    expect(wrapper.get('.weekly-panel h2').text()).toBe('近 7 天全站用量')
    expect(wrapper.get('.axis').text()).toBe('0')
    expect(wrapper.get('.latest-hour').text()).toBe('115')
    expect(wrapper.findAll('.number-ticker')).toHaveLength(2)
    expect(wrapper.findAll('.column b').map(el => Number(el.text()))).toEqual([5, 10, 15, 20, 25, 30, 35])
    expect(wrapper.get('.bars li').attributes('title')).toContain('5 Token')
    expect(wrapper.findAll('.month-stats b').map(el => el.text())).toEqual(['2.5万', '20', '10', '—'])
    expect(wrapper.get('.weekly-panel .total').text()).toBe('140')
    expect(wrapper.findAll('time').map(el=>el.attributes('datetime'))).toEqual(snapshot.days.map(d=>d.date))
    expect(wrapper.get('.month-stats').text()).toContain('—')
    await wrapper.get('.tabs button:last-child').trigger('click')
    expect(wrapper.get('.models li').attributes('title')).toBe('Claude · 15')
    expect(wrapper.get('.models').text()).toContain('Claude75%')
    expect(wrapper.get('.today .total').text()).toBe('15,000')
    wrapper.unmount()
  })
  it('scales usage once across refreshes and displays the measured first-token latency', async () => {
    const raw = { ...snapshot, mean_first_token_ms: 240, previous_week_tokens: 3000,
      days: snapshot.days.map(day => ({ ...day, tokens: 500 })) }
    vi.mocked(usageAPI.getPlatformDashboard).mockResolvedValue(raw)
    const wrapper = render()
    await flushPromises()
    await wrapper.vm.refresh()
    expect(wrapper.get('.week-summary .value-line').attributes('title')).toBe('17,500')
    expect(wrapper.get('.weekly-panel .total').text()).toBe('1.75')
    expect(wrapper.get('.weekly-panel figcaption').text()).toContain('万 Token')
    expect(wrapper.get('.month-stats > div:last-child b').text()).toBe('0.24s')
    expect(raw.days[0].tokens).toBe(500)
    wrapper.unmount()
  })
  it('distinguishes an unavailable snapshot from zero usage and a zero comparison baseline', async () => {
    const log=vi.spyOn(console,'error').mockImplementation(()=>{})
    vi.mocked(usageAPI.getPlatformDashboard).mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({...snapshot,models:[],previous_week_tokens:0,month_requests:0})
    const wrapper=render();await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('加载失败');expect(wrapper.find('.bars').exists()).toBe(false)
    await wrapper.get('[role="alert"] button').trigger('click');await flushPromises()
    expect(wrapper.get('.week-summary').text()).toContain('上期为零')
    await wrapper.get('.tabs button:last-child').trigger('click');expect(wrapper.get('.models').text()).toContain('暂无请求')
    wrapper.unmount();log.mockRestore()
  })
})
