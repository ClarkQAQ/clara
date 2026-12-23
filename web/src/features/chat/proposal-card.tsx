import { useState } from 'react'
import { Download, Lightbulb, Maximize2 } from 'lucide-react'
import { Action, CopyAction } from './messages/message-action'
import { FeedbackAction, type FeedbackActionProps } from './messages/message-actions'
import { Markdown } from './messages/content/markdown-view'
import type { TurnFile } from './timeline/agent-turn-files'
import type { ProposedPlan } from '../../rpc/cloud/v1/conversations_pb'
import { Dialog } from '../../shared/ui/dialog'

export default function ProposalCard({ proposal, report, feedback, files }: {
  proposal: Pick<ProposedPlan, 'before' | 'markdown' | 'after'>; report: (error: unknown) => void; feedback?: FeedbackActionProps; files?: TurnFile[]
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
    {proposal.before && <Markdown text={proposal.before} files={files} report={report} />}
    <section className="proposal-card" aria-label="计划卡片">
      <header><span><Lightbulb />计划</span><div>
        <Action label="下载计划" onClick={downloadPlan}><Download /></Action>
        <CopyAction text={proposal.markdown} label="复制计划" report={report} />
        {feedback && <FeedbackAction {...feedback} />}
        <Action label="查看完整计划" onClick={() => setFull(true)}><Maximize2 /></Action>
      </div></header>
      <div className="proposal-preview" onClick={event => {
        if (!(event.target as HTMLElement).closest('a, .turn-file-link')) setFull(true)
      }}><Markdown text={proposal.markdown} files={files} report={report} /></div>
    </section>
    {proposal.after && <Markdown text={proposal.after} files={files} report={report} />}
    {full && <Dialog title="完整计划" close={() => setFull(false)} className="proposal-dialog">
      <div className="proposal-full"><Markdown text={proposal.markdown} files={files} report={report} /></div>
    </Dialog>}
  </>
}
