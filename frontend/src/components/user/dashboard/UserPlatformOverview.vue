<template>
  <section class="platform-overview" :aria-label="tr('title')">
    <article class="panel live-panel">
      <div class="panel-head">
        <h2><span class="live-icon" aria-hidden="true">∿</span>{{ tr('title') }}</h2>
        <div class="tabs" :aria-label="tr('title')">
          <button v-for="key in tabs" :key="key" type="button" :aria-pressed="view === key" @click="view = key">{{ tr(key) }}</button>
        </div>
      </div>
      <div class="live-body">
          <div v-if="live" class="today">
            <h3>{{ tr('today') }}</h3>
            <div class="value-line">
              <strong class="total"><NumberTicker :reserve-width="false" :value="live.today_tokens" :format-fn="integer" :animate-on-mount="false" /></strong>
              <small>Token</small>
            </div>
            <p class="comparison"><b :class="deltaClass(todayChange)">{{ changeText(todayChange) }}</b> {{ tr('yesterday') }}</p>
          </div>
          <div v-else-if="!failed.live" class="section-skeleton" :aria-label="t('common.loading')" aria-busy="true">
            <Skeleton width="45%" height="14px" /><Skeleton width="84%" height="32px" /><Skeleton width="54%" height="12px" />
          </div>
          <div v-else class="load-error" role="alert">{{ tr('failed') }} <button @click="loadSection('live')">{{ t('errors.tryAgain') }}</button></div>
          <div v-if="view === 'live' && live" class="rate">
            <h3>{{ tr('rate') }}</h3>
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
                  <button v-for="hour in live.hourly_requests" :key="hour.start" type="button"
                    :aria-label="hourDetail(hour)" @mouseenter="selectedHour = hour.start" @focus="selectedHour = hour.start"
                    @blur="selectedHour = null" @click="selectedHour = hour.start" />
                </div>
                <span v-if="hoveredHour" class="hour-tooltip">{{ hourDetail(hoveredHour) }}</span>
              </div>
            </div>
            <div class="hour-ticks" aria-hidden="true"><span v-for="hour in tickHours" :key="hour.start">{{ hourLabel(hour.start) }}</span></div>
          </div>
          <div v-else-if="view === 'models' && history" class="models">
            <h3>{{ tr('models') }} <small>({{ tr('share') }})</small></h3>
            <ol v-if="history.models.length">
              <li v-for="(item, index) in history.models" :key="item.model" :title="`${item.model} · ${tr('hourCount', { count: number(item.requests) })}`">
                <span class="rank-index" aria-hidden="true">{{ index + 1 }}</span>
                <b class="model-name">{{ item.model }}</b>
                <span class="track" aria-hidden="true"><i :style="{ width: percent(item.requests, history.models[0].requests) }" /></span>
                <span class="share">{{ percent(item.requests, history.month_requests) }}</span>
                <span class="request-count">{{ tr('hourCount', { count: compact(item.requests) }) }}</span>
              </li>
            </ol>
            <p v-else>{{ tr('empty') }}</p>
          </div>
          <div v-else-if="!failed[view === 'live' ? 'live' : 'history']" class="section-skeleton" :aria-label="t('common.loading')" aria-busy="true">
            <Skeleton width="42%" height="14px" /><Skeleton height="48px" />
          </div>
        </div>
        <div v-if="history" class="month-stats"><div v-for="item in metrics" :key="item.label"><Icon :name="item.icon" size="md" /><span><b :title="item.value === '—' ? tr('unavailable') : undefined">{{ item.value }}</b><small>{{ tr(item.label) }}</small></span></div></div>
        <div v-else-if="!failed.history" class="month-stats" aria-hidden="true"><Skeleton v-for="n in 4" :key="n" width="85%" height="34px" /></div>
    </article>
    <article class="panel weekly-panel">
      <div class="panel-head"><h2><Icon name="chart" size="md" />{{ tr('weekly') }}</h2><small v-if="history?.days.length">{{ dateLabel(history.days[0].date) }} – {{ dateLabel(history.days[history.days.length - 1].date) }}</small></div>
      <template v-if="history">
        <div class="week-summary"><span class="value-line" :title="number(weekTotal)"><strong class="total">{{ scaled(weekTotal) }}</strong> <small>{{ weekUnit.label }}</small></span><span class="comparison">{{ tr('prior') }} <b :class="deltaClass(weekChange)">{{ changeText(weekChange) }}</b></span></div>
        <figure><figcaption>{{ tr('daily', { unit: weekUnit.label }) }}</figcaption>
          <ol class="bars"><li v-for="day in history.days" :key="day.date" :title="`${day.date} · ${number(day.tokens)} Token`"><div class="column"><b>{{ scaled(day.tokens) }}</b><i :style="{ height: `${day.tokens / barMax * 66}px` }" /></div><time :datetime="day.date">{{ dateLabel(day.date) }}</time></li></ol>
        </figure>
      </template>
      <div v-else-if="!failed.history" class="weekly-skeleton section-skeleton" :aria-label="t('common.loading')" aria-busy="true">
        <Skeleton width="46%" height="28px" /><div class="placeholder-bars" aria-hidden="true"><Skeleton v-for="(h, i) in [42, 56, 48, 63, 75, 52, 68]" :key="i" width="8%" :height="h" /></div>
      </div>
      <div v-else class="load-error" role="alert">{{ tr('failed') }} <button @click="loadSection('history')">{{ t('errors.tryAgain') }}</button></div>
    </article>
    <p v-if="(failed.live && live) || (failed.history && history)" class="refresh-error" role="status">{{ tr('failed') }} <button type="button" @click="refresh">{{ t('errors.tryAgain') }}</button></p>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useDocumentVisibility, useIntervalFn } from '@vueuse/core'
