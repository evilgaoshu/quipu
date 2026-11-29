import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
// Resolved by a Vite alias: the real mock worker in `--mode mock`, a no-op otherwise.
import { startMocks } from '@mocks/entry'
import { App } from './App'
import './styles/tokens.css'
import './styles/base.css'
import './styles/app.css'

void startMocks().then(() => {
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  )
})
