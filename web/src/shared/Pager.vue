<script setup lang="ts">
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'
const page = defineModel<number>({ required: true })
defineProps<{ total: number; size: number }>()
</script>
<template>
  <div v-if="total > size" class="pager">
    <button class="bordered" :disabled="page <= 1" @click="page--">
      <ChevronLeft />
      上一页
    </button>
    {{ page }} / {{ Math.ceil(total / size) }}
    <button class="bordered" :disabled="page * size >= total" @click="page++">
      下一页
      <ChevronRight />
    </button>
  </div>
</template>
