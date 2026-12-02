import { describe, expect, it } from 'vitest'
import { PRERENDER_ROUTES, renderSeoRouteHtml } from '../prerender'
import { seoPages } from '../publicPages'

describe('SEO Vue SSR prerender', () => {
  it('keeps PRERENDER_ROUTES aligned with seoPages', () => {
    const expectedRoutes = Object.entries(seoPages)
      .filter(([, page]) => page.prerender)
      .map(([path]) => path)

    expect([...PRERENDER_ROUTES]).toEqual(expectedRoutes)
  })

  it.each([
    ['/', 'Codex 与模型 API 接入，像光一样自然。'],
    ['/model-market', '模型与价格，'],
    ['/services', '复杂能力，保持简单。'],
    ['/service-status', '状态与用量，都有迹可循。'],
    ['/faq', '接入前，先了解这些。'],
  ])('renders real Vue landing markup for %s', async (routePath, expectedText) => {
    const html = await renderSeoRouteHtml(routePath)

    expect(html).toBeTruthy()
    expect(html).toContain('landing-shell')
    expect(html).toContain(expectedText)
    expect(html).not.toContain('seo-fallback')
    expect(html).toContain('href="/login"')
    expect(html).toContain('href="/register"')
  })

  it('returns null for non-prerendered routes', async () => {
    expect(await renderSeoRouteHtml('/login')).toBeNull()
    expect(await renderSeoRouteHtml('/register')).toBeNull()
    expect(await renderSeoRouteHtml('/unknown')).toBeNull()
  })
})
