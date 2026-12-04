import { mount, type DOMWrapper } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import UserDashboardCharts from '../UserDashboardCharts.vue'
import UserDashboardHero from '../UserDashboardHero.vue'
import UserDashboardQuickActions from '../UserDashboardQuickActions.vue'
import '@/styles/user-dashboard.css'

const mocks = vi.hoisted(() => ({
  refreshBatchImageAccess: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ locale: { value: 'en-US' }, t: (key: string) => key }),
}))

vi.mock('@/utils/featureFlags', () => ({
  FeatureFlags: { modelPlaza: { key: 'model_plaza_enabled' } },
  isFeatureFlagEnabled: () => false,
}))

vi.mock('@/composables/useBatchImageAccess', () => ({
  useBatchImageAccess: () => ({
    canUseBatchImage: { value: false },
    refreshBatchImageAccess: mocks.refreshBatchImageAccess,
  }),
}))

const RouterLinkStub = defineComponent({
  name: 'RouterLinkStub',
  props: ['to'],
  template: '<a><slot /></a>',
})

const HeroDecorationsHarness = defineComponent({
  components: { UserDashboardHero },
  template: `
    <div class="user-dashboard">
      <UserDashboardHero display-name="demo" />
    </div>
  `,
})

function expectDecorativeImage(
  image: DOMWrapper<HTMLImageElement>,
  expectedSource: string,
  stylingHook: string,
) {
  expect(image.attributes('src')).toBe(expectedSource)
  expect(image.attributes('alt')).toBe('')
  expect(image.attributes('aria-hidden')).toBe('true')
  expect(image.attributes('draggable')).toBe('false')
  expect(Number(image.attributes('width'))).toBeGreaterThan(0)
  expect(Number(image.attributes('height'))).toBeGreaterThan(0)
  expect(image.element.matches(stylingHook) || image.element.closest(stylingHook)).toBeTruthy()
}

describe('dashboard decorative assets', () => {
  it('keeps decorative images out of the accessibility and pointer trees', () => {
    const heroWrapper = mount(HeroDecorationsHarness, { attachTo: document.body })
    const banner = heroWrapper.get<HTMLImageElement>('.user-dashboard__hero-art')

    const chartsWrapper = mount(UserDashboardCharts, {
      attachTo: document.body,
      props: {
        loading: false,
        startDate: '2026-06-13',
        endDate: '2026-06-19',
        granularity: 'day',
        trend: [],
        models: [],
      },
      global: {
        stubs: {
          DateRangePicker: true,
          Icon: true,
          LoadingSpinner: true,
          Select: true,
          TokenUsageTrend: true,
        },
      },
    })
    const badge = chartsWrapper.get<HTMLImageElement>('.user-dashboard-charts__badge')

    const quickWrapper = mount(UserDashboardQuickActions, {
      attachTo: document.body,
      global: {
        stubs: {
          RouterLink: RouterLinkStub,
          Icon: true,
        },
      },
    })
    const bunny = quickWrapper.get<HTMLImageElement>('[data-testid="dashboard-quick-actions-bunny"] img')

    expectDecorativeImage(banner, '/assets/dashboard/platform-hero.webp', '.user-dashboard__hero-art')
    expectDecorativeImage(badge, '/assets/dashboard/badge-good-job.webp', '.user-dashboard-charts__badge')
    expectDecorativeImage(bunny, '/assets/dashboard/mascot-game-bunny.webp', '.quick-actions-panel__mascot')

    heroWrapper.unmount()
    chartsWrapper.unmount()
    quickWrapper.unmount()
  })
})
