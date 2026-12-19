import { useEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { RefreshCw } from 'lucide-react'
import { CopyAction } from '../messages/message-action'
import { api } from '../../../shared/api/api'
import { promptTimeline } from '../timeline/context-prompts'
import { Dialog } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { type ModelChoice } from '../composer/models/reasoning'
import type { ConversationContextMessage, GetConversationContextResponse } from '../../../rpc/cloud/v1/conversations_pb'
import { TooltipButton } from '../../../shared/ui/tooltip'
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

  return <Dialog title="上下文" className="conversation-context" close={close} headerActions={<>
      <TooltipButton label="刷新上下文" className="icon" disabled={busy} onClick={refreshSnapshot}><RefreshCw aria-hidden="true" /></TooltipButton>
      {data && <CopyAction label="复制诊断摘要" text={diagnosticSummary(data, timezone)} report={report} />}
    </>}>
    <div className="context-content" tabIndex={0} role="region" aria-label="上下文详情">
      <PanelStatus busy={busy} error={error} refresh={refreshSnapshot} />
      {data && <div className="context-sections" key={String(data.capturedAt)}>
        <ContextSection title="运行参数"><Metrics rows={runtimeMetrics(data, timezone)} /></ContextSection>
        <ContextSection title="最近一轮用量">
          {data.recentUsage && <Metrics rows={usageMetrics(data.recentUsage)} />}
          {usageNotes(data.recentUsage, timezone).map(note => <p className="context-note" key={note}>{note}</p>)}
          {data.lastPrefix && <div className="context-group">
            <Disclosure label="上次请求的本地前缀估算" meta={number(data.lastPrefix.matchingTokens) + ' Token'}>
              <Metrics rows={prefixMetrics(data.lastPrefix)} />
            </Disclosure>
          </div>}
        </ContextSection>
        <PromptSections prompts={data.prompts} total={data.messageCount} />
        <ContextSection title="消息时序" meta={number(data.messageCount) + ' 条'}>
          {data.truncated && <p className="context-note">部分内容已截断。</p>}
          {!timeline.length && <p className="context-note">暂无上下文消息。</p>}
          {pageError === 'expired' ? <div className="context-page" role="status">
            <span>上下文已更新，请刷新后查看更早的消息。</span>
            <button type="button" className="chip" onClick={refreshSnapshot}>刷新</button>
          </div> : !!before && <div className="context-page">
            {pageError && <span role="status">读取消息失败，请重试。</span>}
            <button type="button" className="chip" disabled={busy || pageBusy || !!error}
              onClick={() => void loadOlder()}>{pageBusy ? '正在加载…' : '加载更早的消息'}</button>
          </div>}
          {timeline.length > 0 && <ol className="context-timeline" role="list" aria-busy={pageBusy}>
            {timeline.map(row => 'message' in row ? <ContextMessage key={String(row.message.index)} message={row.message} />
              : <PromptInjection key={'prompt-' + row.before} changes={row.changes} tail={row.before > data.messageCount} />)}
          </ol>}
        </ContextSection>
        <ContextSection title="工具">
          {data.tools.length ? <div className="context-group">
            <Disclosure label="工具清单" meta={number(BigInt(data.tools.length)) + ' 个'}>
              <div className="context-group">
                {data.tools.map(tool => <Disclosure key={tool.name} label={<code>{tool.name}</code>}>
                  {tool.description && <p className="context-text">{tool.description}</p>}
                  <DetailBody text={tool.inputSchema} truncated={tool.truncated} />
                </Disclosure>)}
              </div>
            </Disclosure>
          </div> : <p className="context-note">没有可用的工具。</p>}
        </ContextSection>
      </div>}
    </div>
  </Dialog>
}
