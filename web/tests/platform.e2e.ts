import { test, expect, type Page } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import WebSocket from 'ws'
const password = process.env.TEST_ADMIN_PASSWORD!
const name = process.env.TEST_ADMIN_NAME || 'webtester'
async function login(page: Page, user: string) {
  await page.goto('/')
  await page.getByPlaceholder('请输入账号').fill(user)
  await page.getByPlaceholder('请输入密码').fill(password)
  await page.getByRole('button', { name: '登录', exact: true }).click()
}
test('isolated Go server: three roles, video, revocation and monthly order', async ({
  page,
  request,
  browser,
}) => {
  if (!password) throw Error('Set TEST_ADMIN_PASSWORD for the disposable local database')
  const errors: string[] = []
  function observe(p: Page) {
    p.on('pageerror', (e) => {
      console.log('page error', e.message)
      errors.push(e.message)
    })
    p.on('console', (m) => {
      if (m.text().includes('Content Security Policy')) errors.push(m.text())
    })
    p.on('dialog', (dialog) => dialog.accept())
  }
  observe(page)
  await page.goto('/')
  await expect(page.getByText('登录控制台')).toBeVisible()
  await page.screenshot({ path: 'test-results/login.png' })
  const id = randomUUID().slice(0, 8)
  const tenant = 'tenant-' + id,
    viewer = 'viewer-' + id
  const auth = await request.post('/api/v1/login', { data: { username: name, password } })
  expect(auth.ok()).toBeTruthy()
  const headers = { 'X-CSRF-Token': (await auth.json()).csrf }
  async function post(path: string, data: object = {}) {
    const r = await request.post('/api/v1' + path, { headers, data })
    expect(r.ok(), path + ' ' + r.status()).toBeTruthy()
    return r
  }
  for (const [role, username] of [
    ['tenant', tenant],
    ['viewer', viewer],
  ])
    await post('/admin/users', { username, password, role })
  const host = await (await post('/admin/hosts', { name: 'Windows · ' + id })).json()
  const agent = { Authorization: 'Bearer ' + host.token }
  const report = {
    run_id: randomUUID().replaceAll('-', ''),
    version: 'go-0.7.1',
    manual_update: true,
    video: true,
    input_control: true,
    host_ops: {
      auto_discover: true,
      metrics: { cpu_percent: 18, memory_used: 53, memory_total: 100, disk_used: 79, disk_total: 100 },
    },
    instances: Array.from({ length: 6 }, (_, i) => ({
      local_id: 'win-' + i,
      vm_index: String(i),
      name: 'MuMu 云手机 ' + i,
      state: i === 5 ? 'stopped' : 'ready',
    })),
  }
  async function sync() {
    const r = await request.post('/agent/v1/sync', { headers: agent, data: report })
    expect(r.ok()).toBeTruthy()
    return (await r.json()).tasks
  }
  await sync()
  const listing = (await (await request.get('/api/v1/instances?host=' + host.id)).json()).items
  const phone = listing[0],
    stock = listing[1]
  const account = (await (await request.get('/api/v1/admin/users')).json()).find(
    (u: { username: string }) => u.username === viewer,
  )
  const grant = '/api/v1/admin/users/' + account.id + '/grants/' + phone.id
  expect((await request.put(grant, { headers })).ok()).toBeTruthy()
  const pool = '/admin/rental-pool/' + stock.id
  await post(pool + '/enroll')
  await post(pool + '/confirm-cleanup', { cleaned: true })
  await post('/admin/plans', { cents: 1980, instructions: '仅用于隔离测试' })
  await login(page, name)
  await expect(page.getByRole('heading', { name: '主机管理' })).toBeVisible()
  await expect(page.getByText(host.name, { exact: true })).toBeVisible()
  await page.screenshot({ path: 'test-results/hosts.png' })
  await page.getByText('账号与授权', { exact: true }).click()
  await expect(page.getByText(viewer, { exact: true })).toBeVisible()
  await page.getByText('库存与租约', { exact: true }).click()
  await expect(page.getByRole('button', { name: '发出租约' })).toBeVisible()
  const vc = await browser.newContext()
  const a = await vc.newPage()
  observe(a)
  await login(a, viewer)
  await expect(a.getByText('共 1 台')).toBeVisible()
  await a.goto('/#/admin/users')
  await expect(a).toHaveURL(/watch/)
  const b = await vc.newPage()
  observe(b)
  await b.goto('/')
  for (const p of [a, b]) {
    await p.getByText('实时预览').click()
    await expect(p.locator('.preview')).toBeVisible()
  }
  await expect.poll(async () => (await sync()).length).toBe(1)
  const task = (await sync())[0]
  const ws = new WebSocket('ws://127.0.0.1:18761/agent/v1/instances/win-0/video', {
    headers: { ...agent, 'X-Capture-Task': task.id },
  })
  await new Promise((res, rej) => {
    ws.once('open', res)
    ws.once('error', rej)
  })
  const frame = execFileSync('ffmpeg', [
    '-loglevel',
    'error',
    '-f',
    'lavfi',
    '-i',
    'color=blue:s=96x160',
    '-frames:v',
    '1',
    '-c:v',
    'libx264',
    '-profile:v',
    'baseline',
    '-f',
    'h264',
    'pipe:1',
  ])
  const offset = frame.indexOf(Buffer.from([0, 0, 1, 6]))
  expect(offset).toBeGreaterThan(0)
  function packet(flags: number, data: Buffer) {
    const header = Buffer.alloc(12)
    header[0] = flags
    header.writeUInt32BE(data.length, 8)
    ws.send(Buffer.concat([header, data]))
  }
  packet(128, frame.subarray(0, offset))
  for (let i = 0; i < 6; i++) packet(64, frame.subarray(offset))
  for (const p of [a, b]) await expect(p.locator('canvas')).toBeVisible({ timeout: 7000 })
  await expect(a.getByPlaceholder('输入文字')).toHaveCount(0)
  await page.getByRole('link', { name: '实例管理' }).click()
  await page.getByLabel('主机', { exact: true }).selectOption(host.id)
  await page.locator('.phone').filter({ hasText: host.name }).first().getByText('实时预览').click()
  await expect(page.locator('canvas')).toBeVisible()
  const input = new Promise<string>((resolve) => ws.once('message', (msg) => resolve(msg.toString())))
  await page.locator('canvas').click()
  expect(JSON.parse(await input).kind).toBe('tap')
  await page.getByLabel('关闭预览').click()
  await a.getByLabel('关闭预览').click()
  expect((await sync())[0].id).toBe(task.id)
  await expect(b.locator('canvas')).toBeVisible()
  await request.delete(grant, { headers })
  await expect(b.locator('.preview')).toHaveCount(0, { timeout: 9500 })
  expect(await sync()).toHaveLength(0)
  ws.close()
  await vc.close()
  const mobile = await browser.newPage({ viewport: { width: 390, height: 844 } })
  observe(mobile)
  await login(mobile, tenant)
  await expect(mobile.getByText('购买月卡')).toBeVisible()
  await mobile.getByText('购买月卡').click()
  await sync()
  await mobile.getByText('提交订单').click()
  await expect(mobile.getByText('待确认收款')).toBeVisible()
  await page.getByText('月卡与收款', { exact: true }).click()
  const row = page.locator('.orderRow').filter({ hasText: tenant })
  await row.getByText('确认到账').click()
  await page.getByLabel('唯一交易流水号').fill('test-' + id)
  await page.getByText('确认开通').click()
  await expect(row.getByText('已开通')).toBeVisible()
  await mobile.getByText('我的云手机', { exact: true }).click()
  await expect(mobile.getByText('进入云手机')).toBeVisible()
  expect(await mobile.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  await mobile.screenshot({ path: 'test-results/mobile.png' })
  await mobile.reload()
  await expect(mobile.getByText('进入云手机')).toBeVisible()
  await mobile.getByText('续费月卡').click()
  await expect(mobile.getByLabel('购买或续费')).not.toHaveValue('')
  await mobile.getByRole('button', { name: '退出登录', exact: true }).click()
  await expect(mobile.getByText('登录控制台')).toBeVisible()
  await mobile.close()
  expect(errors).toEqual([])
})

test('two hosts, repeated indices and 100 devices on mobile', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const hosts = [
    { id: 'first', name: '主机甲' },
    { id: 'second', name: '主机乙' },
  ]
  const devices = Array.from({ length: 100 }, (_, i) => ({
    name: '手机 ' + (i % 50),
    id: 'item' + i,
    host_id: hosts[Math.floor(i / 50)].id,
    host_name: hosts[Math.floor(i / 50)].name,
    vm_index: String(i % 50),
    state: 'ready',
    discovery_ok: true,
    host_online: true,
  }))
  await page.route('**/api/v1/session', (r) =>
    r.fulfill({ json: { username: 'test', role: 'admin', csrf: 'test' } }),
  )
  await page.route('**/api/v1/instances?*', (r) => {
    const q = new URL(r.request().url()).searchParams
    const list = devices.filter(
      (d) =>
        (!q.get('host') || q.get('host') === d.host_id) && (!q.get('state') || q.get('state') === d.state),
    )
    const start = (Number(q.get('page')) - 1) * 24
    return r.fulfill({ json: { items: list.slice(start, start + 24), total: list.length, hosts } })
  })
  await page.goto('/#/admin/instances')
  await expect(page.locator('.phone')).toHaveCount(24)
  await expect(page.getByText('共 100 台')).toBeVisible()
  await page.getByText('下一页').click()
  await expect(page.locator('.phone').first()).toContainText('手机 24')
  await page.getByLabel('主机', { exact: true }).selectOption('second')
  await expect(page.locator('.phone').first()).toContainText('主机乙')
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  await page.getByLabel('实例状态').selectOption('stopped')
  await expect(page.getByText('没有匹配的实例')).toBeVisible()
})
