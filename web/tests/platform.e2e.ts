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
test('isolated Go server: admin and read-only tenants, video, revocation and monthly order', async ({
  page,
  request,
  browser,
}) => {
  test.setTimeout(100000)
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
    reader = 'reader-' + id
  const auth = await request.post('/api/v1/login', { data: { username: name, password } })
  expect(auth.ok()).toBeTruthy()
  const headers = { 'X-CSRF-Token': (await auth.json()).csrf }
  async function post(path: string, data: object = {}) {
    const r = await request.post('/api/v1' + path, { headers, data })
    expect(r.ok(), path + ' ' + r.status()).toBeTruthy()
    return r
  }
  for (const username of [tenant, reader]) {
    const created = await (await post('/admin/users', { username, password })).json()
    expect(created.role).toBe('tenant')
  }
  const host = await (await post('/admin/hosts', { name: 'Windows · ' + id })).json()
  const agent = { Authorization: 'Bearer ' + host.token }
  const report = {
    run_id: randomUUID().replaceAll('-', ''),
    version: 'go-0.8.1',
    manual_update: true,
    video: true,
    input_control: true,
    host_ops: {
      auto_discover: true,
      shortcuts: true,
      clipboard: true,
      settings: { revision: 0, parallel: 8, size: 720, fps: 24, kbps: 2000, recovery: true },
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
    (u: { username: string }) => u.username === reader,
  )
  const firstPool = '/admin/rental-pool/' + phone.id
  await post(firstPool + '/enroll')
  await post(firstPool + '/confirm-cleanup', { cleaned: true })
  const initialLease = await (
    await post('/admin/rentals', {
      instance_id: phone.id,
      tenant_id: account.id,
      ends_at: new Date(Date.now() + 3600000).toISOString(),
    })
  ).json()
  const pool = '/admin/rental-pool/' + stock.id
  await post(pool + '/enroll')
  await post(pool + '/confirm-cleanup', { cleaned: true })
  await post('/admin/plans', { cents: 1980, instructions: '仅用于隔离测试' })
  await login(page, name)
  await expect(page.getByRole('heading', { name: '主机管理' })).toBeVisible()
  await expect(page.getByText(host.name, { exact: true })).toBeVisible()
  await page.screenshot({ path: 'test-results/hosts.png' })
  await page.getByText('主机设置与运维', { exact: true }).click()
  await page.getByText('Agent 日志与配置', { exact: true }).click()
  await page.getByText('调整采集参数').click()
  await page.getByLabel('最大并发').fill('6')
  await page.getByText('下发配置', { exact: true }).click()
  await expect(page.getByText('等待 Agent 确认')).toBeVisible()
  const receipt = await (await request.post('/agent/v1/sync', { headers: agent, data: report })).json()
  expect(receipt.settings.parallel).toBe(6)
  report.host_ops.settings = receipt.settings
  await sync()
  await page.getByRole('dialog').getByLabel('关闭', { exact: true }).click()
  await page.getByText('Agent 日志与配置', { exact: true }).click()
  await expect(page.getByText('实际 版本 1 · 并发 6', { exact: false })).toBeVisible()
  await page.getByRole('dialog').getByLabel('关闭', { exact: true }).click()
  await page.getByText('租户管理', { exact: true }).click()
  await expect(page.getByText(reader, { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '新建租户' }).click()
  await expect(page.getByRole('dialog').getByRole('combobox')).toHaveCount(0)
  await expect(page.getByText('实例授权')).toHaveCount(0)
  await page.getByRole('dialog').getByLabel('关闭', { exact: true }).click()
  await page.getByText('库存与租约', { exact: true }).click()
  await expect(page.getByRole('button', { name: '发出租约' })).toBeVisible()
  const vc = await browser.newContext()
  const a = await vc.newPage()
  observe(a)
  await login(a, reader)
  await expect(a.getByText('共 1 台')).toBeVisible()
  await a.goto('/#/admin/users')
  await expect(a).toHaveURL(/phones/)
  await a.goto('/#/watch')
  await expect(a).toHaveURL(/phones/)
  const b = await vc.newPage()
  observe(b)
  await b.goto('/')
  for (const p of [a, b]) {
    await p.getByText('观看云手机').click()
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
  await post('/rentals/' + initialLease.id + '/return')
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
  const row = page.locator('.orderRow').filter({ hasText: tenant }).filter({ hasText: '新购' })
  await row.getByText('确认到账').click()
  await page.getByLabel('绑定空闲实例').selectOption(stock.id)
  await page.getByLabel('唯一交易流水号').fill('test-' + id)
  await page.getByText('确认开通').click()
  await expect(row.getByText('已开通')).toBeVisible()
  await mobile.getByText('我的云手机', { exact: true }).click()
  await expect(mobile.getByText('观看云手机')).toBeVisible()
  expect(await mobile.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  await expect(mobile.getByLabel('主机', { exact: true })).toHaveCount(0)
  await expect(mobile.locator('.phone')).not.toContainText(host.name)
  await expect(mobile.locator('.phone')).toContainText('到期')
  await expect(mobile.getByText('设备详情')).toHaveCount(0)
  await mobile.screenshot({ path: 'test-results/mobile.png' })
  await mobile.reload()
  await expect(mobile.getByText('观看云手机')).toBeVisible()
  await mobile.getByText('续费月卡').click()
  await expect(mobile.getByLabel('购买或续费')).not.toHaveValue('')
  await mobile.getByText('提交订单').click()
  const renew = page.locator('.orderRow').filter({ hasText: tenant }).filter({ hasText: '续费' })
  await page.getByRole('button', { name: '刷新' }).click()
  await renew.getByText('确认到账').click()
  await page.getByLabel('唯一交易流水号').fill('renew-' + id)
  await page.getByText('确认开通').click()
  await expect(renew.getByText('已开通')).toBeVisible()
  await page.setViewportSize({ width: 390, height: 844 })
  const fits = async () => {
    await expect
      .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
      .toBeLessThanOrEqual(390)
    expect(
      await page.locator('.records').evaluate((el) => el.scrollWidth - el.clientWidth),
    ).toBeLessThanOrEqual(1)
  }
  await page.getByText('租户管理', { exact: true }).click()
  const accountRow = page.locator('tr').filter({ hasText: tenant })
  const toggle = accountRow.getByRole('switch')
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await fits()
  await page.screenshot({ path: 'test-results/accounts.png' })
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await mobile.getByText('我的云手机', { exact: true }).click()
  await expect(mobile.getByText('操控云手机')).toBeVisible()
  await sync()
  await mobile.getByText('操控云手机').click()
  await expect.poll(async () => (await sync()).length).toBe(1)
  const liveTask = (await sync())[0]
  const live = new WebSocket('ws://127.0.0.1:18761/agent/v1/instances/win-1/video', {
    headers: { ...agent, 'X-Capture-Task': liveTask.id },
  })
  await new Promise((resolve, reject) => {
    live.once('open', resolve)
    live.once('error', reject)
  })
  function camera(flags: number, bytes: Buffer) {
    const header = Buffer.alloc(12)
    header[0] = flags
    header.writeUInt32BE(bytes.length, 8)
    live.send(Buffer.concat([header, bytes]))
  }
  camera(128, frame.subarray(0, offset))
  for (let i = 0; i < 6; i++) camera(64, frame.subarray(offset))
  await expect(mobile.locator('canvas')).toBeVisible({ timeout: 7000 })
  await expect(mobile.getByLabel('最近任务')).toBeVisible()
  await mobile.screenshot({ path: 'test-results/control.png' })
  await mobile.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  await mobile.evaluate(() => navigator.clipboard.writeText('隔离测试'))
  const messages: string[] = []
  live.on('message', (raw) => {
    const cmd = JSON.parse(raw.toString())
    messages.push(cmd.kind)
    if (cmd.clipboard_id)
      live.send(
        JSON.stringify({
          clipboard_id: cmd.clipboard_id,
          text: cmd.kind === 'clipboard_get' ? '回传文本' : undefined,
        }),
      )
  })
  await mobile.getByText('本机 → 云手机').click()
  await expect(mobile.getByRole('status')).toContainText('已复制到云手机')
  await mobile.getByText('云手机 → 本机').click()
  await expect(mobile.getByRole('status')).toContainText('已复制到本机')
  expect(await mobile.evaluate(() => navigator.clipboard.readText())).toBe('回传文本')
  await mobile.getByLabel('最近任务').click()
  await expect.poll(() => messages).toEqual(['clipboard_set', 'clipboard_get', 'recents'])
  await mobile.getByLabel('实例状态').selectOption('stopped')
  await expect(mobile.locator('.phone')).toHaveCount(0)
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await mobile.getByRole('button', { name: '刷新' }).click()
  await expect(mobile.locator('canvas')).toBeVisible()
  await expect(mobile.getByLabel('最近任务')).toHaveCount(0)
  await expect(mobile.getByLabel('剪贴板')).toHaveCount(0)
  await mobile.getByLabel('关闭预览').click()
  await mobile.getByLabel('实例状态').selectOption('')
  await expect(mobile.getByText('观看云手机')).toBeVisible()
  live.close()
  await accountRow.getByText('租户详情').click()
  await expect(page.getByRole('dialog').getByText('本次开通至', { exact: false })).toHaveCount(2)
  await page.getByRole('dialog').getByLabel('关闭', { exact: true }).click()
  await sync()
  await page.getByText('库存与租约', { exact: true }).click()
  const leased = page.locator('tbody tr').filter({ hasText: tenant })
  await expect(leased).toContainText('已出租')
  await fits()
  await leased.screenshot({ path: 'test-results/leased.png' })
  await page.getByText('发出租约', { exact: true }).click()
  await expect(page.getByText('暂无可分配实例', { exact: false })).toBeVisible()
  await expect(page.getByText('确认保存')).toBeDisabled()
  await page.getByRole('dialog').getByLabel('关闭', { exact: true }).click()
  await leased.getByText('故障补偿').click()
  await page.getByLabel('补偿时长').fill('3')
  await page.getByLabel('原因').fill('测试补偿')
  await page.getByText('确认故障补偿').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const next = listing[2]
  await post('/admin/rental-pool/' + next.id + '/enroll')
  await post('/admin/rental-pool/' + next.id + '/confirm-cleanup', { cleaned: true })
  await sync()
  await page.getByRole('button', { name: '刷新' }).click()
  await leased.getByText('换机', { exact: true }).click()
  await page.getByLabel('目标实例').selectOption(next.id)
  await page.getByText('确认换机').click()
  await expect(leased).toContainText(next.name)
  await mobile.getByRole('button', { name: '刷新' }).click()
  await expect(mobile.locator('.phone')).toHaveCount(1)
  await expect(mobile.locator('.phone')).toContainText(next.name)
  const old = page.locator('tbody tr').filter({ hasText: stock.name })
  await expect(old).toContainText('待清理')
  await old.getByText('确认清理并回池').click()
  await expect(old).toContainText('空闲')
  await sync()
  const poolRows = await (await request.get('/api/v1/admin/rental-pool')).json()
  const active = poolRows.find((item: { id: string }) => item.id === next.id)
  const end = await request.put('/api/v1/admin/rentals/' + active.rental_id + '/ends-at', {
    headers,
    data: { ends_at: new Date(Date.now() + 8000).toISOString(), expected_ends_at: active.ends_at },
  })
  expect(end.ok()).toBeTruthy()
  await mobile.getByRole('button', { name: '刷新' }).click()
  await expect(mobile.getByText('即将到期')).toBeVisible()
  await mobile.getByText('观看云手机').click()
  await expect(mobile.locator('.preview')).toBeVisible()
  await expect(mobile.locator('.phone')).toHaveCount(0, { timeout: 16000 })
  await expect(mobile.locator('.preview')).toHaveCount(0)
  await expect(page.locator('tbody tr').filter({ hasText: next.name })).toContainText('待清理', {
    timeout: 12000,
  })
  await page.getByText('操作日志', { exact: true }).click()
  await expect(page.locator('.records tbody tr').first()).toBeVisible()
  await fits()
  await page.screenshot({ path: 'test-results/audit.png' })
  await page.getByText('筛选日志').click()
  await page.getByLabel('租户', { exact: true }).fill(tenant)
  await page.getByRole('button', { name: '查询', exact: true }).click()
  await expect(page.getByText('筛选日志 · 已筛选')).toBeVisible()
  await expect(page.locator('.records tbody tr').first()).toContainText(tenant)
  await mobile.getByRole('button', { name: '退出登录', exact: true }).click()
  await expect(mobile.getByText('登录控制台')).toBeVisible()
  await login(mobile, reader)
  await expect(mobile.getByText('我的云手机', { exact: true }).first()).toBeVisible()
  await expect(mobile.locator('.phone')).toHaveCount(0)
  await expect(mobile.getByText('购买月卡')).toBeVisible()
  await page.getByText('租户管理', { exact: true }).click()
  await page.locator('tbody tr').filter({ hasText: reader }).getByText('账号安全').click()
  await page.getByRole('button', { name: '全部下线', exact: true }).click()
  await expect(mobile.getByText('登录控制台')).toBeVisible({ timeout: 9000 })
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
    name: i === 0 ? 'MuMu安卓设备' : '手机 ' + (i % 50),
    rental:
      i === 0
        ? {
            state: 'leased',
            tenant: 'view0',
            ends_at: '2027-01-13T00:00:00+08:00',
            reserved: true,
            reminder_days: 1,
          }
        : { state: 'available', ready: true },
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
  await page.route('**/api/v1/admin/alerts', (r) => r.fulfill({ json: { items: [], backup: null } }))
  let unavailable = false
  await page.route('**/api/v1/instances?*', (r) => {
    if (unavailable) return r.fulfill({ status: 503, json: { detail: '模拟服务暂不可用' } })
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
  const first = page.locator('.phone').first()
  await expect(first.locator('h2')).toHaveText('云手机 #0')
  await expect(first).toContainText('view0')
  await expect(first).toContainText('到期后转为模板')
  await expect(first.locator('.soon')).toBeVisible()
  await expect(page.locator('.phone').nth(1)).toContainText('空闲 · 可出租')
  await page.screenshot({ path: 'test-results/cards.png' })
  unavailable = true
  await page.getByRole('button', { name: '刷新' }).click()
  await expect(page.getByRole('alert')).toContainText('当前显示上次加载的数据')
  await expect(page.locator('.phone')).toHaveCount(24)
  unavailable = false
  await page.getByRole('button', { name: '重试' }).click()
  await expect(page.getByRole('alert')).toHaveCount(0)
  await page.setViewportSize({ width: 320, height: 700 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320)
  await page.getByText('下一页').click()
  await expect(page.locator('.phone').first()).toContainText('手机 24')
  await page.getByLabel('主机', { exact: true }).selectOption('second')
  await expect(page.locator('.phone').first()).toContainText('主机乙')
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  await page.getByLabel('实例状态').selectOption('stopped')
  await expect(page.getByText('没有匹配的实例')).toBeVisible()
  await expect(page.locator('.phone')).toHaveCount(0)
})
