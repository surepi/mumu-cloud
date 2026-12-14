import { defineConfig } from '@playwright/test'
export default defineConfig({
  testDir: 'tests',
  testMatch: '**/*.e2e.ts',
  workers: 1,
  timeout: 55000,
  use: {
    actionTimeout: 9000,
    baseURL: 'http://127.0.0.1:18761',
    viewport: { width: 1440, height: 900 },
    launchOptions: { executablePath: process.env.CHROME_PATH },
  },
  reporter: 'list',
})
