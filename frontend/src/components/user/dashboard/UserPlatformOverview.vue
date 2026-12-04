<template>
  <section class="platform-overview" :aria-label="tr('title')" :aria-busy="loading && !data">
    <article class="panel live-panel">
      <div class="panel-head">
        <h2><span class="live-icon" aria-hidden="true">∿</span>{{ tr('title') }}</h2>
        <div class="tabs" :aria-label="tr('title')">
          <button v-for="key in tabs" :key="key" type="button" :aria-pressed="view === key" @click="view = key">{{ tr(key) }}</button>
        </div>
      </div>
      <template v-if="data">
        <div class="live-body">
          <div class="today">
            <h3>{{ tr('today') }}</h3>
            <div class="value-line">
              <strong class="total"><NumberTicker :value="data.today_tokens" :format-fn="integer" :animate-on-mount="false" /></strong>
              <small>Token</small>
            </div>
            <p class="comparison"><b :class="deltaClass(todayChange)">{{ changeText(todayChange) }}</b> {{ tr('yesterday') }}</p>
          </div>
          <div v-if="view === 'live'" class="rate">
            <h3>{{ tr('rate') }} <small>{{ tr('last24Hours') }}</small></h3>
            <strong v-if="lastHour" class="latest-hour">
              <NumberTicker :value="lastHour.requests" :format-fn="integer" :animate-on-mount="false" />
            </strong>
            <div class="rate-chart" role="group" :aria-label="rateTitle">
              <span class="axis" aria-hidden="true">0</span>
              <div class="hour-plot">
                <svg viewBox="0 0 240 48" preserveAspectRatio="none" aria-hidden="true">
                  <polygon :points="`0,48 ${points} 240,48`" fill="currentColor" opacity=".12" />
                  <polyline :points="points" fill="none" stroke="currentColor" stroke-width="2" vector-effect="non-scaling-stroke" />
                </svg>
                <div class="hour-hits" @mouseleave="selectedHour = null">
                  <button v-for="hour in data.hourly_requests" :key="hour.start" type="button"
                    :aria-label="hourDetail(hour)" @mouseenter="selectedHour = hour.start" @focus="selectedHour = hour.start"
                    @blur="selectedHour = null" @click="selectedHour = hour.start" />
                </div>
                <span v-if="hoveredHour" class="hour-tooltip">{{ hourDetail(hoveredHour) }}</span>
              </div>
            </div>
            <div class="hour-ticks" aria-hidden="true"><span v-for="hour in tickHours" :key="hour.start">{{ hourLabel(hour.start) }}</span></div>
          </div>
          <div v-else class="models">
            <h3>{{ tr('models') }} <small>({{ tr('share') }})</small></h3>
            <ol v-if="data.models.length">
              <li v-for="model in data.models" :key="model.family" :title="`${familyName(model.family)} · ${number(model.requests)}`">
                <b>{{ familyName(model.family) }}</b><span class="track"><i :style="{ width: percent(model.requests, data.month_requests) }" /></span><span>{{ percent(model.requests, data.month_requests) }}</span><small>{{ compact(model.requests) }}</small>
              </li>
            </ol>
            <p v-else>{{ tr('empty') }}</p>
          </div>
        </div>
        <div class="month-stats"><div v-for="item in metrics" :key="item.label"><Icon :name="item.icon" size="md" /><span><b :title="item.value === '—' ? tr('unavailable') : undefined">{{ item.value }}</b><small>{{ tr(item.label) }}</small></span></div></div>
      </template>
      <div v-else class="state" :role="error ? 'alert' : 'status'">{{ error ? tr('failed') : t('common.loading') }} <button v-if="error" type="button" @click="refresh">{{ t('errors.tryAgain') }}</button></div>
    </article>
    <article class="panel weekly-panel">
      <div class="panel-head"><h2><Icon name="chart" size="md" />{{ tr('weekly') }}</h2><small v-if="data?.days.length">{{ dateLabel(data.days[0].date) }} – {{ dateLabel(data.days[data.days.length - 1].date) }}</small></div>
      <template v-if="data">
        <div class="week-summary"><span class="value-line" :title="number(weekTotal)"><strong class="total">{{ scaled(weekTotal) }}</strong> <small>{{ weekUnit.label }}</small></span><span class="comparison">{{ tr('prior') }} <b :class="deltaClass(weekChange)">{{ changeText(weekChange) }}</b></span></div>
        <figure><figcaption>{{ tr('daily', { unit: weekUnit.label }) }}</figcaption>
          <ol class="bars"><li v-for="day in data.days" :key="day.date" :title="`${day.date} · ${number(day.tokens)} Token`"><div class="column"><b>{{ scaled(day.tokens) }}</b><i :style="{ height: `${day.tokens / barMax * 66}px` }" /></div><time :datetime="day.date">{{ dateLabel(day.date) }}</time></li></ol>
        </figure>
      </template>
      <div v-else class="state">{{ error ? '—' : t('common.loading') }}</div>
    </article>
    <p v-if="error && data" class="refresh-error" role="status">{{ tr('failed') }} · {{ tr('asOf', { time: snapshotTime }) }} <button type="button" @click="refresh">{{ t('errors.tryAgain') }}</button></p>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useDocumentVisibility, useIntervalFn } from '@vueuse/core'
