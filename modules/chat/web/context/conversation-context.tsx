import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { RefreshCw } from 'lucide-react'
import { CopyAction } from '../messages/message-action'
import { api } from '../../../../web/src/shared/api/api'
import { promptTimeline } from '../timeline/context-prompts'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { type ModelChoice } from '../composer/models/reasoning'
import type { ConversationContextMessage, GetConversationContextResponse } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import './conversation-context.css'
import { diagnosticSummary, runtimeMetrics, usageMetrics, usageNotes, number, prefixMetrics } from './metrics'
import { ContextSection, Metrics, Disclosure, DetailBody } from './sections'
import { PromptSections, PromptInjection } from './prompts'
import { ContextMessage } from './context-message'

type Page = { source: GetConversationContextResponse; older: ConversationContextMessage[]; nextBefore?: bigint }
export function ConversationContext({ id, choice, close }: { id: string; choice: ModelChoice; close: () => void }) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const {data, busy, error, refresh} = usePanel(signal => api.getConversationContext({id, modelSelection: choice}, {signal}), id)
  const [pages, setPages] = useState<Page>()
  const [pageBusy, setPageBusy] = useState(false)
  const [pageError, setPageError] = useState<'expired' | 'unavailable'>()
  const request = useRef<AbortController>(null)
  useEffect(() => () => request.current?.abort(), [])

  const page = pages?.source === data ? pages : undefined
  const before = page ? page.nextBefore : data?.nextBefore
  const timeline = data ? promptTimeline([...(page?.older ?? []), ...data.messages], data.injections, data.messageCount) : []

  function refreshSnapshot() {
    request.current?.abort()
    request.current = null
    setPages(undefined)
    setPageBusy(false)
    setPageError(undefined)
    void refresh()
  }

  async function loadOlder() {
    if (!data || !before || request.current || busy || error || pageError === 'expired') return
    const controller = new AbortController()
    request.current = controller
    setPageBusy(true)
    setPageError(undefined)
    try {
      const result = await api.getConversationContext({id, modelSelection: choice, before, version: data.version}, {signal: controller.signal})
      if (controller.signal.aborted) return
      setPages({source: data, older: [...result.messages, ...(page?.older ?? [])], nextBefore: result.nextBefore})
    } catch (reason) {
      if (!controller.signal.aborted) setPageError(ConnectError.from(reason).code === Code.FailedPrecondition ? 'expired' : 'unavailable')
    } finally {
      if (!controller.signal.aborted) {
        request.current = null
        setPageBusy(false)
      }
    }
  }

  return <Dialog title={t('chat.context.title')} className="conversation-context" close={close} headerActions={<>
      <TooltipButton label={t('chat.context.refresh')} className="icon" disabled={busy} onClick={refreshSnapshot}><RefreshCw aria-hidden="true" /></TooltipButton>
      {data && <CopyAction label={t('chat.context.copy')} text={diagnosticSummary(data, timezone)} report={report} />}
    </>}>
    <div className="context-content" tabIndex={0} role="region" aria-label={t('chat.context.details')}>
      <PanelStatus busy={busy} error={error} refresh={refreshSnapshot} />
      {data && <div className="context-sections" key={String(data.capturedAt)}>
        <ContextSection title={t('chat.context.params')}><Metrics rows={runtimeMetrics(data, timezone)} /></ContextSection>
        <ContextSection title={t('chat.usage.previous')}>
          {data.recentUsage && <Metrics rows={usageMetrics(data.recentUsage)} />}
          {usageNotes(data.recentUsage, timezone).map(note => <p className="context-note" key={note}>{note}</p>)}
          {data.lastPrefix && <div className="context-group">
            <Disclosure label={t('chat.context.estimate')} meta={t('chat.context.tokens', { count: number(data.lastPrefix.matchingTokens) })}>
              <Metrics rows={prefixMetrics(data.lastPrefix)} />
            </Disclosure>
          </div>}
        </ContextSection>
        <PromptSections prompts={data.prompts} total={data.messageCount} />
        <ContextSection title={t('chat.context.timeline')} meta={t('chat.context.messages', { count: number(data.messageCount) })}>
          {data.truncated && <p className="context-note">{t('chat.context.truncated')}</p>}
          {!timeline.length && <p className="context-note">{t('chat.context.noMessages')}</p>}
          {pageError === 'expired' ? <div className="context-page" role="status">
            <span>{t('chat.context.changed')}</span>
            <button type="button" className="chip" onClick={refreshSnapshot}>{t('common.refresh')}</button>
          </div> : !!before && <div className="context-page">
            {pageError && <span role="status">{t('chat.context.retry')}</span>}
            <button type="button" className="chip" disabled={busy || pageBusy || !!error}
              onClick={() => void loadOlder()}>{pageBusy ? t('chat.composer.loading') : t('chat.context.earlier')}</button>
          </div>}
          {timeline.length > 0 && <ol className="context-timeline" role="list" aria-busy={pageBusy}>
            {timeline.map(row => 'message' in row ? <ContextMessage key={String(row.message.index)} message={row.message} />
              : <PromptInjection key={'prompt-' + row.before} changes={row.changes} tail={row.before > data.messageCount} />)}
          </ol>}
        </ContextSection>
        <ContextSection title={t('chat.context.tools')}>
          {data.tools.length ? <div className="context-group">
            <Disclosure label={t('chat.context.catalog')} meta={t('chat.context.toolCount', { count: number(BigInt(data.tools.length)) })}>
              <div className="context-group">
                {data.tools.map(tool => <Disclosure key={tool.name} label={<code>{tool.name}</code>}>
                  {tool.description && <p className="context-text">{tool.description}</p>}
                  <DetailBody text={tool.inputSchema} truncated={tool.truncated} />
                </Disclosure>)}
              </div>
            </Disclosure>
          </div> : <p className="context-note">{t('chat.context.noTools')}</p>}
        </ContextSection>
      </div>}
    </div>
  </Dialog>
}
