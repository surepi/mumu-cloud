<script setup lang="ts">
import { computed } from 'vue'
import { Smartphone, CalendarClock, Monitor, UserRound } from 'lucide-vue-next'
import type { Device, Rental, Role } from '../api/types'
import { date, phoneTitle, rentalLabel, states } from '../shared/format'

const props = defineProps<{ device: Device; lease?: Rental; role: Role }>()
const stock = computed(() => (props.role === 'admin' ? props.device.rental : undefined))
const term = computed(() => stock.value ?? props.lease)
const status = computed(() => {
  const d = props.device
  if (!d.host_online || !d.discovery_ok) {
    if (props.role === 'tenant') return '暂不可用'
    return d.host_online ? '扫描失败' : '主机离线'
  }
  return d.state === 'ready' ? '运行中' : states[d.state]
})
</script>

<template>
  <div class="phone-head">
    <span class="symbol"><Smartphone /></span>
    <h2>{{ phoneTitle(device.vm_index, device.name) }}</h2>
    <span class="tag" :class="status === '运行中' ? 'ok' : status === '已关机' ? '' : 'warn'">
      {{ status }}
    </span>
  </div>
  <div class="phone-info" v-if="role !== 'tenant' || term">
    <p v-if="role !== 'tenant'">
      <Monitor />
      {{ device.host_name }}
    </p>
    <p v-if="stock">
      <UserRound />
      <span>
        {{ rentalLabel(stock) }}
        <strong v-if="stock.tenant && !stock.expired">· {{ stock.tenant }}</strong>
      </span>
    </p>
    <p v-if="term?.ends_at" :class="{ soon: term.reminder_days, expired: stock?.expired }">
      <CalendarClock />
      {{ date(term.ends_at).slice(0, 16) }} {{ stock?.expired ? '已到期' : '到期' }}
    </p>
    <small v-if="term?.reserved && term.ends_at && !stock?.expired">到期后转为模板，不可续费</small>
  </div>
</template>

<style scoped>
.phone-head {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  gap: 10px;
  align-items: center;
}
.phone-head .symbol {
  width: 36px;
  height: 36px;
  border-radius: 10px;
}
.phone-head .symbol svg {
  width: 20px;
  height: 20px;
}
.phone-info {
  display: grid;
  gap: 7px;
  grid-template-columns: minmax(0, 1fr);
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
.phone-info p {
  display: flex;
  align-items: center;
  gap: 9px;
  color: #435474;
}
.phone-info svg {
  flex: none;
  width: 16px;
  height: 16px;
  color: #7384a4;
}
.phone-info strong {
  color: #203050;
}
.phone-info .soon {
  color: #aa5000;
}
.phone-info .expired {
  color: #bb2638;
}
</style>
