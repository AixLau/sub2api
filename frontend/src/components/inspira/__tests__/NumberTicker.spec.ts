/**
 * NumberTicker 冒烟测试
 */
import { describe, it, expect, vi } from 'vitest'
import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import NumberTicker from '../NumberTicker.vue'

describe('NumberTicker', () => {
  it('渲染为 span', () => {
    const wrapper = mount(NumberTicker, { props: { value: 42, duration: 0 } })
    expect(wrapper.element.tagName).toBe('SPAN')
  })

  it('duration=0 时立即显示最终格式化值（千分位）', () => {
    const wrapper = mount(NumberTicker, { props: { value: 1234, duration: 0 } })
    expect(wrapper.text()).toBe('1,234')
  })

  it('支持 prefix / suffix', () => {
    const wrapper = mount(NumberTicker, {
      props: { value: 1234, duration: 0, prefix: '$', suffix: '%' }
    })
    expect(wrapper.text()).toBe('$1,234%')
  })

  it('支持 decimalPlaces', () => {
    const wrapper = mount(NumberTicker, {
      props: { value: 1234.5, duration: 0, decimalPlaces: 2 }
    })
    expect(wrapper.text()).toBe('1,234.50')
  })

  it('formatFn 优先于 decimalPlaces 格式化', () => {
    const wrapper = mount(NumberTicker, {
      props: {
        value: 1234,
        duration: 0,
        formatFn: (n: number) => `#${n.toFixed(1)}`
      }
    })
    expect(wrapper.text()).toBe('#1234.0')
  })

  it('props.value 变更不抛错，且 duration=0 时立即更新', async () => {
    const wrapper = mount(NumberTicker, { props: { value: 100, duration: 0 } })
    await wrapper.setProps({ value: 5000 })
    expect(wrapper.text()).toBe('5,000')
  })

  it('starts at the first snapshot and animates subsequent increases and decreases', async () => {
    const frame = vi.fn<(callback: FrameRequestCallback) => number>().mockReturnValue(1)
    const media = window.matchMedia('(prefers-reduced-motion: reduce)')
    vi.stubGlobal('matchMedia', () => ({ ...media, matches: false }))
    vi.stubGlobal('requestAnimationFrame', frame)
    vi.stubGlobal('cancelAnimationFrame', vi.fn())
    const clock = vi.spyOn(performance, 'now').mockReturnValue(1000)
    const wrapper = mount(NumberTicker, { props: { value: 100, animateOnMount: false } })
    try {
      expect(wrapper.text()).toBe('100')
      expect(frame).not.toHaveBeenCalled()
      await wrapper.setProps({ value: 200 })
      const runFrame = async (at: number) => {
        frame.mock.lastCall![0](at)
        await nextTick()
      }
      await runFrame(1250)
      expect(Number(wrapper.text())).toBeGreaterThan(100)
      expect(Number(wrapper.text())).toBeLessThan(200)
      await runFrame(1500)
      expect(wrapper.text()).toBe('200')
      clock.mockReturnValue(2000)
      await wrapper.setProps({ value: 10 })
      await runFrame(2500)
      expect(wrapper.text()).toBe('10')
      frame.mockClear()
      await wrapper.setProps({ value: 10 })
      expect(frame).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
      clock.mockRestore()
      vi.unstubAllGlobals()
    }
  })

  it('默认 duration（带动画）下挂载与卸载不抛错', () => {
    const wrapper = mount(NumberTicker, { props: { value: 999 } })
    expect(() => wrapper.unmount()).not.toThrow()
  })
})
