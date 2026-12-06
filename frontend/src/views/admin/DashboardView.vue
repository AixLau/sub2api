<template>
  <AppLayout>
    <div class="space-y-6">
      <!-- Loading State -->
      <AdminDashboardSkeleton v-if="loading" />

      <template v-else-if="stats">
        <!-- Row 1: Core Stats -->
        <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
          <StatCard
            compact
            :title="t('admin.dashboard.apiKeys')"
            :value="stats.total_api_keys"
            icon-class="rounded-lg bg-blue-100 p-2 dark:bg-blue-900/30"
          >
            <template #icon>
              <Icon name="key" size="md" class="text-blue-600 dark:text-blue-400" :stroke-width="2" />
            </template>
            <template #footer>
              <p class="text-xs text-green-600 dark:text-green-400">
                {{ stats.active_api_keys }} {{ t('common.active') }}
              </p>
            </template>
          </StatCard>

          <StatCard
            compact
            :title="t('admin.dashboard.accounts')"
            :value="stats.total_accounts"
            icon-class="rounded-lg bg-purple-100 p-2 dark:bg-purple-900/30"
          >
            <template #icon>
              <Icon name="server" size="md" class="text-purple-600 dark:text-purple-400" :stroke-width="2" />
            </template>
            <template #footer>
              <p class="text-xs">
                  <span class="text-green-600 dark:text-green-400"
                    >{{ stats.normal_accounts }} {{ t('common.active') }}</span
                  >
                  <span v-if="stats.error_accounts > 0" class="ml-1 text-red-500"
                    >{{ stats.error_accounts }} {{ t('common.error') }}</span
                  >
              </p>
            </template>
          </StatCard>

          <StatCard
            compact
            :title="t('admin.dashboard.todayRequests')"
            :value="stats.today_requests"
            icon-class="rounded-lg bg-green-100 p-2 dark:bg-green-900/30"
          >
            <template #icon>
              <Icon name="chart" size="md" class="text-green-600 dark:text-green-400" :stroke-width="2" />
            </template>
            <template #footer>
              <p class="text-xs text-gray-500 dark:text-gray-400">
                {{ t('common.total') }}: {{ formatNumber(stats.total_requests) }}
              </p>
            </template>
          </StatCard>

          <StatCard
            compact
            :title="t('admin.dashboard.users')"
            :value="stats.today_new_users"
            prefix="+"
            icon-class="rounded-lg bg-emerald-100 p-2 dark:bg-emerald-900/30"
            value-class="text-xl font-bold text-emerald-600 dark:text-emerald-400"
          >
            <template #icon>
              <Icon name="userPlus" size="md" class="text-emerald-600 dark:text-emerald-400" :stroke-width="2" />
            </template>
            <template #footer>
              <p class="text-xs text-gray-500 dark:text-gray-400">
                {{ t('common.total') }}: {{ formatNumber(stats.total_users) }}
              </p>
            </template>
          </StatCard>
        </div>

        <!-- Row 2: Token Stats -->
        <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
          <StatCard
            compact
            :title="t('admin.dashboard.todayTokens')"
            :value="stats.today_tokens"
            :format-value="formatTokens"
            icon-class="rounded-lg bg-amber-100 p-2 dark:bg-amber-900/30"
          >
            <template #icon>
              <Icon name="cube" size="md" class="text-amber-600 dark:text-amber-400" :stroke-width="2" />
            </template>
            <template #footer>
              <p class="text-xs">
                  <span
                    class="text-green-600 dark:text-green-400"
                    :title="t('admin.dashboard.actual')"
                    >${{ formatCost(stats.today_actual_cost) }}</span
                  >
                  <span class="text-gray-400 dark:text-gray-500"> / </span>
                  <span
                    class="text-orange-500 dark:text-orange-400"
                    :title="t('admin.dashboard.accountCost')"
                    >${{ formatCost(stats.today_account_cost) }}</span
                  >
                  <span class="text-gray-400 dark:text-gray-500"> / </span>
                  <span
                    class="text-gray-400 dark:text-gray-500"
                    :title="t('admin.dashboard.standard')"
                    >${{ formatCost(stats.today_cost) }}</span
                  >
              </p>
            </template>
          </StatCard>

          <StatCard
            compact
            :title="t('admin.dashboard.totalTokens')"
            :value="stats.total_tokens"
            :format-value="formatTokens"
            icon-class="rounded-lg bg-indigo-100 p-2 dark:bg-indigo-900/30"
          >
            <template #icon>
              <Icon name="database" size="md" class="text-indigo-600 dark:text-indigo-400" :stroke-width="2" />
            </template>
            <template #footer>
              <p class="text-xs">
                  <span
                    class="text-green-600 dark:text-green-400"
                    :title="t('admin.dashboard.actual')"
                    >${{ formatCost(stats.total_actual_cost) }}</span
                  >
                  <span class="text-gray-400 dark:text-gray-500"> / </span>
                  <span
                    class="text-orange-500 dark:text-orange-400"
                    :title="t('admin.dashboard.accountCost')"
                    >${{ formatCost(stats.total_account_cost) }}</span
                  >
                  <span class="text-gray-400 dark:text-gray-500"> / </span>
                  <span
                    class="text-gray-400 dark:text-gray-500"
                    :title="t('admin.dashboard.standard')"
                    >${{ formatCost(stats.total_cost) }}</span
                  >
              </p>
            </template>
          </StatCard>

          <!-- Performance -->
          <div class="card relative p-4">
            <div class="flex items-center gap-3">
              <div class="absolute right-3 top-3 rounded-lg bg-violet-100 p-2 dark:bg-violet-900/30 sm:static">
                <Icon name="bolt" size="md" class="text-violet-600 dark:text-violet-400" :stroke-width="2" />
              </div>
              <div class="min-w-0 flex-1">
                <p class="pr-10 text-xs font-medium text-gray-500 dark:text-gray-400 sm:pr-0">
                  {{ t('admin.dashboard.performance') }}
                </p>
                <div class="flex items-baseline gap-1 whitespace-nowrap">
                  <p class="text-xl font-bold text-gray-900 dark:text-white">
                    <NumberTicker :value="stats.rpm" :format-fn="formatTokens" />
                  </p>
                  <span class="text-xs text-gray-500 dark:text-gray-400">RPM</span>
                  <span
                    data-testid="recent-1m-active-users"
                    class="ml-1 inline-flex min-w-0 items-baseline gap-1 border-l border-gray-200 pl-2 text-cyan-600 dark:border-dark-600 dark:text-cyan-400"
                    :title="t('admin.dashboard.recent1mActiveUsers')"
                  >
                    <span class="text-xl font-bold">
                      <NumberTicker :value="stats.recent_1m_active_users" :format-fn="formatNumber" />
                    </span>
                    <span class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.dashboard.recent1mActiveUsersUnit') }}</span>
                  </span>
                </div>
                <div class="flex flex-wrap items-baseline gap-x-3">
                  <div class="flex items-baseline gap-2">
                    <p class="text-sm font-semibold text-violet-600 dark:text-violet-400">
                      <NumberTicker :value="stats.tpm" :format-fn="formatTokens" />
                    </p>
                    <span class="text-xs text-gray-500 dark:text-gray-400">TPM</span>
                  </div>
                  <div
                    class="flex items-baseline gap-1"
                    data-testid="current-concurrency"
                    :title="t('admin.dashboard.currentConcurrency')"
                  >
                    <span class="text-sm font-semibold tabular-nums text-violet-600 dark:text-violet-400">
                      {{ currentConcurrencyText }}
                    </span>
                    <span class="text-xs text-gray-500 dark:text-gray-400" aria-hidden="true">C</span>
                    <span class="sr-only">{{ t('admin.dashboard.currentConcurrency') }}</span>
                  </div>
                </div>
              </div>
            </div>
          </div>

          <StatCard
            compact
            :title="t('admin.dashboard.avgResponse')"
            :value="stats.average_duration_ms"
            :format-value="formatDuration"
            icon-class="rounded-lg bg-rose-100 p-2 dark:bg-rose-900/30"
          >
            <template #icon>
              <Icon name="clock" size="md" class="text-rose-600 dark:text-rose-400" :stroke-width="2" />
            </template>
            <template #footer>
              <p class="text-xs text-gray-500 dark:text-gray-400">
                {{ stats.active_users }} {{ t('admin.dashboard.activeUsers') }}
              </p>
            </template>
          </StatCard>
        </div>

        <!-- Charts Section -->
        <div class="space-y-6">
          <!-- Date Range Filter -->
          <div class="card p-4">
            <div class="flex flex-wrap items-center gap-4">
              <div class="flex items-center gap-2">
                <span class="text-sm font-medium text-gray-700 dark:text-gray-300"
                  >{{ t('admin.dashboard.timeRange') }}:</span
                >
                <DateRangePicker
                  v-model:start-date="startDate"
                  v-model:end-date="endDate"
                  @change="onDateRangeChange"
                />
              </div>
              <button
                data-testid="admin-dashboard-chart-refresh"
                @click="refreshDashboard"
                :disabled="chartsLoading"
                class="btn btn-secondary"
              >
                {{ t('common.refresh') }}
              </button>
              <div class="ml-auto flex items-center gap-2">
                <span class="text-sm font-medium text-gray-700 dark:text-gray-300"
                  >{{ t('admin.dashboard.granularity') }}:</span
                >
                <div class="w-28">
                  <Select
                    v-model="granularity"
                    :options="granularityOptions"
                    @change="loadChartData"
                  />
                </div>
              </div>
            </div>
          </div>

          <!-- Charts Grid -->
          <div class="grid grid-cols-1 gap-6 lg:grid-cols-2">
            <ModelDistributionChart
              :model-stats="modelStats"
              :enable-ranking-view="true"
              :ranking-items="rankingItems"
              :ranking-total-actual-cost="rankingTotalActualCost"
              :ranking-total-requests="rankingTotalRequests"
              :ranking-total-tokens="rankingTotalTokens"
              :loading="chartsLoading"
              :ranking-loading="rankingLoading"
              :ranking-error="rankingError"
              :start-date="modelStatsFilters.start_date"
              :end-date="modelStatsFilters.end_date"
              :filters="modelStatsFilters"
              @ranking-click="goToUserUsage"
            />
            <ActiveUsersTrend :trend-data="activeUsersTrend" :loading="activeUsersTrendLoading" />
          </div>

          <TokenUsageTrend
            cost-metric="account"
            :trend-data="trendData"
            :loading="chartsLoading"
            chart-height-class="h-80"
            show-cost
          />

          <UserGrowthRetention
            :cohorts="userRetentionCohorts"
            :summary="userRetentionSummary"
            :days="userRetentionDays"
            :loading="userRetentionLoading"
            @range-change="onUserRetentionRangeChange"
          />

        </div>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { useDocumentVisibility, useIntervalFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { useAppStore } from '@/stores/app'

const { t } = useI18n()
import { adminAPI } from '@/api/admin'
import type {
  DashboardStats,
  TrendDataPoint,
  ModelStat,
  UserSpendingRankingItem
} from '@/types'
import type {
  ActiveUsersTrendPoint,
  UserBreakdownParams,
  UserRetentionPoint,
  UserRetentionSummary
} from '@/api/admin/dashboard'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminDashboardSkeleton from '@/components/admin/dashboard/AdminDashboardSkeleton.vue'
import StatCard from '@/components/common/StatCard.vue'
import Icon from '@/components/icons/Icon.vue'
import NumberTicker from '@/components/inspira/NumberTicker.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import Select from '@/components/common/Select.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import ActiveUsersTrend from '@/components/charts/ActiveUsersTrend.vue'
import UserGrowthRetention from '@/components/charts/UserGrowthRetention.vue'
import { useBatchImageAccess } from '@/composables/useBatchImageAccess'

const appStore = useAppStore()
const adminSettingsStore = useAdminSettingsStore()
const router = useRouter()
const { refreshBatchImageAccess } = useBatchImageAccess()
const stats = ref<DashboardStats | null>(null)
const currentConcurrency = ref<number | null>(null)
const opsConcurrencyEnabled = computed(() =>
  adminSettingsStore.opsMonitoringEnabled && adminSettingsStore.opsRealtimeMonitoringEnabled
)
// Start in the loading state so the first rendered frame contains the dashboard
// skeleton instead of an empty container before onMounted starts the request.
const loading = ref(true)
const chartsLoading = ref(false)
const activeUsersTrendLoading = ref(false)
const userRetentionLoading = ref(false)
const userRetentionDays = ref(7)
const rankingLoading = ref(false)
const rankingError = ref(false)

// Chart data
const trendData = ref<TrendDataPoint[]>([])
const modelStats = ref<ModelStat[]>([])
// Keep drilldowns tied to the query that produced the displayed model totals.
const modelStatsFilters = ref<UserBreakdownParams>({})
const activeUsersTrend = ref<ActiveUsersTrendPoint[]>([])
const userRetentionCohorts = ref<UserRetentionPoint[]>([])
const userRetentionSummary = ref<UserRetentionSummary | null>(null)
const rankingItems = ref<UserSpendingRankingItem[]>([])
const rankingTotalActualCost = ref(0)
const rankingTotalRequests = ref(0)
const rankingTotalTokens = ref(0)
const defaultExcludedAdminUserIDs = ref<number[]>([])
const defaultExcludedAdminUserIDsQuery = computed(() => (
  defaultExcludedAdminUserIDs.value.length > 0
    ? defaultExcludedAdminUserIDs.value.join(',')
    : undefined
))
let chartLoadSeq = 0
let activeUsersTrendLoadSeq = 0
let rankingLoadSeq = 0
const rankingLimit = 12

// Helper function to format date in local timezone
const formatLocalDate = (date: Date): string => {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

interface DashboardRangeParams {
  start_date: string
  end_date: string
  start_time?: string
  end_time?: string
}

const getLast24HoursRange = (): DashboardRangeParams => {
  const end = new Date()
  const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
  return {
    start_date: formatLocalDate(start),
    end_date: formatLocalDate(end),
    start_time: start.toISOString(),
    end_time: end.toISOString()
  }
}

// Date range
const granularity = ref<'day' | 'hour'>('hour')
const defaultRange = getLast24HoursRange()
const startDate = ref(defaultRange.start_date)
const endDate = ref(defaultRange.end_date)
const rangePreset = ref<string | null>('last24Hours')

const getDashboardRangeParams = (): DashboardRangeParams => {
  if (rangePreset.value === 'last24Hours') {
    return getLast24HoursRange()
  }
  return {
    start_date: startDate.value,
    end_date: endDate.value
  }
}

const loadDefaultExcludedAdminUsers = async () => {
  try {
    const admins = await adminAPI.users.listAdmins()
    defaultExcludedAdminUserIDs.value = admins.map((user) => user.id)
  } catch (error) {
    // Reporting should remain available if the optional role lookup fails.
    console.error('Failed to load default excluded admin users:', error)
  }
}

// Granularity options for Select component
const granularityOptions = computed(() => [
  { value: 'day', label: t('admin.dashboard.day') },
  { value: 'hour', label: t('admin.dashboard.hour') }
])

// Format helpers
const formatTokens = (value: number | undefined): string => {
  if (value === undefined || value === null) return '0'
  if (value >= 1_000_000_000) {
    return `${(value / 1_000_000_000).toFixed(2)}B`
  } else if (value >= 1_000_000) {
    return `${(value / 1_000_000).toFixed(2)}M`
  } else if (value >= 1_000) {
    return `${(value / 1_000).toFixed(2)}K`
  }
  // NumberTicker 动画中间帧会传入非整数,取整避免闪出长小数
  return Math.round(value).toLocaleString()
}

const toFiniteNumber = (value: unknown): number => {
  const numberValue = Number(value)
  return Number.isFinite(numberValue) ? numberValue : 0
}

const formatNumber = (value: number | null | undefined): string => {
  return Math.round(toFiniteNumber(value)).toLocaleString()
}

const currentConcurrencyText = computed(() =>
  opsConcurrencyEnabled.value && currentConcurrency.value !== null
    ? currentConcurrency.value.toLocaleString()
    : '—'
)

const formatCost = (value: number | null | undefined): string => {
  const safeValue = toFiniteNumber(value)
  if (safeValue >= 1000) {
    return (safeValue / 1000).toFixed(2) + 'K'
  } else if (safeValue >= 1) {
    return safeValue.toFixed(2)
  } else if (safeValue >= 0.01) {
    return safeValue.toFixed(3)
  }
  return safeValue.toFixed(4)
}

const formatDuration = (ms: number): string => {
  if (ms >= 1000) {
    return `${(ms / 1000).toFixed(2)}s`
  }
  return `${Math.round(ms)}ms`
}

const goToUserUsage = (item: UserSpendingRankingItem) => {
  void router.push({
    path: '/admin/usage',
    query: {
      user_id: String(item.user_id),
      start_date: startDate.value,
      end_date: endDate.value
    }
  })
}

// Date range change handler
const onDateRangeChange = (range: {
  startDate: string
  endDate: string
  preset: string | null
}) => {
  rangePreset.value = range.preset

  // Auto-select granularity based on date range
  const start = new Date(range.startDate)
  const end = new Date(range.endDate)
  const daysDiff = Math.ceil((end.getTime() - start.getTime()) / (1000 * 60 * 60 * 24))

  // If range is 1 day, use hourly granularity
  if (daysDiff <= 1) {
    granularity.value = 'hour'
  } else {
    granularity.value = 'day'
  }

  loadChartData()
}

// Load data
const concurrencyController = new AbortController()
let concurrencyLoading = false
const loadCurrentConcurrency = async () => {
  if (!opsConcurrencyEnabled.value || concurrencyLoading) return
  concurrencyLoading = true
  try {
    const response = await adminAPI.ops.getConcurrencyStats(undefined, undefined, concurrencyController.signal)
    currentConcurrency.value = response.enabled
      ? Object.values(response.account).reduce((total, account) => total + account.current_in_use, 0)
      : null
  } catch (error) {
    if (concurrencyController.signal.aborted) return
    currentConcurrency.value = null
    console.error('Error loading dashboard current concurrency:', error)
  } finally {
    concurrencyLoading = false
  }
}

const loadDashboardSnapshot = async (
  includeStats: boolean,
  range: DashboardRangeParams,
  force = false
) => {
  const currentSeq = ++chartLoadSeq
  if (includeStats && !stats.value) {
    loading.value = true
  }
  chartsLoading.value = true
  const filters: UserBreakdownParams = {
    ...range,
    exclude_user_ids: defaultExcludedAdminUserIDsQuery.value
  }
  try {
    const response = await adminAPI.dashboard.getSnapshotV2({
      ...filters,
      granularity: granularity.value,
      include_stats: includeStats,
      include_trend: true,
      include_model_stats: true,
      include_group_stats: false,
      include_users_trend: false,
      ...(force ? { force: true } : {})
    })
    if (currentSeq !== chartLoadSeq) return
    if (includeStats && response.stats) {
      stats.value = response.stats
    }
    trendData.value = response.trend || []
    modelStatsFilters.value = {
      ...filters,
      start_time: response.start_time,
      end_time: response.end_time
    }
    modelStats.value = response.models || []
  } catch (error) {
    if (currentSeq !== chartLoadSeq) return
    appStore.showError(t('admin.dashboard.failedToLoad'))
    console.error('Error loading dashboard snapshot:', error)
  } finally {
    if (currentSeq === chartLoadSeq) {
      loading.value = false
      chartsLoading.value = false
    }
  }
}

const loadActiveUsersTrend = async (range: DashboardRangeParams) => {
  const currentSeq = ++activeUsersTrendLoadSeq
  activeUsersTrendLoading.value = true
  try {
    const response = await adminAPI.dashboard.getActiveUsersTrend({
      ...range,
      granularity: granularity.value
    })
    if (currentSeq !== activeUsersTrendLoadSeq) return
    activeUsersTrend.value = response.trend || []
  } catch (error) {
    if (currentSeq !== activeUsersTrendLoadSeq) return
    console.error('Error loading active users trend:', error)
    activeUsersTrend.value = []
  } finally {
    if (currentSeq === activeUsersTrendLoadSeq) {
      activeUsersTrendLoading.value = false
    }
  }
}

const loadUserGrowthRetention = async (days = userRetentionDays.value) => {
  userRetentionLoading.value = true
  try {
    const response = await adminAPI.dashboard.getUserGrowthRetention(days)
    userRetentionCohorts.value = response.cohorts || []
    userRetentionSummary.value = response.summary || null
  } catch (error) {
    console.error('Error loading user growth and retention:', error)
    userRetentionCohorts.value = []
    userRetentionSummary.value = null
  } finally {
    userRetentionLoading.value = false
  }
}

const onUserRetentionRangeChange = (days: number) => {
  userRetentionDays.value = days
  void loadUserGrowthRetention(days)
}

const loadUserSpendingRanking = async (range: DashboardRangeParams) => {
  const currentSeq = ++rankingLoadSeq
  rankingLoading.value = true
  rankingError.value = false
  try {
    const response = await adminAPI.dashboard.getUserSpendingRanking({
      ...range,
      limit: rankingLimit
    })
    if (currentSeq !== rankingLoadSeq) return
    rankingItems.value = response.ranking || []
    rankingTotalActualCost.value = response.total_actual_cost || 0
    rankingTotalRequests.value = response.total_requests || 0
    rankingTotalTokens.value = response.total_tokens || 0
  } catch (error) {
    if (currentSeq !== rankingLoadSeq) return
    console.error('Error loading user spending ranking:', error)
    rankingItems.value = []
    rankingTotalActualCost.value = 0
    rankingTotalRequests.value = 0
    rankingTotalTokens.value = 0
    rankingError.value = true
  } finally {
    if (currentSeq === rankingLoadSeq) {
      rankingLoading.value = false
    }
  }
}

const loadDashboardStats = async () => {
  const range = getDashboardRangeParams()
  await Promise.all([
    loadDashboardSnapshot(true, range),
    loadActiveUsersTrend(range),
    loadUserSpendingRanking(range)
  ])
}

const loadChartData = async () => {
  const range = getDashboardRangeParams()
  await Promise.all([
    loadDashboardSnapshot(false, range),
    loadActiveUsersTrend(range),
    loadUserSpendingRanking(range)
  ])
}

const refreshDashboard = async () => {
  const range = getDashboardRangeParams()
  await Promise.all([
    loadDashboardSnapshot(true, range, true),
    loadActiveUsersTrend(range),
    loadUserSpendingRanking(range),
    loadCurrentConcurrency()
  ])
}

const visibility = useDocumentVisibility()
useIntervalFn(() => {
  if (visibility.value === 'visible') void loadCurrentConcurrency()
}, 30_000)
onBeforeUnmount(() => concurrencyController.abort())

onMounted(async () => {
  void loadCurrentConcurrency()
  void refreshBatchImageAccess()
  await loadDefaultExcludedAdminUsers()
  void Promise.all([loadDashboardStats(), loadUserGrowthRetention()])
})
</script>

<style scoped>
</style>
