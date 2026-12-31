import { t } from '../../../web/src/shared/i18n'
import { useState } from 'react'
import { Download, Lightbulb, Maximize2 } from 'lucide-react'
import { Action, CopyAction } from './messages/message-action'
import { FeedbackAction, type FeedbackActionProps } from './messages/message-actions'
import { Markdown } from './messages/content/markdown-view'
import type { TurnFile } from './timeline/agent-turn-files'
import type { ProposedPlan } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import { Dialog } from '../../../web/src/shared/ui/dialog'

export default function ProposalCard({ proposal, report, feedback, files }: {
  proposal: Pick<ProposedPlan, 'before' | 'markdown' | 'after'>; report: (error: unknown) => void; feedback?: FeedbackActionProps; files?: TurnFile[]
}) {
  const [full, setFull] = useState(false)
  function downloadPlan() {
    const url = URL.createObjectURL(new Blob([proposal.markdown], {type: 'text/markdown;charset=utf-8'}))
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = t('chat.proposal.file')
    anchor.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return <>
    {proposal.before && <Markdown text={proposal.before} files={files} report={report} />}
    <section className="proposal-card" aria-label={t('chat.proposal.card')}>
      <header><span><Lightbulb />{t('chat.composer.plan')}</span><div>
        <Action label={t('chat.proposal.download')} onClick={downloadPlan}><Download /></Action>
        <CopyAction text={proposal.markdown} label={t('chat.proposal.copy')} report={report} />
        {feedback && <FeedbackAction {...feedback} />}
        <Action label={t('chat.proposal.open')} onClick={() => setFull(true)}><Maximize2 /></Action>
      </div></header>
      <div className="proposal-preview" onClick={event => {
        if (!(event.target as HTMLElement).closest('a, .turn-file-link')) setFull(true)
      }}><Markdown text={proposal.markdown} files={files} report={report} /></div>
    </section>
    {proposal.after && <Markdown text={proposal.after} files={files} report={report} />}
    {full && <Dialog title={t('chat.proposal.full')} close={() => setFull(false)} className="proposal-dialog">
      <div className="proposal-full"><Markdown text={proposal.markdown} files={files} report={report} /></div>
    </Dialog>}
  </>
}