import Icon from '@/components/icons/Icon.vue'
import NumberTicker from '@/components/inspira/NumberTicker.vue'
import { usageAPI, type PlatformDashboard } from '@/api/usage'

const { locale, t } = useI18n()
const tr = (key: string, params: Record<string, string> = {}) => t(`dashboard.platformOverview.${key}`, params)
const tabs = ['live', 'models'] as const
const view = ref<typeof tabs[number]>('live')
const displayMultiplier = 5
const snapshot = ref<PlatformDashboard | null>(null)
const data = computed<PlatformDashboard | null>(() => {
  const raw = snapshot.value
  if (!raw) return null
  return {
    as_of: raw.as_of,
    today_tokens: raw.today_tokens * displayMultiplier,
    yesterday_to_now_tokens: raw.yesterday_to_now_tokens * displayMultiplier,
    month_tokens: raw.month_tokens * displayMultiplier,
    month_requests: raw.month_requests * displayMultiplier,
    active_users: raw.active_users * displayMultiplier,
    mean_first_token_ms: raw.mean_first_token_ms,
    previous_week_tokens: raw.previous_week_tokens * displayMultiplier,
    hourly_requests: raw.hourly_requests.map(hour => ({ ...hour, requests: hour.requests * displayMultiplier })),
    models: raw.models.map(model => ({ ...model, requests: model.requests * displayMultiplier })),
    days: raw.days.map(day => ({ ...day, tokens: day.tokens * displayMultiplier })),
  }
})
const loading = ref(false)
const error = ref(false)
const controller = new AbortController()
async function refresh() {
  if (loading.value) return
  loading.value = true
  try {
    snapshot.value = await usageAPI.getPlatformDashboard(controller.signal)
    error.value = false
  } catch (cause) {
    if (!controller.signal.aborted) {
      error.value = true
      console.error('Failed to load platform dashboard', cause)
    }
  } finally { loading.value = false }
}
const visibility = useDocumentVisibility()
useIntervalFn(() => { if (visibility.value === 'visible') void refresh() }, 30000)
onMounted(refresh)
onBeforeUnmount(() => controller.abort())
defineExpose({ refresh })

const formatter = computed(() => new Intl.NumberFormat(locale.value, { maximumFractionDigits: 2 }))
const shortFormatter = computed(() => new Intl.NumberFormat(locale.value, { notation: 'compact', maximumFractionDigits: 1 }))
const number = (n: number) => formatter.value.format(n)
const integer = (n: number) => number(Math.round(n))
const compact = (n: number) => shortFormatter.value.format(n)
const percent = (part: number, total: number) => `${number(total ? part / total * 100 : 0)}%`
const dateLabel = (iso: string) => iso.slice(5).replace('-', '/')
const change = (now: number, prior: number) => prior > 0 ? (now - prior) / prior * 100 : null
const deltaClass = (v: number | null) => v === null || v === 0 ? '' : v > 0 ? 'up' : 'down'
const changeText = (v: number | null) => v === null ? tr('noBase') : `${v > 0 ? '+' : ''}${number(v)}%`
const todayChange = computed(() => data.value && change(data.value.today_tokens, data.value.yesterday_to_now_tokens))
const weekTotal = computed(() => data.value?.days.reduce((sum, d) => sum + d.tokens, 0) ?? 0)
const weekChange = computed(() => data.value && change(weekTotal.value, data.value.previous_week_tokens))
const barMax = computed(() => Math.max(1, ...(data.value?.days.map(d => d.tokens) ?? [])))
const weekUnit = computed(() => {
  const zh = locale.value.startsWith('zh')
  const large = zh ? 1e8 : 1e9
  const small = zh ? 1e4 : 1e6
  if (weekTotal.value >= large) return { divisor: large, label: tr('billions') }
  if (weekTotal.value >= small) return { divisor: small, label: tr('millions') }
  return { divisor: 1, label: 'Token' }
})
const scaled = (v: number) => number(v / weekUnit.value.divisor)
const hours = computed(() => data.value?.hourly_requests ?? [])
const lastHour = computed(() => hours.value[hours.value.length - 1])
const tickHours = computed(() => hours.value.filter((_, i) => i === 0 || i === 12 || i === hours.value.length - 1))
const hourMax = computed(() => Math.max(1, ...hours.value.map(hour => hour.requests)))
// The API includes the reporting timezone offset on every bucket, including across DST.
const hourLabel = (start: string) => start.slice(11, 16)
const hourDetail = (hour: PlatformDashboard['hourly_requests'][number]) =>
  `${hour.start.slice(5, 10)} ${hourLabel(hour.start)} · ${tr('hourCount', { count: number(hour.requests) })}`
