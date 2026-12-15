import { test, expect } from 'vitest'
import { money, stats, templates, fault, phoneTitle, rentalLabel, stockState } from '../src/shared/format'
import { point, gestureInput } from '../src/features/preview/point'
import { annexBCodec } from '../src/features/preview/video'
import type { Stock, Host } from '../src/api/types'
const h = { id: 'a', online: true, discovery_ok: true, ops: { templates: ['clone-0-123', 'base'] } } as Host
const phone = { host_id: 'a', state: 'available', ready: true, device_state: 'ready' } as Stock
test('stock excludes reserved, retired and other hosts', () => {
  expect(
    stats(
      [phone, { ...phone, reserved: true }, { ...phone, host_id: 'b' }, { ...phone, state: 'retired' }],
      h,
    ),
  ).toEqual([1, 0, 0, 0])
  expect(templates(h)).toEqual(['base'])
})
test('normal shutdown does not count as an ADB incident', () => {
  const d = { ...phone, fault_at: '2026-12-14', fault_kind: 'adb_server' }
  expect(fault(d, h)).toContain('5037')
  expect(fault({ ...d, device_state: 'stopped' }, h)).toBe('')
  expect(fault({ ...d, recovered_at: '2026-12-15' }, h)).toBe('')
})
test('portrait letterbox and clamped swipe', () => {
  const box = { width: 400, height: 400, left: 0, top: 0 }
  expect(point(box, 100, 200, { clientX: 80, clientY: 40 })).toBe(null)
  expect(point(box, 100, 200, { clientX: 200, clientY: 200 })).toMatchObject({ x: 50, y: 100 })
  expect(point(box, 100, 200, { clientX: 400, clientY: 450 }, true)).toMatchObject({ x: 99, y: 199 })
})
test('codec and cents', () => {
  expect(annexBCodec(new Uint8Array([0, 0, 0, 1, 103, 66, 0, 31]))).toBe('avc1.42001f')
  expect(money(1990)).toBe('¥19.90')
})
test('long press, swipe and rotation respect the current video dimensions', () => {
  const box = { width: 400, height: 400, left: 20, top: 30 }
  const start = point(box, 200, 100, { clientX: 320, clientY: 230 })!
  expect(start).toEqual({ width: 200, height: 100, x: 150, y: 50 })
  expect(point(box, 200, 100, { clientX: 320, clientY: 80 })).toBeNull()
  expect(gestureInput(start, start, 549, true)?.kind).toBe('tap')
  expect(gestureInput(start, start, 550, true)?.kind).toBe('long_press')
  expect(gestureInput(start, start, 800, false)?.kind).toBe('tap')
  expect(gestureInput(start, { ...start, x: 100 }, 800, true)?.kind).toBe('swipe')
  expect(gestureInput(start, { ...start, width: 100, height: 200 }, 800, true)).toBeNull()
})

test('device names and rental status are independent of power state', () => {
  expect(phoneTitle('0', 'MuMu安卓设备')).toBe('云手机 #0')
  expect(phoneTitle('2', 'MuMu安卓设备-2')).toBe('云手机 #2')
  expect(phoneTitle('2', '办公手机')).toBe('云手机 #2 · 办公手机')
  const card = { state: 'available', ready: true, reserved: false, expired: false, reminder_days: 0 as const }
  expect(rentalLabel(card)).toBe('空闲 · 可出租')
  expect(rentalLabel({ ...card, ready: false })).toBe('空闲 · 暂不可出租')
  expect(rentalLabel({ ...card, state: 'unlisted' })).toBe('未上架')
  expect(rentalLabel({ ...card, state: 'cleaning' })).toBe('待清理')
  const reserved = { ...card, state: 'leased', ready: false, reserved: true, ends_at: '2027-01-13' }
  expect(rentalLabel(reserved)).toBe('已出租')
  expect(rentalLabel({ ...reserved, expired: true })).toBe('模板专用')
  expect(rentalLabel({ ...card, state: 'cleaning', reserved: true })).toBe('模板专用')
})

test('reserved templates are separate from cleanup while existing leases remain leased', () => {
  const template = { ...phone, state: 'cleaning', reserved: true, rental_id: null }
  const cleaning = { ...template, reserved: false }
  const leased = { ...template, state: 'leased', rental_id: 'current' }
  expect([template, cleaning, leased].map(stockState)).toEqual(['template', 'cleaning', 'leased'])
  expect(stats([template, cleaning, leased], h)).toEqual([0, 1, 1, 0])
})
