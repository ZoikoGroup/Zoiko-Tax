/**
 * The only way the app reaches the Reports demo page, and only where
 * reportsDemoEnabled says it exists.
 *
 * The page is loaded with a dynamic import behind the guard, not imported at
 * the top of App.tsx. In a production build `import.meta.env.PROD` is the
 * literal `true`, the guard is false, the import is dead code, and the demo
 * page and its address are left out of the bundle altogether. Every other file
 * reaches the page through this one.
 */
import { lazy, Suspense } from 'react'

import { reportsDemoEnabled } from '../platform/reportsDemo'

const LazyReportsDemoPage = reportsDemoEnabled(import.meta.env.PROD)
  ? lazy(() => import('./ReportsDemoPage').then((m) => ({ default: m.ReportsDemoPage })))
  : null

export const ReportsDemoRoute = () =>
  LazyReportsDemoPage === null ? null : (
    <Suspense fallback={<p className="muted" aria-live="polite">Reading…</p>}>
      <LazyReportsDemoPage />
    </Suspense>
  )
