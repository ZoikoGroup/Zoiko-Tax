/**
 * Whether the Reports demo page exists in this build. Pure: no React, no I/O.
 *
 * The demo page talks to a demo AI service on the visitor's own machine
 * (platform/demoAi.ts), which has no login and is loopback-only by design. It
 * is for a developer's laptop and must not be offered, or even shipped, in a
 * production build. The menu entry, the route and the loading of the page all
 * ask this one function, so they cannot disagree.
 */
export function reportsDemoEnabled(isProduction: boolean): boolean {
  return !isProduction
}
