import type { Host, Stock, CardRental } from '../api/types'
export function date(v?: string | number | null) {
  return v ? new Date(typeof v === 'number' ? v * 1000 : v).toLocaleString('sv-SE', { hour12: false }) : '—'
}
export function money(cents: number) {
  return '¥' + (cents / 100).toFixed(2)
}
export const states: Record<string, string> = {
  ready: '可用',
  stopped: '已关机',
  starting: '启动中',
  missing: '未发现',
  unknown: '未知',
}
export const jobs: Record<string, string> = {
  queued: '排队中',
  running: '执行中',
  failed: '失败',
  succeeded: '成功',
  uncertain: '待核实',
  restart: '重启',
  shutdown: '关机',
  launch: '启动',
  provision: '模板交付',
}
export const active = (s?: string) => s === 'queued' || s === 'running'
export const faultKinds: Record<string, string> = {
  adb_server: '主机 ADB 5037 异常',
  adb_device: '实例 ADB 异常',
  capture: '画面采集失败',
  unknown: '状态未知',
}
export function fault(d: Stock, h?: Host) {
  if (d.state === 'retired') return ''
  if (!h?.online) return '主机离线'
  if (!h.discovery_ok) return '主机扫描失败'
  if (['stopped', 'starting'].includes(d.device_state)) return ''
  if (d.device_state === 'missing') return '未发现实例'
  if (d.fault_at && !d.recovered_at) return faultKinds[d.fault_kind] || '异常'
  return d.device_state === 'unknown' ? '状态未知' : ''
}
export function templates(h?: Host) {
  return (h?.ops.templates ?? []).filter((t) => !t.startsWith('clone-0-') || h?.template_ready)
}
export const templateName = (t: string) => (t.startsWith('clone-0-') ? '0 号模板' : t)
export function stockState(d: Stock) {
  return d.reserved && !d.rental_id ? 'template' : d.state
}
export function stats(list: Stock[], host: Host) {
  const stock = list.filter((x) => x.host_id === host.id)
  return [
    stock.filter((x) => x.state === 'available' && x.ready && !x.reserved).length,
    stock.filter((x) => x.state === 'leased').length,
    stock.filter((x) => x.state === 'cleaning' && !x.reserved).length,
    stock.filter((x) => fault(x, host)).length,
  ]
}

export function phoneTitle(index: string, name: string) {
  const title = '云手机 #' + index
  return !name || name.trim() === 'MuMu安卓设备' || name.trim() === 'MuMu安卓设备-' + index
    ? title
    : title + ' · ' + name
}

export function rentalLabel(r: CardRental) {
  if (r.reserved && (!r.ends_at || r.expired)) return '模板专用'
  if (r.state === 'leased') return r.expired ? '已到期 · 待回收' : '已出租'
  if (r.state === 'available') return r.ready ? '空闲 · 可出租' : '空闲 · 暂不可出租'
  if (r.state === 'cleaning') return '待清理'
  if (r.state === 'retired') return '已退役'
  return '未上架'
}
