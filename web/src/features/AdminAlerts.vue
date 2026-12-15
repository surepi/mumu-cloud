<script setup lang="ts">
import { computed } from 'vue'
import { api, useData } from '../api'
import { date } from '../shared/format'
interface Alert {
  id: number
  host_name: string
  kind: 'offline' | 'disk' | 'adb_server' | 'adb_device'
  affected: string
  started_at: string
  notified_at: string
  recovered_at: string | null
}
interface Alerts {
  items: Alert[]
  backup: { state: 'ok' | 'failed' | 'overdue' | 'unknown'; checked_at: string } | null
}
const labels = {
  offline: '主机离线',
  disk: '磁盘使用率过高',
  adb_server: '主机 ADB 服务异常',
  adb_device: '实例 ADB 异常',
}
const backupLabels = {
  ok: '备份成功',
  failed: '备份失败',
  overdue: '超过 36 小时未成功备份',
  unknown: '无法读取备份状态',
}
const { data, error } = useData((signal) => api<Alerts>('/admin/alerts', 'GET', undefined, signal))
const count = computed(() => data.value?.items.filter((a) => !a.recovered_at).length ?? 0)
const backupIssue = computed(() => data.value?.backup && data.value.backup.state !== 'ok')
</script>
<template>
  <p v-if="error" role="alert" class="alert error">告警状态读取失败 · {{ error }}</p>
  <details v-if="data" class="alerts" :class="{ alert: count || backupIssue }">
    <summary aria-live="polite">
      主机告警 {{ count }} 条 · {{ data.backup ? backupLabels[data.backup.state] : '暂无备份记录' }} ·
      查看记录
    </summary>
    <p v-if="data.backup">
      数据库 · {{ backupLabels[data.backup.state] }} · {{ date(data.backup.checked_at) }}
    </p>
    <p v-if="!data.items.length">暂无主机告警或恢复记录</p>
    <div class="grant" v-for="a in data.items" :key="a.id">
      <span :class="['tag', a.recovered_at ? 'ok' : 'warn']">{{ a.recovered_at ? '已恢复' : '异常' }}</span>
      <strong>{{ a.host_name }} · {{ labels[a.kind] }}</strong>
      <span v-if="a.affected">· {{ a.kind === 'disk' ? a.affected : '实例 ' + a.affected }}</span>
      <small>
        发现 {{ date(a.started_at) }} · 告警 {{ date(a.notified_at) }}
        <template v-if="a.recovered_at">· 恢复 {{ date(a.recovered_at) }}</template>
      </small>
    </div>
  </details>
</template>
<style scoped>
.alerts {
  margin-bottom: 1rem;
  overflow-wrap: anywhere;
}
.alerts.alert {
  background: #fff4df;
  color: #864600;
}
</style>
