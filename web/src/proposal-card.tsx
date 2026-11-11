import { useState } from 'react'
import { Download, Lightbulb, Maximize2 } from 'lucide-react'
import { Action, CopyAction, DislikeAction, Markdown } from './agent-timeline'
import type { ProposedPlan } from './rpc/clara/v1/conversations_pb'
import { Dialog } from './workspace'

export default function ProposalCard({ proposal, report, disliked, feedbackBusy, toggleFeedback }: {
  proposal: ProposedPlan; report: (error: unknown) => void; disliked: boolean; feedbackBusy: boolean; toggleFeedback?: () => void
}) {
  const [full, setFull] = useState(false)
  function downloadPlan() {
    const url = URL.createObjectURL(new Blob([proposal.markdown], {type: 'text/markdown;charset=utf-8'}))
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = '计划.md'
    anchor.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return <>
    {proposal.before && <Markdown text={proposal.before} />}
    <section className="proposal-card" aria-label="计划卡片">
      <header><span><Lightbulb />计划</span><div>
        <Action label="下载计划" onClick={downloadPlan}><Download /></Action>
        <CopyAction text={proposal.markdown} label="复制计划" report={report} />
        {toggleFeedback && <DislikeAction disliked={disliked} disabled={feedbackBusy} toggle={toggleFeedback} />}
        <Action label="查看完整计划" onClick={() => setFull(true)}><Maximize2 /></Action>
      </div></header>
      <div className="proposal-preview" onClick={() => setFull(true)}><Markdown text={proposal.markdown} /></div>
    </section>
    {proposal.after && <Markdown text={proposal.after} />}
    {full && <Dialog title="完整计划" close={() => setFull(false)} className="proposal-dialog">
      <div className="proposal-full"><Markdown text={proposal.markdown} /></div>
    </Dialog>}
  </>
}
