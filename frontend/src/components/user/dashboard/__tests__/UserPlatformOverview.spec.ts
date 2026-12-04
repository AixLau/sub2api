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
  requests_per_second: [0, 0.2, 1.4], previous_week_tokens: 14,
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
    expect(wrapper.get('.today .total').text()).toBe('3,000')
    expect(wrapper.get('.rate strong').text()).toBe('1.4')
    expect(wrapper.get('.week-summary').text()).toContain('+100%')
    expect(wrapper.get('.weekly-panel .total').text()).toBe('28')
    expect(wrapper.findAll('time').map(el=>el.attributes('datetime'))).toEqual(snapshot.days.map(d=>d.date))
    expect(wrapper.get('.month-stats').text()).toContain('—')
    await wrapper.get('.tabs button:last-child').trigger('click')
    expect(wrapper.get('.models').text()).toContain('Claude75%')
    expect(wrapper.get('.today .total').text()).toBe('3,000')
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
