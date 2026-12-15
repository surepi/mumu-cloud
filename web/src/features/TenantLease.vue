<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, useAction, useData } from '../api'
import type { Stock, Tenant } from '../api/types'
import { date } from '../shared/format'
import Modal from '../shared/Modal.vue'
const props = defineProps<{ tenant: Tenant }>()
const emit = defineEmits(['close', 'saved'])
const { busy, run } = useAction()
const { data, error, refresh } = useData(async (signal) =>
  (await api<Stock[]>('/admin/rental-pool', 'GET', undefined, signal)).filter(
    (d) => d.state === 'available' && d.ready && !d.reserved,
  ),
)
const device = ref('auto')
function month() {
  return date(new Date(Date.now() + 30 * 86400000).toISOString()).replace(' ', 'T')
}
const deadline = ref(month())
const selected = computed(() => data.value?.find((d) => d.id === device.value))
const ready = computed(
  () => !error.value && data.value?.length && (device.value === 'auto' || selected.value),
)
function title(d: Stock) {
  return d.host_name + ' / #' + d.vm_index + ' ' + d.name
}
function issue() {
  if (!ready.value) return
  const until = new Date(deadline.value)
  if (!(until.getTime() > Date.now())) {
    alert('请选择未来的到期时间')
    return
  }
  if (
    !confirm(
      '确认给 ' +
        props.tenant.username +
        ' 发租？\n' +
        (selected.value ? title(selected.value) : '自动分配一台空闲实例') +
        '\n到期时间 ' +
        date(until.toISOString()),
    )
  )
    return
  void run(async () => {
    await api('/admin/rentals', 'POST', {
      tenant_id: props.tenant.id,
      instance_id: device.value,
      ends_at: until.toISOString(),
    })
    emit('saved')
  }, '租约已开通')
}
</script>
<template>
  <Modal :title="'快捷发租 · ' + tenant.username" :busy="busy" @close="emit('close')">
    <form class="stack" @submit.prevent="issue">
      <p v-if="error" role="alert">
        {{ error }}
        <button type="button" class="link" @click="refresh">重试</button>
      </p>
      <p v-else-if="!data">正在查询库存…</p>
      <p v-else-if="!data.length" class="alert">暂无可分配实例，请先确认库存和设备状态。</p>
      <template v-else>
        <label>
          空闲实例
          <select v-model="device" required>
            <option value="auto">自动分配（可用 {{ data.length }} 台）</option>
            <option v-for="d in data" :key="d.id" :value="d.id">{{ title(d) }}</option>
          </select>
        </label>
        <label>
          到期时间（本地时间）
          <input required type="datetime-local" step="1" v-model="deadline" />
        </label>
        <div class="row">
          <small>直接开通租约，不生成收款订单。</small>
          <button class="link" type="button" @click="deadline = month()">从现在起 30 天</button>
        </div>
      </template>
      <button class="primary" :disabled="busy || !ready">确认发租</button>
    </form>
  </Modal>
</template>
