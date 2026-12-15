import { defineStore } from 'pinia'
import { ref, shallowRef, onMounted, onUnmounted } from 'vue'
import type { Session } from './types'
export const useAuth = defineStore('session', () => {
  const user = ref<Session | null>(null)
  return { user }
})
export class HttpError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message)
  }
}
export async function request(path: string, method = 'GET', body?: unknown, signal?: AbortSignal) {
  const auth = useAuth(),
    user = auth.user
  const headers = new Headers()
  if (body !== undefined) headers.set('Content-Type', 'application/json')
  if (method !== 'GET' && user) headers.set('X-CSRF-Token', user.csrf)
  const r = await fetch('/api/v1' + path, {
    method,
    headers,
    credentials: 'same-origin',
    cache: 'no-store',
    signal: signal ?? AbortSignal.timeout(15000),
    keepalive: method === 'DELETE',
    body: JSON.stringify(body),
  })
  if (!r.ok) {
    if (r.status === 401 && auth.user === user) auth.user = null
    const data = await r.json().catch(() => null)
    throw new HttpError(
      r.status,
      data?.detail ||
        (
          {
            401: '登录已失效，请重新登录',
            403: '没有操作权限',
            404: '资源不可用',
            409: '状态已变化，请刷新',
            422: '请检查输入内容',
          } as Record<number, string>
        )[r.status] ||
        '请求失败，请稍后重试',
    )
  }
  return r
}
export async function api<T = void>(
  path: string,
  method = 'GET',
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const r = await request(path, method, body, signal)
  const raw = await r.text()
  return (raw ? JSON.parse(raw) : undefined) as T
}
export const notice = ref(''),
  failed = ref(false)
let timer = 0
export function notify(value: string, error = false) {
  clearTimeout(timer)
  notice.value = value
  failed.value = error
  timer = window.setTimeout(() => {
    notice.value = ''
  }, 5500)
}
export function message(e: unknown) {
  return e instanceof HttpError ? e.message : '连接失败或请求超时，请刷新核对结果'
}
export function useAction() {
  const busy = ref(false)
  async function run(fn: () => Promise<unknown>, success = '') {
    if (busy.value) return
    busy.value = true
    try {
      await fn()
      if (success) notify(success)
    } catch (e) {
      notify(message(e), true)
    } finally {
      busy.value = false
    }
  }
  return { busy, run }
}
export function useData<T>(load: (signal: AbortSignal) => Promise<T>, poll = true) {
  const data = shallowRef<T>(),
    error = ref(''),
    pending = ref(false)
  let current: AbortController | undefined,
    interval = 0,
    dead = false
  async function refresh() {
    if (dead) return
    current?.abort()
    const controller = (current = new AbortController())
    pending.value = true
    try {
      const value = await load(AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]))
      if (!controller.signal.aborted) {
        data.value = value
        error.value = ''
      }
    } catch (e) {
      if (!controller.signal.aborted) error.value = message(e)
    } finally {
      if (!controller.signal.aborted) pending.value = false
    }
  }
  function visible() {
    if (!document.hidden && !pending.value) void refresh()
  }
  onMounted(() => {
    void refresh()
    if (poll) interval = window.setInterval(visible, 5000)
    document.addEventListener('visibilitychange', visible)
  })
  onUnmounted(() => {
    dead = true
    current?.abort()
    clearInterval(interval)
    document.removeEventListener('visibilitychange', visible)
  })
  return { data, error, pending, refresh }
}