import Skeleton from '@/components/common/Skeleton.vue'
import Icon from '@/components/icons/Icon.vue'
import NumberTicker from '@/components/inspira/NumberTicker.vue'
import { usageAPI, type PlatformHistory, type PlatformLive } from '@/api/usage'

const { locale, t } = useI18n()
const tr = (key: string, params: Record<string, string> = {}) => t(`dashboard.platformOverview.${key}`, params)
const tabs = ['live', 'models'] as const
const view = ref<typeof tabs[number]>('live')
const displayMultiplier = 5
const live = ref<PlatformLive | null>(null)
const history = ref<PlatformHistory | null>(null)
const loading = { live: false, history: false }
const failed = reactive({ live: false, history: false })
const controller = new AbortController()
let historyLoadedAt = 0

// Keep existing rows reactive. Vue only notifies subscribers when an assigned
// primitive actually changes; an identical poll never replaces the row list.
function patchRows<T extends object>(target: T[], next: T[]) {
  next.forEach((row, i) => {
    if (target[i]) Object.assign(target[i], row)
    else target.push(row)
  })
  if (target.length > next.length) target.splice(next.length)
}

function updateLive(raw: PlatformLive) {
  const totals = {
    as_of: raw.as_of,
    today_tokens: raw.today_tokens * displayMultiplier,
    yesterday_to_now_tokens: raw.yesterday_to_now_tokens * displayMultiplier,
  }
  const hourly = raw.hourly_requests.map(hour => ({ ...hour, requests: hour.requests * displayMultiplier }))
  if (!live.value) live.value = { ...totals, hourly_requests: hourly }
  else {
    Object.assign(live.value, totals)
    patchRows(live.value.hourly_requests, hourly)
  }
}

function updateHistory(raw: PlatformHistory) {
  const totals = {
    month_tokens: raw.month_tokens * displayMultiplier,
    month_requests: raw.month_requests * displayMultiplier,
    active_users: raw.active_users * displayMultiplier,
    mean_first_token_ms: raw.mean_first_token_ms,
    previous_week_tokens: raw.previous_week_tokens * displayMultiplier,
  }
  const models = raw.models.map(model => ({ ...model, requests: model.requests * displayMultiplier }))
  const days = raw.days.map(day => ({ ...day, tokens: day.tokens * displayMultiplier }))
  if (!history.value) history.value = { ...totals, models, days }
  else {
    Object.assign(history.value, totals)
    patchRows(history.value.models, models)
    patchRows(history.value.days, days)
  }
  historyLoadedAt = Date.now()
}

async function loadSection(section: 'live' | 'history') {
  if (loading[section] || controller.signal.aborted) return
  loading[section] = true
  try {
    if (section === 'live') {
      const result = await usageAPI.getPlatformLive(controller.signal)
      if (controller.signal.aborted) return
      updateLive(result)
    } else {
      const result = await usageAPI.getPlatformHistory(controller.signal)
      if (controller.signal.aborted) return
      updateHistory(result)
    }
    failed[section] = false
  } catch (cause) {
    if (!controller.signal.aborted) {
      failed[section] = true
      console.error(`Failed to load platform ${section}`, cause)
    }
  } finally { loading[section] = false }
}

