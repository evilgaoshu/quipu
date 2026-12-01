import { useEffect, useState } from 'react'

/**
 * Renders `text` as a QR code (inline SVG, no images or data URLs, so it
 * works under a strict Content-Security-Policy). The encoder is loaded on
 * demand: only two-factor enrolment needs it.
 */
export function QrCode({ text, label, size = 200 }: { text: string; label: string; size?: number }) {
  const [path, setPath] = useState<{ d: string; n: number } | null>(null)
  useEffect(() => {
    let live = true
    void import('qrcode-generator').then(({ default: qrcode }) => {
      const qr = qrcode(0, 'M')
      qr.addData(text)
      qr.make()
      const n = qr.getModuleCount()
      let d = ''
      for (let r = 0; r < n; r++) {
        for (let c = 0; c < n; c++) if (qr.isDark(r, c)) d += `M${c + 4} ${r + 4}h1v1h-1z`
      }
      if (live) setPath({ d, n: n + 8 })
    })
    return () => {
      live = false
    }
  }, [text])
  if (!path) return <div className="qr-code qr-placeholder" aria-busy="true" />
  return (
    <svg role="img" aria-label={label} width={size} height={size} viewBox={`0 0 ${path.n} ${path.n}`} shapeRendering="crispEdges" className="qr-code">
      <rect width={path.n} height={path.n} fill="#fff" />
      <path d={path.d} fill="#000" />
    </svg>
  )
}
