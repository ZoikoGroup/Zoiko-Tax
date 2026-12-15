import { wordingBlocks } from './wordingBlocks'

/**
 * The AI wording of a decision: a lead paragraph and a list when the answer came in lines,
 * one paragraph when it is one line. It draws the text it is given and changes none of it.
 */
export const StructuredWording = ({ text }: { text: string }) => {
  const blocks = wordingBlocks(text)
  if (blocks === null) return <p className="ztax-intel-answer">{text}</p>
  return (
    <div className="ztax-intel-answer">
      {blocks.map((b, i) => b.kind === 'lead' ? (
        <p key={i} style={{ margin: '0 0 6px' }}>{b.text}</p>
      ) : (
        <ul key={i} className="zp-list" style={{ fontSize: 'inherit' }}>
          {b.items.map((item, j) => <li key={j}>{item}</li>)}
        </ul>
      ))}
    </div>
  )
}
