import '../../pages/intelligence/intelligence.css'

/** The words of an ending: headline and what to do next. The time is shown apart, outside the live region. */
export const EndingText = ({ view }: { view: { readonly headline: string; readonly sentence: string } }) => (
  <div className="ztax-stepper">
    <p className="ztax-note ztax-intel-lead">{view.headline}</p>
    <p className="ztax-note ztax-intel-flush">{view.sentence}</p>
  </div>
)
