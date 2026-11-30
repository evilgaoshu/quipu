import { defineConfig, devices } from '@playwright/test'

// Smoke test against the mock build (npm run build:mock). No backend needed.
// With QUIPU_E2E_URL set (scripts/e2e-real.sh) the real specs talk to a
// running `quipu serve` and the mock preview server is not started.
const real = Boolean(process.env.QUIPU_E2E_URL)
export default defineConfig({
  testDir: 'e2e',
  outputDir: 'test-results',
  timeout: 30_000,
  reporter: [['list']],
  use: { baseURL: 'http://127.0.0.1:4173', trace: 'retain-on-failure' },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
  ...(real
    ? {}
    : {
        webServer: {
          command: 'npm run preview:mock',
          url: 'http://127.0.0.1:4173',
          reuseExistingServer: true,
          timeout: 60_000,
        },
      }),
})
