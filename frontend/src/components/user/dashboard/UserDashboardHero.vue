<template>
  <section class="user-dashboard__hero" aria-labelledby="user-dashboard-hero-title">
    <div class="user-dashboard__hero-copy">
      <h1 id="user-dashboard-hero-title" class="user-dashboard__hero-title">{{ t('dashboard.hero.greeting') }}<br>{{ displayName.trim() || t('dashboard.hero.user') }} 👋</h1>
      <p class="user-dashboard__hero-subtitle">{{ t('dashboard.hero.subtitle') }}</p>
    </div>
    <img class="user-dashboard__hero-art" src="/assets/dashboard/platform-hero.webp" width="1040" height="231" alt="" aria-hidden="true" draggable="false" fetchpriority="high" />
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
defineProps<{ displayName: string }>()
const { t } = useI18n()
</script>