const refresh = () => Promise.all([loadSection('live'), loadSection('history')])
const visibility = useDocumentVisibility()
async function poll() {
  if (visibility.value !== 'visible') return
  await loadSection('live')
  // A reporting-day rollover invalidates completed-day stats even within an hour.
  const lastDay = history.value?.days[6]?.date
  const reportingDay = live.value?.as_of.slice(0, 10)
  const nextDay = lastDay && new Date(Date.parse(lastDay) + 86400000).toISOString().slice(0, 10)
  if (!history.value || Date.now() - historyLoadedAt >= 3600000 || (nextDay && reportingDay && nextDay < reportingDay)) {
    await loadSection('history')
  }
}
useIntervalFn(poll, 30000)
watch(visibility, value => { if (value === 'visible') void poll() })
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
const todayChange = computed(() => live.value && change(live.value.today_tokens, live.value.yesterday_to_now_tokens))
const weekTotal = computed(() => history.value?.days.reduce((sum, d) => sum + d.tokens, 0) ?? 0)
const weekChange = computed(() => history.value && change(weekTotal.value, history.value.previous_week_tokens))
const barMax = computed(() => Math.max(1, ...(history.value?.days.map(d => d.tokens) ?? [])))
const weekUnit = computed(() => {
  const zh = locale.value.startsWith('zh')
  const large = zh ? 1e8 : 1e9
  const small = zh ? 1e4 : 1e6
  if (weekTotal.value >= large) return { divisor: large, label: tr('billions') }
  if (weekTotal.value >= small) return { divisor: small, label: tr('millions') }
  return { divisor: 1, label: 'Token' }
})
const scaled = (v: number) => number(v / weekUnit.value.divisor)
const hours = computed(() => live.value?.hourly_requests ?? [])
const lastHour = computed(() => hours.value[hours.value.length - 1])
const tickHours = computed(() => hours.value.filter((_, i) => i === 0 || i === 12 || i === hours.value.length - 1))
const hourMax = computed(() => Math.max(1, ...hours.value.map(hour => hour.requests)))
// The API includes the reporting timezone offset on every bucket, including across DST.
const hourLabel = (start: string) => start.slice(11, 16)
const hourDetail = (hour: PlatformLive['hourly_requests'][number]) =>
  `${hour.start.slice(5, 10)} ${hourLabel(hour.start)} · ${tr('hourCount', { count: number(hour.requests) })}`
