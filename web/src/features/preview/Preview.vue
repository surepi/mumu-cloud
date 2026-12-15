<script setup lang="ts">
import { computed, ref, onMounted, onBeforeUnmount } from 'vue'
import {
  Maximize,
  Minimize,
  X,
  House,
  CornerDownLeft,
  Send,
  Camera,
  PanelsTopLeft,
  Volume1,
  Volume2,
  RotateCw,
} from 'lucide-vue-next'
import { useAuth, api, request, HttpError, useAction, notify } from '../../api'
import { phoneTitle } from '../../shared/format'
import type { Device } from '../../api/types'
import { openLivePreview } from './video'
import ClipboardActions from './ClipboardActions.vue'
import { point, gestureInput } from './point'
const props = defineProps<{ device: Device }>()
const auth = useAuth()
const admin = computed(() => auth.user?.role === 'admin')
const canControl = computed(() => (admin.value || auth.user?.role === 'tenant') && props.device.input_control)
const emit = defineEmits(['close'])
const canvas = ref<HTMLCanvasElement>(),
  panel = ref<HTMLElement>(),
  full = ref(false),
  live = ref(false),
  image = ref(''),
  status = ref('正在连接…'),
  text = ref('')
const { run, busy } = useAction()
let epoch = 0,
  lease = '',
  mode = '',
  renewed = 0,
  tick = 0,
  expiry = 0,
  delay = 1000,
  closed = false
