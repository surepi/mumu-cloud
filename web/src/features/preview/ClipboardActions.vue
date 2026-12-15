<script setup lang="ts">
import { ref, onBeforeUnmount } from 'vue'
import { ClipboardCopy, ClipboardPaste } from 'lucide-vue-next'
import { api, HttpError, notify, useAuth } from '../../api'

const props = defineProps<{ preview: string; index: string }>()
const auth = useAuth()
const pending = ref<'get' | 'set'>()
let active: AbortController | undefined
onBeforeUnmount(() => active?.abort())

async function transfer(direction: 'get' | 'set') {
  if (
    pending.value ||
    !props.preview ||
    document.hidden ||
    (auth.user?.role !== 'admin' && auth.user?.role !== 'tenant')
  )
    return
  const account = auth.user
  const session = props.preview
  const clip = navigator.clipboard
  if (!clip || typeof (direction === 'get' ? clip.writeText : clip.readText) !== 'function') {
    notify('当前浏览器不支持剪贴板，请使用 HTTPS 和新版浏览器', true)
    return
  }
  const controller = new AbortController()
  active = controller
  pending.value = direction
  const current = () =>
    !controller.signal.aborted && account === auth.user && session === props.preview && !document.hidden
  const path = '/previews/' + session + '/clipboard'
  const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(7000)])
  const label = '#' + props.index + ' · '
  let local = false
  try {
    if (direction === 'set') {
      local = true
      const text = await clip.readText()
      if (!current()) return
      if (!text || text.includes('\0') || new TextEncoder().encode(text).length > 16384) {
        notify('请先复制非空纯文本，最多 16 KiB', true)
        return
      }
      local = false
      await api(path, 'POST', { kind: 'clipboard_set', text }, signal)
      if (current()) notify(label + '已复制到云手机，请在目标位置粘贴')
    } else {
      const result = await api<{ text: string }>(path, 'POST', { kind: 'clipboard_get' }, signal)
      if (!current()) return
      local = true
      await clip.writeText(result.text)
      if (current()) notify(label + '已复制到本机剪贴板')
    }
  } catch (e) {
    if (current())
      notify(
        label +
          (e instanceof HttpError
            ? e.message
            : local
              ? '请允许浏览器访问剪贴板并保持页面聚焦'
              : '传输未确认，请检查连接和设备状态'),
        true,
      )
  } finally {
    pending.value = undefined
    active = undefined
  }
}
</script>
<template>
  <div class="controls" role="group" aria-label="剪贴板">
    <button
      type="button"
      :disabled="!!pending"
      title="读取本机剪贴板并覆盖云手机剪贴板"
      @click="transfer('set')"
    >
      <ClipboardPaste />
      {{ pending === 'set' ? '发送中…' : '本机 → 云手机' }}
    </button>
    <button
      type="button"
      :disabled="!!pending"
      title="读取云手机剪贴板并覆盖本机剪贴板"
      @click="transfer('get')"
    >
      <ClipboardCopy />
      {{ pending === 'get' ? '读取中…' : '云手机 → 本机' }}
    </button>
  </div>
</template>
<style scoped>
.controls {
  flex-wrap: wrap;
}
button {
  flex: 1;
  white-space: nowrap;
  font-size: 13px;
  padding: 6px;
}
</style>