const selectedHour = ref<string | null>(null)
const hoveredHour = computed(() => selectedHour.value && hours.value.find(hour => hour.start === selectedHour.value))
const snapshotTime = computed(() => live.value ? new Date(live.value.as_of).toLocaleTimeString(locale.value) : '')
const rateTitle = computed(() => `${tr('rateHint')} · ${tr('asOf', { time: snapshotTime.value })}`)
const points = computed(() => {
  return hours.value.map((hour, i, series) =>
    `${i * 240 / Math.max(1, series.length - 1)},${47 - hour.requests / hourMax.value * 45}`
  ).join(' ')
})
const metrics = computed(() => {
  const s = history.value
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
.live-body { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); align-items: center; min-height: 139px; gap: 16px; margin-block: 10px 12px; }
.value-line { flex-wrap: wrap; align-items: baseline; }
.total,.rate strong,.month-stats b { font-weight: 800; letter-spacing: -.04em; font-variant-numeric: tabular-nums; }
.today { min-width:0; container-type:inline-size; }
.today .value-line { gap: .45rem; margin: .35rem 0 .2rem; }
.today .total { font-size: clamp(1.55rem,10.5cqw,2.75rem); line-height: 1.12; letter-spacing: -.055em; }
.today .value-line small,.week-summary .value-line small { font-size: 1.06rem; font-weight: 700; line-height: 1; }
.today h3,.models h3,.rate h3 { font-size: clamp(1rem,1.25cqw,1.125rem); }
.today .comparison,.week-summary .comparison,.models h3 small { font-size: .875rem; font-weight: 600; }
.live-body:has(.models) { grid-template-columns: minmax(0,.88fr) minmax(0,1.12fr); }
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
.models { min-width:0; container: model-list / inline-size; }
.models ol {
  display: grid;
  grid-template-columns: 1.45rem minmax(0,1.15fr) minmax(20px,.8fr) max-content max-content;
  gap: .32rem .45rem;
  margin: .5rem 0 0;
  padding: 0;
  list-style: none;
}
.models li {
  --rank-color: #e719ac;
  --rank-start: #ff8adb;
  --rank-end: #fc139e;
  display: grid;
  grid-column: 1 / -1;
  grid-template-columns: subgrid;
  align-items: center;
  font-size: .875rem;
  line-height: 1.4;
}
.models li:nth-child(2) { --rank-color: #f47c1a; --rank-start: #ffb0e5; --rank-end: #ec55c5; }
.models li:nth-child(3) { --rank-color: #089fae; --rank-start: #e8b7ff; --rank-end: #b67af5; }
.models li:nth-child(4) { --rank-color: #9263d6; --rank-start: #d6c7ff; --rank-end: #a38be7; }
.rank-index { display: grid; place-items: center; width: 1.3rem; height: 1.3rem; border-radius: 50%; color: #fff; background: var(--rank-color); font-weight: 750; font-size: .78rem; }
.model-name { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; font-weight:740; }
.share,.request-count { text-align:right; white-space:nowrap; font-variant-numeric:tabular-nums; font-size:.82rem; font-weight:600; color:rgb(var(--color-content-secondary)); }
.track { display: block; }
.track i { display: block; height: .56rem; min-width: 2px; border-radius: 1rem; background: linear-gradient(90deg,var(--rank-start),var(--rank-end)); }
@container model-list (max-width: 320px) {
  .models ol { grid-template-columns:1.3rem minmax(0,1fr) max-content; gap:.14rem .4rem; }
  .models li { grid-template-areas:'rank name pct' '. bar count'; }
  .rank-index { grid-area:rank; }
  .model-name { grid-area:name; }
  .share { grid-area:pct; }
  .track { grid-area:bar; }
  .request-count { grid-area:count; font-size:.76rem; }
}
.month-stats { display: grid; grid-template-columns: repeat(4,minmax(0,1fr)); gap: 5px; }
.month-stats>div { display: flex; align-items: center; gap: 6px; min-width: 0; }
.month-stats>div+div { border-left: 1px solid rgb(var(--color-line-subtle)); padding-left: 8px; }
.month-stats b,.month-stats small { display: block; }
.month-stats b { font-size: clamp(1.18rem,1.8cqw,1.65rem); line-height: 1.2; }
.month-stats small { margin-top: .14rem; font-size: clamp(.78rem,1.03cqw,.92rem); font-weight: 600; line-height: 1.35; }
.month-stats>div:nth-child(even) svg { background: #ffefdf; color: #e8832c; }
.month-stats>div:nth-child(3) svg { background: #eaf1ff; color: #4681d8; }
figure { margin-top: auto; }
.bars { display: grid; grid-template-columns: repeat(7,minmax(0,1fr)); gap: 2px; padding: 0; list-style: none; }
.bars li { min-width: 0; text-align: center; }
.column { height: 90px; display: flex; flex-direction: column; justify-content: flex-end; align-items: center; border-bottom: 1px solid rgb(var(--color-line-subtle)); }
.weekly-panel figcaption { font-size: .82rem; }
.column b,.bars time { font-size: .76rem; font-variant-numeric: tabular-nums; }
.column i { width: min(58%,28px); border-radius: 5px 5px 0 0; background: linear-gradient(#aa8bda,#d9caef); }
.section-skeleton { display:grid; align-content:center; gap:8px; }
.weekly-skeleton { flex:1; }
.placeholder-bars { height:90px; display:flex; justify-content:space-around; align-items:flex-end; border-bottom:1px solid rgb(var(--color-line-subtle)); }
.load-error { display: grid; align-content:center; justify-items:center; min-height:145px; gap:8px; color: rgb(var(--color-content-secondary)); }
.load-error button,.refresh-error button { text-decoration: underline; }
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
  .live-body,.live-body:has(.models) { grid-template-columns: 1fr; gap: 12px; margin: 14px 0; }
  .rate,.models { border-left: 0; padding-left: 0; }
  .month-stats { grid-template-columns: 1fr 1fr; gap: 8px; }
  .month-stats>div+div { border-left:0; padding-left:0; }
  .month-stats svg { display: block; }
}
</style>