let stop: (() => void) | undefined
let gesture: { id: number; started: number; at: NonNullable<ReturnType<typeof point>> } | undefined
function clearFrame() {
  clearTimeout(expiry)
  if (image.value) URL.revokeObjectURL(image.value)
  image.value = ''
}
function drop(id: string) {
  if (id) void api('/previews/' + id, 'DELETE').catch(() => {})
}
function release() {
  epoch++
  clearTimeout(tick)
  clearFrame()
  stop?.()
  stop = undefined
  live.value = false
  gesture = undefined
  text.value = ''
  drop(lease)
  lease = ''
}
function retry(reason: string, permanent = false) {
  release()
  status.value = reason
  if (!permanent && !closed && !document.hidden) {
    tick = window.setTimeout(poll, delay)
    delay = Math.min(10000, delay * 2)
  }
}
async function poll() {
  if (closed || document.hidden) return
  const version = epoch
  try {
    if (!lease) {
      const info = await api<{ id: string; mode: string }>(
        '/instances/' + props.device.id + '/previews',
        'POST',
      )
      if (version !== epoch) {
        drop(info.id)
        return
      }
      lease = info.id
      mode = info.mode
      renewed = performance.now()
    }
    const path = '/previews/' + lease
    if (performance.now() - renewed >= 4800) {
      await api(path, 'PUT')
      if (version !== epoch) return
      renewed = performance.now()
    }
    if (mode !== 'video') {
      const start = performance.now()
      const r = await request(path + '/frame')
      if (version !== epoch) return
      if (r.headers.get('X-Preview-Mode') === 'video') mode = 'video'
      else {
        const blob = r.status === 204 ? null : await r.blob()
        if (version !== epoch) return
        clearFrame()
        const ttl = Number(r.headers.get('X-Frame-TTL-Ms')) - (performance.now() - start)
        if (blob && ttl > 0) {
          image.value = URL.createObjectURL(blob)
          expiry = window.setTimeout(clearFrame, ttl)
          delay = 1000
        }
        status.value = '等待最新画面…'
      }
    }
    if (mode === 'video' && !stop) {
      clearFrame()
      if (typeof VideoDecoder !== 'function') {
        retry('实时预览需要支持 WebCodecs 的新版 Chrome 或 Edge', true)
        return
      }
      status.value = '等待实时画面…'
      stop = openLivePreview(
        '/api/v1' + path + '/video',
        canvas.value!,
        () => {
          if (version === epoch) {
            live.value = true
            delay = 1000
          }
        },
        (reason) => {
          if (version !== epoch) return
          if (reason) {
            retry(reason, true)
            return
          }
          // The Go relay is created on the next Agent heartbeat. Keep the preview
          // alive during that gap so a subscriber exists when the Agent polls.
          stop = undefined
          live.value = false
          gesture = undefined
          status.value = '等待视频连接…'
          clearTimeout(tick)
          tick = window.setTimeout(poll, delay)
          delay = Math.min(5000, delay * 2)
        },
      )
    }
    tick = window.setTimeout(poll, 2500)
  } catch (e) {
    if (version !== epoch) return
    if (e instanceof HttpError && [401, 403, 404].includes(e.status)) {
      release()
      emit('close')
      notify('预览已结束，请检查访问权限', true)
      return
    }
    retry('连接暂不可用，正在重试…')
  }
}
function visible() {
  if (document.hidden) release()
  else if (!closed) {
    release()
    void poll()
  }
}
onMounted(() => {
  document.addEventListener('visibilitychange', visible)
  window.addEventListener('pagehide', release)
  window.addEventListener('pageshow', visible)
  void poll()
})
onBeforeUnmount(() => {
  closed = true
  release()
  document.removeEventListener('visibilitychange', visible)
  window.removeEventListener('pagehide', release)
  window.removeEventListener('pageshow', visible)
})
function send(body: { kind: string; text?: string }) {
  if (!live.value || !canControl.value || !lease || document.hidden) return
  void run(async () => {
    await api('/previews/' + lease + '/input', 'POST', body)
    if (body.kind === 'text') text.value = ''
  })
}
function down(e: PointerEvent) {
  if (!e.isPrimary || e.button !== 0 || !canControl.value) return
  const c = canvas.value!,
    at = point(c.getBoundingClientRect(), c.width, c.height, e)
  if (at) {
    gesture = { id: e.pointerId, at, started: e.timeStamp }
    c.setPointerCapture(e.pointerId)
  }
}
function up(e: PointerEvent) {
  if (gesture?.id !== e.pointerId) return
  const c = canvas.value!,
    start = gesture.at,
    duration = e.timeStamp - gesture.started,
    end = point(c.getBoundingClientRect(), c.width, c.height, e, true)
  gesture = undefined
  const input = gestureInput(start, end, duration, !!props.device.shortcuts)
  if (input) send(input)
}
function screenshot() {
  if (!admin.value || !live.value || !canvas.value || !lease || document.hidden) return
  const version = epoch
  canvas.value.toBlob((blob) => {
    if (!admin.value || version !== epoch || !live.value || document.hidden) return
    if (!blob) return notify('截图失败，请重试', true)
    const link = document.createElement('a')
    link.href = URL.createObjectURL(blob)
    link.download = 'MuMu-' + props.device.vm_index + '-' + Date.now() + '.png'
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(link.href), 30000)
  }, 'image/png')
}
const shortcuts = [
  { kind: 'recents', label: '最近任务', icon: PanelsTopLeft },
  { kind: 'volume_down', label: '降低音量', icon: Volume1 },
  { kind: 'volume_up', label: '提高音量', icon: Volume2 },
  { kind: 'rotate', label: '旋转设备屏幕', icon: RotateCw },
]
</script>
<template>
  <article class="preview" ref="panel" :class="{ full }">
    <div class="row">
      <strong>
        {{ phoneTitle(device.vm_index, device.name) }}
        <template v-if="admin">· {{ device.host_name }}</template>
      </strong>
      <div class="actions">
        <button @click="full = !full" :aria-label="full ? '退出全屏' : '全屏'">
          <Minimize v-if="full" />
          <Maximize v-else />
        </button>
        <button aria-label="关闭预览" @click="$emit('close')"><X /></button>
      </div>
    </div>
    <div class="screen">
      <canvas
        ref="canvas"
        v-show="live"
        :class="{ control: canControl }"
        :title="canControl && device.shortcuts ? '按住约半秒后松开可长按' : undefined"
        @contextmenu="canControl && $event.preventDefault()"
        @lostpointercapture="gesture = undefined"
        @pointerdown="down"
        @pointerup="up"
        @pointercancel="gesture = undefined"
      />
      <img v-if="image" :src="image" alt="实例画面" />
      <span v-if="!live && !image">{{ status }}</span>
    </div>
    <div v-if="live && (admin || canControl)" class="controls quick" role="group" aria-label="快捷操作">
      <template v-if="canControl">
        <button type="button" aria-label="返回" title="返回" @click="send({ kind: 'back' })">
          <CornerDownLeft />
        </button>
        <button type="button" aria-label="主页" title="主页" @click="send({ kind: 'home' })">
          <House />
        </button>
        <template v-if="device.shortcuts">
          <button
            v-for="item in shortcuts"
            :key="item.kind"
            type="button"
            :aria-label="item.label"
            :title="item.label"
            @click="send({ kind: item.kind })"
          >
            <component :is="item.icon" />
          </button>
        </template>
      </template>
      <button v-if="admin" type="button" aria-label="保存截图" title="保存截图到本机" @click="screenshot">
        <Camera />
      </button>
    </div>
    <ClipboardActions
      v-if="live && canControl && device.clipboard"
      :key="lease"
      :preview="lease"
      :index="device.vm_index"
    />
    <form
      v-if="live && canControl"
      class="controls"
      @submit.prevent="text.trim() && send({ kind: 'text', text })"
    >
      <input v-model="text" placeholder="输入文字" maxlength="60" autocomplete="off" />
      <button aria-label="发送" :disabled="busy">
        <Send />
      </button>
    </form>
  </article>
</template>
