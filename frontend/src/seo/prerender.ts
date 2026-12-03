import { createSSRApp, defineComponent, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView, type RouteRecordRaw } from 'vue-router'
import { createI18n } from 'vue-i18n'
import zhMessages from '@/i18n/locales/zh'
import { useAppStore } from '@/stores/app'
import HomeView from '@/views/HomeView.vue'
import ModelMarketView from '@/views/landing/ModelMarketView.vue'
import ServicesView from '@/views/landing/ServicesView.vue'
import ServiceStatusView from '@/views/landing/ServiceStatusView.vue'
import FaqView from '@/views/landing/FaqView.vue'
import { SEO_BRAND_NAME } from './publicPages'

const EmptyStub = defineComponent({ render: () => null })

export const PRERENDER_ROUTES = ['/', '/model-market', '/services', '/service-status', '/faq'] as const

const prerenderRouteSet = new Set<string>(PRERENDER_ROUTES)

const ssrRoutes: RouteRecordRaw[] = [
  { path: '/', name: 'Home', component: HomeView },
  { path: '/home', redirect: '/' },
  { path: '/model-market', name: 'ModelMarket', component: ModelMarketView },
  { path: '/services', name: 'LandingServices', component: ServicesView },
  { path: '/service-status', name: 'LandingServiceStatus', component: ServiceStatusView },
  { path: '/faq', name: 'LandingFaq', component: FaqView },
  { path: '/login', name: 'Login', component: EmptyStub },
  { path: '/register', name: 'Register', component: EmptyStub },
  { path: '/forgot-password', name: 'ForgotPassword', component: EmptyStub },
  { path: '/reset-password', name: 'ResetPassword', component: EmptyStub },
  { path: '/model-plaza', name: 'ModelPlaza', component: EmptyStub },
  { path: '/:pathMatch(.*)*', name: 'NotFound', component: EmptyStub },
]

const RootShell = defineComponent({
  name: 'SeoPrerenderRoot',
  setup() {
    return () => h(RouterView)
  },
})

/**
 * 构建期使用 Vue SSR 渲染公开 SEO 路由的真实组件 HTML。
 * 仅用于 PRERENDER_ROUTES 中的公开落地页；其余路由（如登录页）返回 null。
 */
export async function renderSeoRouteHtml(routePath: string): Promise<string | null> {
  if (!prerenderRouteSet.has(routePath)) {
    return null
  }

  const app = createSSRApp(RootShell)
  const pinia = createPinia()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: ssrRoutes,
  })
  const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    fallbackLocale: 'zh',
    messages: { zh: zhMessages },
    warnHtmlMessage: false,
  })

  app.use(pinia)
  app.use(router)
  app.use(i18n)

  const appStore = useAppStore(pinia)
  appStore.siteName = SEO_BRAND_NAME

  await router.push(routePath)
  await router.isReady()

  return renderToString(app)
}
