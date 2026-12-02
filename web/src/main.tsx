import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
// Resolved by a Vite alias: the real mock worker in `--mode mock`, a no-op otherwise.
import { startMocks } from '@mocks/entry'
import { App } from './App'
import './styles/fonts.css'
import './styles/tokens.css'
import './styles/base.css'
import './styles/app.css'

// The server's Content-Security-Policy only admits <style> elements carrying
// the per-page nonce it puts in <meta name="csp-nonce">. Radix dialogs insert
// one (react-remove-scroll, via get-nonce, which reads this global).
const cspNonce = document.querySelector<HTMLMetaElement>('meta[name="csp-nonce"]')?.content
if (cspNonce) (globalThis as { __webpack_nonce__?: string }).__webpack_nonce__ = cspNonce

void startMocks().then(() => {
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  )
})
