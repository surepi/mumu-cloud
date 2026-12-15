import { test, expect } from '@playwright/test'
import { randomUUID } from 'node:crypto'
test('tenant profile, recycling, permissions and quick lease', async ({ page, context }) => {
  const password = process.env.TEST_ADMIN_PASSWORD!
  if (!password) throw Error('Disposable database required')
  const username = 'demo-' + randomUUID().slice(0, 8)
  const request = context.request
  const login = await request.post('/api/v1/login', {
    data: { username: process.env.TEST_ADMIN_NAME || 'webtester', password },
  })
  const headers = { 'X-CSRF-Token': (await login.json()).csrf }
  const host = await (await request.post('/api/v1/admin/hosts', { headers, data: { name: username } })).json()
  const sync = await request.post('/agent/v1/sync', {
    headers: { Authorization: 'Bearer ' + host.token },
    data: {
      run_id: randomUUID().replaceAll('-', ''),
      version: 'go-0.8.4',
      video: true,
      instances: [{ local_id: 'win-8', vm_index: '8', name: '模拟设备', state: 'ready' }],
    },
  })
  expect(sync.ok()).toBeTruthy()
  const device = (await (await request.get('/api/v1/instances?host=' + host.id)).json()).items[0]
  for (const action of ['enroll', 'confirm-cleanup'])
    expect(
      (
        await request.post('/api/v1/admin/rental-pool/' + device.id + '/' + action, {
          headers,
          data: action === 'enroll' ? {} : { cleaned: true },
        })
      ).ok(),
    ).toBeTruthy()
  page.on('dialog', (d) => d.accept())
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.goto('/#/admin/users')
  const dialog = page.getByRole('dialog'),
    row = page.locator('tbody tr').filter({ hasText: username })
  await page.getByText('新建租户').click()
  await dialog.getByLabel('用户名').fill(username)
  await dialog.getByLabel('客户昵称').fill('测试昵称')
  await dialog.getByLabel('联系方式').fill('test-contact')
  await dialog.getByLabel('内部备注').fill('回归备注')
  await dialog.getByText('确认创建').click()
  await expect(dialog.locator('code')).toHaveText(/^.{20}$/)
  await dialog.getByText('复制登录信息').click()
  await expect(dialog.getByText('已复制登录信息')).toBeVisible()
  await dialog.getByText('完成').click()
  await row.getByText('编辑').click()
  await dialog.getByLabel('用户名').fill(username + '-new')
  await dialog.getByText('保存修改').click()
  await expect(row).toContainText(username + '-new')
  await page.getByLabel('搜索租户').fill('回归备注')
  await expect(row).toContainText('测试昵称')
  await row.getByText('租户详情').click()
  await expect(dialog).toContainText('test-contact')
  await dialog.getByLabel('关闭', { exact: true }).click()
  await row.getByText('删除', { exact: true }).click()
  await expect(row).toHaveCount(0)
  await page.getByLabel('租户筛选').selectOption('deleted')
  await row.getByText('恢复').click()
  await expect(row).toHaveCount(0)
  await page.getByLabel('租户筛选').selectOption('')
  await expect(row.getByRole('switch')).toBeDisabled()
  await row.getByText('启用', { exact: true }).click()
  await row.getByText('发租', { exact: true }).click()
  await dialog.getByRole('combobox').selectOption(device.id)
  await dialog.getByText('确认发租').click()
  await expect(row).toContainText('#8')
  await expect(row.getByText('删除', { exact: true })).toBeDisabled()
  for (const width of [1440, 390, 320]) {
    await page.setViewportSize({ width, height: 850 })
    await expect
      .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
      .toBeLessThanOrEqual(width)
    await page.screenshot({ path: 'test-results/tenants-' + width + '.png', fullPage: true })
  }
})
