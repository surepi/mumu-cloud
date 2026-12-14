<script setup lang="ts">
import { notice, failed } from '../api'
import { onMounted, ref, onBeforeUnmount } from 'vue'
import { X } from 'lucide-vue-next'
defineProps<{ title: string; busy?: boolean }>()
defineEmits(['close'])
const dialog = ref<HTMLDialogElement>()
onMounted(() => dialog.value?.showModal())
onBeforeUnmount(() => dialog.value?.close())
</script>
<template>
  <dialog ref="dialog" :aria-label="title" @cancel.prevent="!busy && $emit('close')">
    <div class="row">
      <h2>{{ title }}</h2>
      <button type="button" :disabled="busy" aria-label="关闭" @click="$emit('close')"><X /></button>
    </div>
    <p class="alert error" v-if="notice && failed" role="alert">{{ notice }}</p>
    <slot />
  </dialog>
</template>
