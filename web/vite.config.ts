/// <reference types="vitest/config" />
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin } from 'vite'

const here = dirname(fileURLToPath(import.meta.url))
const require = createRequire(import.meta.url)

// Serves (dev) and emits (build) MSW's service worker, only in mock mode, so
// the production bundle never contains it.
function mswWorker(): Plugin {
  const file = join(dirname(require.resolve('msw/package.json')), 'lib', 'mockServiceWorker.js')
  return {
    name: 'quipu-msw-worker',
    configureServer(server) {
      server.middlewares.use('/mockServiceWorker.js', (_req, res) => {
        res.setHeader('Content-Type', 'text/javascript')
        res.end(readFileSync(file))
      })
    },
    generateBundle() {
      this.emitFile({ type: 'asset', fileName: 'mockServiceWorker.js', source: readFileSync(file, 'utf8') })
    },
  }
}

export default defineConfig(({ mode }) => {
  const mock = mode === 'mock'
  // `quipu serve` listens on 127.0.0.1:7737 by default (internal/config).
  const backend = process.env.QUIPU_URL ?? 'http://127.0.0.1:7737'
  return {
    plugins: [react(), ...(mock ? [mswWorker()] : [])],
    resolve: {
      alias: {
        // Mocks are swapped in by alias, not by a runtime flag, so a
        // production build cannot reach them (scripts/check-dist.mjs verifies).
        '@mocks/entry': join(here, 'src/mocks', mock ? 'browser.ts' : 'disabled.ts'),
      },
    },
    build: { target: 'es2022', sourcemap: false, outDir: 'dist', emptyOutDir: true },
    server: mock
      ? {}
      : {
          proxy: {
            '/v1': { target: backend },
            '/mcp': { target: backend },
            '/healthz': { target: backend },
          },
        },
    test: {
      environment: 'jsdom',
      setupFiles: ['src/test/setup.ts'],
      include: ['src/**/*.test.{ts,tsx}'],
      css: false,
      testTimeout: 15_000,
    },
  }
})
