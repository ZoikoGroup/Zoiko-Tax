import { ErrorNote, Status, type Load } from '../../ui/kit'
import { words } from '../workspace'
import { KINDS, type Change } from './model'

// The change a recommendation is about, shown on the recommendation itself so
// that the person deciding it does not have to decide on ids.

export const RelatedChangeView = ({ load, onOpen, onRetry }: {
  load: Load<Change>
  onOpen: () => void
  onRetry: () => void
}) => (
  <section aria-label="The change this is about">
    <h3>The change this is about</h3>
    {load.status === 'loading' ? (
      <p className="muted" aria-live="polite">Reading the change…</p>
    ) : load.status === 'error' ? (
      <>
        <p className="ztax-error-note" role="alert">
          The related change could not be loaded, so what this recommendation is about is not shown here. Load it before you decide.
        </p>
        <ErrorNote error={load.error} />
        <button type="button" className="ztax-btn-quiet" onClick={onRetry}>Try again</button>
      </>
    ) : (
      <Details change={load.data} onOpen={onOpen} />
    )}
  </section>
)

const Details = ({ change: c, onOpen }: { change: Change; onOpen: () => void }) => (
  <>
    <p><strong>{c.title}</strong> <Status value={c.status} /></p>
    <dl className="ztax-dl">
      <dt>Jurisdiction / kind</dt>
      <dd>{c.jurisdiction} · {KINDS.find((k) => k.value === c.kind)?.label ?? words(c.kind)}{c.retroactive ? ' · retroactive' : ''}</dd>
      <dt>Summary</dt><dd>{c.summary ?? 'No summary was recorded.'}</dd>
      <dt>Authority</dt><dd>{c.source.authority}</dd>
      <dt>Citation</dt><dd>{c.source.citation}</dd>
      <dt>Edition</dt><dd>{c.source.edition}</dd>
      <dt>Official link</dt>
      <dd>
        {c.source.url === undefined ? 'None was recorded.'
          : <a href={c.source.url} target="_blank" rel="noreferrer noopener">{c.source.url}</a>}
      </dd>
      <dt>Published</dt><dd>{c.publishedOn}</dd>
      <dt>Effective from</dt><dd>{c.effectiveFrom}</dd>
      <dt>Detected by</dt>
      <dd>
        {c.detectedBy === 'MONITOR' ? `Source watcher alert ${c.monitorRef ?? '(no reference)'}, recorded by a person` : 'Human legal intake'}
      </dd>
    </dl>
    <button type="button" className="ztax-btn-quiet" onClick={onOpen}>Open in the Regulatory Change Feed</button>
  </>
)
