import { test, expect } from '@playwright/test'

test('template is separate from cleanup and host searches preserve the registered alias', async ({
  page,
}) => {
  const host = {
    id: 'host-123',
    name: 'WIN-01',
    alias: '原登记名称',
    online: true,
    discovery_ok: true,
    ops: { templates: [] },
  }
  const pool = [0, 1, 2].map((i) => ({
    id: 'phone' + i,
    name: '手机' + i,
    vm_index: String(i),
    host_id: host.id,
    host_name: host.name,
    reserved: i === 0,
    state: i === 2 ? 'available' : 'cleaning',
    ready: i === 2,
    device_state: 'ready',
    rental_id: null,
  }))
  const responses: Record<string, unknown> = {
    '/session': { username: 'operator', role: 'admin', csrf: 'test' },
    '/admin/alerts': { items: [], backup: null },
    '/admin/hosts': [host],
    '/admin/rental-pool': pool,
    '/admin/users': [],
  }
  await page.route('**/api/v1/**', (route) => {
    const path = new URL(route.request().url()).pathname.slice('/api/v1'.length)
    return path in responses ? route.fulfill({ json: responses[path] }) : route.abort()
  })
  await page.goto('/#/admin/rentals')
  const rows = page.locator('.rentals tbody tr')
  await expect(rows).toHaveCount(3)
  const filter = page.getByLabel('库存状态', { exact: true })
  await filter.selectOption('cleaning')
  await expect(rows).toHaveCount(1)
  await expect(rows).toContainText('手机1')
  await filter.selectOption('template')
  await expect(rows).toHaveCount(1)
  await expect(rows).toContainText('手机0')
  await expect(rows).toContainText('模板专用')
  await expect(rows.getByRole('button')).toHaveCount(0)
  const search = page.getByLabel('搜索', { exact: true })
  for (const q of [host.alias, host.name, host.id]) {
    await search.fill(q)
    await expect(rows).toHaveCount(1)
    await expect(rows).toContainText(host.name)
  }
  await search.fill('another-host')
  await expect(rows).toHaveCount(0)
})