const selectedHour = ref<string | null>(null)
const hoveredHour = computed(() => selectedHour.value && hours.value.find(hour => hour.start === selectedHour.value))
const snapshotTime = computed(() => data.value ? new Date(data.value.as_of).toLocaleTimeString(locale.value) : '')
const rateTitle = computed(() => `${tr('rateHint')} · ${tr('asOf', { time: snapshotTime.value })}`)
const points = computed(() => {
  return hours.value.map((hour, i, series) =>
    `${i * 240 / Math.max(1, series.length - 1)},${47 - hour.requests / hourMax.value * 45}`
  ).join(' ')
})
const families: Record<string,string> = { openai: 'GPT / Codex', claude: 'Claude', gemini: 'Gemini', kimi_glm: 'Kimi / GLM' }
const familyName = (key: string) => families[key] ?? tr('other')
const metrics = computed(() => {
  const s = data.value
  if (!s) return []
  return [
    { icon: 'database', label: 'monthTokens', value: compact(s.month_tokens) },
    { icon: 'bolt', label: 'monthRequests', value: compact(s.month_requests) },
    { icon: 'users', label: 'active', value: number(s.active_users) },
    { icon: 'clock', label: 'latency', value: s.mean_first_token_ms === null ? '—' : `${number(s.mean_first_token_ms / 1000)}s` },
  ] as const
})
</script>

