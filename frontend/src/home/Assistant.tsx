import { useState, type FormEvent } from 'react'

import { IconArrowRight, IconSparkles } from '../components/common/DashboardIcons'
import type { PageProps } from '../pages/types'
import './home.css'

const SUGGESTIONS = [
  'Unlimited 5G mobile plan with 20 GB hotspot',
  'Fixed broadband plan, 500 Mbps symmetric fiber',
  'SMS add-on, 1000 messages for 30 days',
  'Monthly bundle: unlimited calls, 50 SMS, 10 GB data and a streaming video subscription',
]

/**
 * The governed assistant's one capability today: proposing a service
 * classification for a catalog item. The card hands the description to the
 * Intelligence workspace, where the proposal is made and reviewed.
 */
export const Assistant = ({ onNavigate }: { onNavigate: PageProps['onNavigate'] }) => {
  const [text, setText] = useState('')
  const ask = (description: string) => { onNavigate('intelligence', { draft: description }) }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (text.trim() !== '') ask(text.trim())
  }
  return (
    <section className="ztax-card zh-assistant" aria-labelledby="zh-assistant-title">
      <div className="zh-card-head">
        <span className="zh-card-icon zh-card-icon--ai" aria-hidden="true"><IconSparkles /></span>
        <h2 id="zh-assistant-title" className="zh-card-title">AI Assistant</h2>
        <span className="zh-beta">Beta</span>
      </div>
      <p className="zh-card-sub">Describe a catalog item and get a proposed service classification to review.</p>
      <ul className="zh-prompts">
        {SUGGESTIONS.map((s) => (
          <li key={s}>
            <button type="button" onClick={() => { ask(s) }}>{s}</button>
          </li>
        ))}
      </ul>
      <form className="zh-ask" onSubmit={submit}>
        <label className="zt-visually-hidden" htmlFor="zh-ask">Describe a catalog item</label>
        <input
          id="zh-ask"
          type="text"
          value={text}
          placeholder="Describe a catalog item…"
          onChange={(e) => { setText(e.target.value) }}
        />
        <button type="submit" aria-label="Ask for a proposal" disabled={text.trim() === ''}><IconArrowRight /></button>
      </form>
      <p className="zh-fine">Advisory only, never a tax determination. Do not enter customer data.</p>
    </section>
  )
}
