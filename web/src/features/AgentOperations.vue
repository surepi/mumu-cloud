<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, useAction, useData } from '../api'
import type { Host } from '../api/types'
import { date, states } from '../shared/format'
import Modal from '../shared/Modal.vue'
const props = defineProps<{ host: Host }>()
defineEmits(['close'])
interface Settings {
  revision: number
  parallel: number
  size: number
  fps: number
  kbps: number
  recovery: boolean
}
interface Overview {
  streams: { vm_index: string; state: string; capture_state: string }[]
  desired: Settings | null
  effective: Settings | null
  rejected: number | null
  last_seen: string | null
  events: { id: number; occurred: string; vm_index: string; code: string }[]
}
const captures: Record<string, string> = {
  idle: '空闲',
  waiting: '等待采集',
  error: '采集异常',
  capturing: '采集中',
}
const events: Record<string, string> = {
  started: 'Agent 启动',
  sync_failed: '心跳失败',
  sync_restored: '心跳恢复',
  scan_failed: '读取清单失败',
  scan_restored: '清单恢复',
  settings_applied: '采集配置已应用',
  settings_rejected: '配置校验失败，保留原参数',
  adb_retry: '尝试恢复 ADB 服务',
  adb_limit: 'ADB 服务重试已达上限',
  adb_restored: 'ADB 服务恢复',
  device_retry: '尝试连接实例',
  device_limit: '实例重试已达上限',
  device_restored: '实例连接就绪',
  stream_start: '启动视频采集',
  rental_name_verified: 'MuMu 实例名称已核对',
  rental_name_failed: 'MuMu 实例名称同步失败',
  stream_ready: '视频关键帧已发送',
  stream_ended: '预览任务已结束',
  stream_error: '视频采集异常',
  stream_limit: '已暂停视频重试',
  stream_restored: '视频恢复',
}
const base = '/admin/hosts/' + props.host.id
const hours = ref(24),
  index = ref(''),
  form = ref<Settings>()
const { busy, run } = useAction()
const { data, error, refresh } = useData((signal) =>
  api<Overview>(
    base + '/operations?hours=' + hours.value + '&index=' + encodeURIComponent(index.value),
    'GET',
    undefined,
    signal,
  ),
)
watch([hours, index], () => void refresh())
function describe(p: Settings) {
  return (
    '版本 ' +
    p.revision +
    ' · 并发 ' +
    p.parallel +
    ' · 长边 ' +
    p.size +
    ' px · ' +
    p.fps +
    ' fps · ' +
    p.kbps +
    ' kbps · 自动恢复' +
    (p.recovery ? '开启' : '关闭')
  )
}
function save() {
  if (!form.value || !confirm('确认向 ' + props.host.name + ' 下发配置？已有视频保持原画质。')) return
  void run(async () => {
    await api(base + '/settings', 'PUT', form.value)
    form.value = undefined
    await refresh()
  }, '配置已下发，等待心跳确认')
}
</script>
<template>
  <Modal :title="host.name + ' · Agent 运维'" :busy="busy" @close="$emit('close')">
    <p v-if="error" class="alert error">{{ error }}</p>
    <template v-if="data">
      <small>最后心跳 {{ date(data.last_seen) }}</small>
      <template v-if="data.effective">
        <p>实际 {{ describe(data.effective) }}</p>
        <p v-if="data.desired">期望 {{ describe(data.desired) }}</p>
        <p v-if="data.desired && data.rejected === data.desired.revision" class="alert error">
          配置超出允许范围，Agent 已保留原配置。
        </p>
        <p v-else-if="data.desired && data.desired.revision !== data.effective.revision">等待 Agent 确认</p>
        <button v-if="!form" class="bordered" @click="form = { ...(data.desired ?? data.effective) }">
          调整采集参数
        </button>
        <form v-else class="stack" @submit.prevent="save">
          <label>
            最大并发
            <input v-model.number="form.parallel" required type="number" min="1" max="32" />
          </label>
          <label>
            长边（像素）
            <input v-model.number="form.size" required type="number" min="320" max="1920" />
          </label>
          <label>
            帧率
            <input v-model.number="form.fps" required type="number" min="5" max="60" />
          </label>
          <label>
            码率（kbps）
            <input v-model.number="form.kbps" required type="number" min="256" max="12000" />
          </label>
          <label>
            ADB 和视频自动恢复
            <select v-model="form.recovery">
              <option :value="true">开启</option>
              <option :value="false">关闭</option>
            </select>
          </label>
          <div class="actions">
            <button class="primary" :disabled="busy">下发配置</button>
            <button type="button" @click="form = undefined">取消</button>
          </div>
        </form>
      </template>
      <p v-else>需使用支持远程运维的 Windows Agent 0.8.0 或更高版本。</p>
      <h3>最近事件</h3>
      <div class="actions">
        <input
          placeholder="全部实例"
          aria-label="实例编号"
          v-model="index"
          maxlength="32"
          inputmode="numeric"
        />
        <select aria-label="时间范围" v-model="hours">
          <option v-for="h in [1, 24, 168, 720]" :key="h" :value="h">最近 {{ h }} 小时</option>
        </select>
      </div>
      <details>
        <summary>最近心跳中的实例和采集状态</summary>
        <div v-for="d in data.streams" :key="d.vm_index" class="grant">
          #{{ d.vm_index }} · {{ states[d.state] }} · {{ captures[d.capture_state] }}
        </div>
      </details>
      <p v-if="!data.events.length">当前范围内暂无事件</p>
      <div v-for="e in data.events" :key="e.id" class="grant">
        <small>{{ date(e.occurred) }} · {{ e.vm_index ? '#' + e.vm_index : '主机' }}</small>
        {{ events[e.code] ?? e.code }}
      </div>
    </template>
  </Modal>
</template>
