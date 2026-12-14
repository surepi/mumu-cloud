<script setup lang="ts">
import { RefreshCw } from 'lucide-vue-next'
defineProps<{ error: string; pending: boolean; ready: boolean; subtitle: string }>()
defineEmits(['refresh'])
</script>
<template>
  <div class="heading">
    <div>
      <h1>{{ $route.meta.title }}</h1>
      <p>{{ subtitle }}</p>
    </div>
    <div class="actions">
      <slot name="actions" />
      <button class="bordered" :disabled="pending" @click="$emit('refresh')">
        <RefreshCw :class="{ spin: pending }" />
        刷新
      </button>
    </div>
  </div>
  <p v-if="error" role="alert" class="error alert">{{ error }}，请刷新重试</p>
  <slot v-if="ready" />
  <p v-else-if="pending" class="empty">正在加载…</p>
</template>
