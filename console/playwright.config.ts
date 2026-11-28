import { defineConfig } from '@playwright/test';

const baseURL = process.env.ARKA_CONSOLE_E2E_URL;
if (!baseURL) throw new Error('Run scripts/verify-console-e2e.sh to provision the Arka smoke environment.');

export default defineConfig({
  testDir: './e2e',
  testMatch: '**/*.pw.ts',
  outputDir: process.env.ARKA_CONSOLE_E2E_RESULTS,
  forbidOnly: Boolean(process.env.CI),
  retries: 0,
  workers: 1,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: 'list',
  use: {
    actionTimeout: 10_000,
    baseURL,
    browserName: 'chromium',
    headless: true,
    locale: 'en-US',
    viewport: { width: 1440, height: 1000 },
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
});
