import { test, expect } from 'vitest'
import { money, stats, templates, fault } from '../src/shared/format'
import { point } from '../src/features/preview/point'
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
