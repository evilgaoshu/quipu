// Tracks whether a visitor in Demo mode explicitly signed out during this
// browser session, so /login does not bounce them straight back in.

const DEMO_SIGNED_OUT_KEY = 'quipu-demo-signed-out'

export function isDemoSignedOut(): boolean {
  try {
    return sessionStorage.getItem(DEMO_SIGNED_OUT_KEY) === '1'
  } catch {
    return false
  }
}

export function markDemoSignedOut(): void {
  try {
    sessionStorage.setItem(DEMO_SIGNED_OUT_KEY, '1')
  } catch {
    /* ignore storage errors */
  }
}

export function clearDemoSignedOut(): void {
  try {
    sessionStorage.removeItem(DEMO_SIGNED_OUT_KEY)
  } catch {
    /* ignore storage errors */
  }
}
