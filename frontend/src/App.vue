<script setup lang="ts">
import { RouterView } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AToastRegion from './shared/ui/components/AToast/AToastRegion.vue'

const { t } = useI18n()
</script>

<template>
  <RouterView />
  <AToastRegion :dismiss-label="t('toast.dismiss')" :label="t('toast.region')" />
</template>
