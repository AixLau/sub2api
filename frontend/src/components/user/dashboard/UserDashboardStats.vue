<template>
  <section
    class="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4"
    data-testid="dashboard-stats"
  >
    <template v-for="card in cards" :key="card.id">
      <div class="contents" :data-testid="card.testId">
        <DashboardStatCard
          :title="card.title"
          :value="card.value"
          :description="card.description"
          :icon="card.icon"
          :theme="card.theme"
          :accent="card.accent"
          :decorative-chart="card.decorativeChart"
        />
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type {
  UserDashboardActivity,
  UserDashboardStats as UserStatsType,
} from '@/api/usage'
import {
  formatCompactNumber,
  formatCostFixed,
} from '@/utils/format'
import DashboardStatCard from './DashboardStatCard.vue'
import type {
  DashboardStatAccent,
  DashboardStatDecoration,
  DashboardStatIcon,
  DashboardStatTheme,
} from './dashboardStatThemes'

const props = defineProps<{
  stats: UserStatsType
  activity?: UserDashboardActivity | null
}>()

const { t } = useI18n()

interface DashboardCard {
  id: string
  testId: string
  title: string
  value: string
  description: string
  icon: DashboardStatIcon
  theme: DashboardStatTheme
  accent?: DashboardStatAccent
  decorativeChart?: DashboardStatDecoration
}

const cards = computed<DashboardCard[]>(() => {
  const stats = props.stats
  const todayCacheTokens = finiteNumber(stats.today_cache_creation_tokens)
    + finiteNumber(stats.today_cache_read_tokens)
  const totalCacheTokens = finiteNumber(stats.total_cache_creation_tokens)
    + finiteNumber(stats.total_cache_read_tokens)

  return [
    {
      id: 'today-cost',
      testId: 'today-cost-card',
      title: t('dashboard.todayCost'),
      value: `${formatMoney(stats.today_actual_cost, 4)} / ${formatMoney(stats.today_cost, 4)}`,
      description: `${t('common.total')}: ${formatMoney(stats.total_actual_cost, 4)} / ${formatMoney(stats.total_cost, 4)}`,
      icon: 'dollar',
      theme: 'pink',
      decorativeChart: 'wave',
    },
    {
      id: 'today-tokens',
      testId: 'today-tokens-card',
      title: t('dashboard.todayTokens'),
      value: formatTokens(stats.today_tokens),
      description: tokenBreakdown(
        stats.today_input_tokens,
        stats.today_output_tokens,
        todayCacheTokens,
      ),
      icon: 'cube',
      theme: 'amber',
      decorativeChart: 'wave',
    },
    {
      id: 'total-tokens',
      testId: 'total-tokens-card',
      title: t('dashboard.totalTokens'),
      value: formatTokens(stats.total_tokens),
      description: tokenBreakdown(
        stats.total_input_tokens,
        stats.total_output_tokens,
        totalCacheTokens,
      ),
      icon: 'database',
      theme: 'indigo',
      decorativeChart: 'wave',
    },
    {
      id: 'performance',
      testId: 'performance-card',
      title: t('dashboard.activity.peakDailyTokens'),
      value: props.activity ? formatTokens(props.activity.peak_daily_tokens) : '—',
      description: props.activity ? activityStreaks(
        props.activity.current_streak_days,
        props.activity.longest_streak_days,
      ) : '',
      icon: 'chart',
      theme: 'violet',
      accent: 'description',
      decorativeChart: 'wave',
    },
  ]
})

function finiteNumber(value: number | null | undefined): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : 0
}

function formatMoney(value: number | null | undefined, fractionDigits: number): string {
  return `$${formatCostFixed(finiteNumber(value), fractionDigits)}`
}

function formatTokens(value: number | null | undefined): string {
  const number = finiteNumber(value)
  if (Math.abs(number) >= 1_000_000_000) return `${(number / 1_000_000_000).toFixed(2)}B`
  return formatCompactNumber(number)
}

function tokenBreakdown(input: number, output: number, cache: number): string {
  return [
    `${t('dashboard.input')}: ${formatTokens(input)}`,
    `${t('dashboard.output')}: ${formatTokens(output)}`,
    `${t('dashboard.cache')}: ${formatTokens(cache)}`,
  ].join(' / ')
}

function activityStreaks(
  current: number | null | undefined,
  longest: number | null | undefined,
): string {
  return [
    `${t('dashboard.activity.currentStreak')} ${formatDays(current)}`,
    `${t('dashboard.activity.longestStreak')} ${formatDays(longest)}`,
  ].join(' / ')
}

function formatDays(value: number | null | undefined): string {
  return t('dashboard.activity.days', { count: finiteNumber(value) })
}
</script>
