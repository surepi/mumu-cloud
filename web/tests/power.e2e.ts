import { test, expect } from '@playwright/test'

test('power results are transient, with history in device details', async ({ page }) => {
  const device = {
    id: 'one',
    host_name: 'Windows',
    vm_index: '3',
    name: '测试实例',
    host_online: true,
    discovery_ok: true,
    power_control: true,
    state: 'ready',
    power_action: 'launch',
    power_status: 'succeeded',
    power_detail: 'Android 已启动',
  }
  await page.route('**/api/v1/**', (route) => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/session'))
      return route.fulfill({ json: { username: 'tester', role: 'admin', csrf: 'test' } })
    if (path.endsWith('/admin/alerts')) return route.fulfill({ json: { items: [], backup: null } })
    if (path.endsWith('/instances')) return route.fulfill({ json: { items: [device], total: 1, hosts: [] } })
    if (path.endsWith('/power')) {
      Object.assign(device, { power_action: 'restart', power_status: 'running', power_detail: '' })
      return route.fulfill({ json: {} })
    }
    return route.abort()
  })
  await page.goto('/#/admin/instances')
  const details = page.getByText('设备详情')
  await expect(details).toBeVisible()
  const toast = page.locator('.toast')
  await expect(toast).toBeHidden()
  await expect(page.getByText(/Android 已启动/)).toBeHidden()
  await details.click()
  await expect(page.getByText(/Android 已启动/)).toBeVisible()
  await details.click()
  page.on('dialog', (dialog) => dialog.accept())
  await page.getByRole('button', { name: '重启' }).click()
  await expect(page.getByText(/重启 · 执行中/)).toBeVisible()
  device.power_status = 'succeeded'
  const refresh = page.getByRole('button', { name: '刷新' })
  await refresh.click()
  await expect(toast).toContainText('#3 重启成功')
  await expect(toast).toBeHidden({ timeout: 8000 })
  await refresh.click()
  await expect(refresh).toBeEnabled()
  await expect(toast).toBeHidden()
  await page.reload()
  await expect(details).toBeVisible()
  await expect(toast).toBeHidden()
  device.power_status = 'failed'
  device.power_detail = '启动超时'
  await refresh.click()
  await expect(page.getByText(/重启 · 失败 启动超时/)).toBeVisible()
})