<style scoped>
.platform-overview {
  position: relative;
  z-index: 5;
  display: grid;
  grid-template-columns: minmax(0, 1.83fr) minmax(0, 1fr);
  align-items: stretch;
  gap: 12px;
  margin: 0 var(--dashboard-content-gutter) 12px;
  color: rgb(var(--color-content-primary));
  container-type: inline-size;
}
.panel {
  min-width: 0;
  border-radius: 22px;
  padding: clamp(16px, 1.45vw, 26px);
  border: 1px solid rgb(var(--color-line-subtle));
  background: linear-gradient(115deg, rgb(var(--color-surface-panel)), rgb(var(--color-surface-panel) / .95));
  box-shadow: 0 4px 14px #8145be12;
}
.live-panel { border-color: #c692ff70; }
.weekly-panel { border-color: #8bd7ee80; display: flex; flex-direction: column; }
.panel-head,.panel-head h2,.value-line,.week-summary,.tabs { display: flex; align-items: center; gap: .45rem; }
.panel-head,.week-summary { justify-content: space-between; flex-wrap: wrap; }
h2 { font-size: clamp(1rem,1.45vw,1.5rem); line-height: 1.15; font-weight: 800; }
h3 { font-size: .92rem; font-weight: 680; }
small,figcaption,.comparison,.axis,.models p { font-size: .74rem; color: rgb(var(--color-content-secondary)); }
.live-icon,.weekly-panel h2 svg,.month-stats svg { padding: 4px; width: 26px; height: 26px; border-radius: 9px; color: #8056c6; background: #eee6ff; }
.live-icon { color: white; background: linear-gradient(120deg,#8058ff,#af37ee); border-radius: 50%; display: grid; place-items: center; font: 700 22px/18px Arial,sans-serif; }
.tabs { gap: 0; padding: 2px; border-radius: 99px; background: rgb(var(--color-line-subtle) / .55); }
.tabs button { border-radius: inherit; padding: .27rem .8rem; font-size: .81rem; font-weight: 650; }
.tabs button[aria-pressed=true] { background: #eadefb; color: #5c348b; }
.live-body { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); align-items: center; min-height: 139px; gap: 16px; }
.value-line { flex-wrap: wrap; align-items: baseline; }
.total,.rate strong,.month-stats b { font-weight: 800; letter-spacing: -.04em; font-variant-numeric: tabular-nums; }
.today .total { font-size: clamp(1.2rem,2.25cqw,2.55rem); overflow-wrap:anywhere; }
.week-summary { margin: 15px 0 8px; align-items: baseline; }
.weekly-panel .total { font-size: clamp(1.4rem,2.1cqw,2.4rem); }
.comparison b { margin-inline-end: 3px; }
.comparison .up { color: #168557; }
.comparison .down { color: #be4862; }
:global(.dark) .up { color: #68dba9; }
:global(.dark) .down { color: #ffa2b3; }
.rate,.models { border-left: 1px solid rgb(var(--color-line-subtle)); padding-left: 16px; }
.rate strong { font-size: 1.4rem; line-height: 1; }
.rate-chart { display: flex; gap: 5px; color: #e534c6; }
.axis { align-self: flex-end; font-size: .62rem; }
.latest-hour { display: block; }
.hour-plot { position:relative; min-width:0; flex:1; }
.hour-hits { position:absolute; inset:0; display:flex; }
.hour-hits button { flex:1; min-width:0; padding:0; }
.hour-hits button:hover,.hour-hits button:focus-visible { background:#dd4fb32b; }
.hour-tooltip { position:absolute; z-index:1; top:-1.25rem; right:0; background:rgb(var(--color-surface-panel)); color:rgb(var(--color-content-primary)); border:1px solid rgb(var(--color-line-subtle)); border-radius:4px; padding:1px 4px; font-size:.65rem; pointer-events:none; }
.hour-ticks { display:flex; justify-content:space-between; padding-left:1.25rem; font-size:.62rem; color:rgb(var(--color-content-secondary)); }
.rate-chart svg { display:block; width:100%; height: 45px; border-bottom: 1px solid rgb(var(--color-line-subtle)); }
.models ol { list-style: none; margin: .3rem 0 0; padding: 0; }
.models li { display: grid; grid-template-columns: minmax(68px,1fr) minmax(20px,1fr) 43px 36px; align-items: center; gap: 4px; font-size: .7rem; }
.models li small,.models li>span:last-of-type { text-align: right; font-size: inherit; }
.track { height: 6px; border-radius: 6px; background: rgb(var(--color-line-subtle)); }
.track i { display: block; height: 100%; border-radius: inherit; background: linear-gradient(90deg,#db9bff,#d758e7); }
.month-stats { display: grid; grid-template-columns: repeat(4,minmax(0,1fr)); gap: 5px; }
.month-stats>div { display: flex; align-items: center; gap: 6px; min-width: 0; }
.month-stats>div+div { border-left: 1px solid rgb(var(--color-line-subtle)); padding-left: 8px; }
.month-stats b,.month-stats small { display: block; }
.month-stats b { font-size: 1.1rem; }
.month-stats small { font-size: .65rem; }
.month-stats>div:nth-child(even) svg { background: #ffefdf; color: #e8832c; }
.month-stats>div:nth-child(3) svg { background: #eaf1ff; color: #4681d8; }
figure { margin-top: auto; }
.bars { display: grid; grid-template-columns: repeat(7,minmax(0,1fr)); gap: 2px; padding: 0; list-style: none; }
.bars li { min-width: 0; text-align: center; }
.column { height: 90px; display: flex; flex-direction: column; justify-content: flex-end; align-items: center; border-bottom: 1px solid rgb(var(--color-line-subtle)); }
.column b,.bars time { font-size: .64rem; font-variant-numeric: tabular-nums; }
.column i { width: min(58%,28px); border-radius: 5px 5px 0 0; background: linear-gradient(#aa8bda,#d9caef); }
.state { display: grid; align-content:center; justify-items:center; min-height:145px; gap:8px; color: rgb(var(--color-content-secondary)); }
.state button,.refresh-error button { text-decoration: underline; }
.refresh-error { grid-column: 1/-1; color:rgb(var(--color-content-secondary)); font-size:.8rem; }
@container (max-width: 910px) {
  .month-stats svg { display:none; }
  .live-body { column-gap:8px; }
  .rate,.models { padding-left:8px; }
}
@media (max-width: 1100px) {
  .platform-overview { grid-template-columns: minmax(0,1fr); }
  .live-body { min-height: 120px; }
}
@container (max-width: 480px) {
  .live-body { grid-template-columns: 1fr; gap: 12px; margin: 14px 0; }
  .rate,.models { border-left: 0; padding-left: 0; }
  .month-stats { grid-template-columns: 1fr 1fr; gap: 8px; }
  .month-stats>div+div { border-left:0; padding-left:0; }
  .month-stats svg { display: block; }
}
</style>
