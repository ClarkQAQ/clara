import { Code, ConnectError } from '@connectrpc/connect'
import { collab, getVersion, receiveTransaction, sendableSteps } from 'prosemirror-collab'
import { EditorState, type Plugin } from 'prosemirror-state'
import { Step } from 'prosemirror-transform'
import type { EditorView } from 'prosemirror-view'
import { knowledgeApi, type PageKey } from './knowledge-api'
import { errorMessage } from './errors'
import type { KnowledgePage, KnowledgePagePresence, KnowledgeStepBatch } from './rpc/clara/v1/knowledge_spaces_pb'
import { parseWikiMarkdown, serializeWikiMarkdown, wikiSchema } from './wiki-document'

type Status = {
  revision: bigint; dirty: boolean; connection: 'connecting' | 'live' | 'offline';
  viewers: KnowledgePagePresence[]; draft?: string; error?: string
}

export class WikiCollaboration {
  readonly clientId: string
  private readonly lifetime = new AbortController()
  private watchRequest?: AbortController
  private sendTimer?: ReturnType<typeof setTimeout>
  private presenceTimer?: ReturnType<typeof setTimeout>
  private view?: EditorView
  private connection: Status['connection'] = 'connecting'
  private viewers: KnowledgePagePresence[] = []
  private draft?: string
  private failure?: string
  private sending = false
  private attempt?: {key: string; id: string}

  constructor(accountId: string, private readonly page: PageKey, private readonly plugins: Plugin[],
    private readonly publish: (status: Status) => void, private readonly revoked: () => void) {
    this.clientId = accountId + ':' + crypto.randomUUID()
  }

  state(page: KnowledgePage) {
    const doc = page.documentJson ? wikiSchema.nodeFromJSON(JSON.parse(page.documentJson)) : parseWikiMarkdown(page.markdown)
    return EditorState.create({doc, plugins: [...this.plugins, collab({version:Number(page.revision),clientID:this.clientId})]})
  }

  connect(view: EditorView) {
    this.view = view
    this.notify()
    void this.watch()
    this.schedulePresence()
  }

  close() {
    this.lifetime.abort()
    this.watchRequest?.abort()
    clearTimeout(this.sendTimer)
    clearTimeout(this.presenceTimer)
    this.view = undefined
  }

  changed() {
    this.failure = undefined
    this.notify()
    this.scheduleSend()
    this.schedulePresence()
  }

  clearDraft() {
    this.draft = undefined
    this.notify()
  }

  private notify() {
    if (!this.view) return
    const {state} = this.view
    this.publish({revision:BigInt(getVersion(state)), dirty:!!sendableSteps(state), connection:this.connection,
      viewers:this.viewers, draft:this.draft, error:this.failure})
  }

  private receive(batch: KnowledgeStepBatch) {
    const view = this.view
    if (!view) return
    const version = BigInt(getVersion(view.state))
    if (batch.toRevision <= version) return
    if (batch.fromRevision !== version || batch.toRevision - batch.fromRevision !== BigInt(batch.stepsJson.length)) {
      this.watchRequest?.abort()
      return
    }
    const steps = batch.stepsJson.map(step => Step.fromJSON(wikiSchema, JSON.parse(step)))
    view.updateState(view.state.apply(receiveTransaction(view.state, steps, steps.map(() => batch.clientId), {mapSelectionBackward:true})))
    this.failure = undefined
    this.notify()
    this.scheduleSend()
    this.schedulePresence()
  }

  reset(page: KnowledgePage) {
    const view = this.view
    if (!view || page.revision <= BigInt(getVersion(view.state))) return
    if (sendableSteps(view.state)) this.draft = serializeWikiMarkdown(view.state.doc)
    view.updateState(this.state(page))
    this.attempt = undefined
    this.failure = undefined
    this.notify()
  }

  private denied(reason: unknown) {
    if ([Code.PermissionDenied, Code.NotFound, Code.Unauthenticated].includes(ConnectError.from(reason).code)) {
      this.close()
      this.revoked()
      return true
    }
    return false
  }

  private async watch() {
    const signal = this.lifetime.signal
    while (!signal.aborted && this.view) {
      const controller = new AbortController()
      this.watchRequest = controller
      try {
        const afterRevision = BigInt(getVersion(this.view.state))
        for await (const {update} of knowledgeApi.watchPage({...this.page,afterRevision,clientId:this.clientId}, {signal:controller.signal})) {
          if (signal.aborted || controller.signal.aborted) break
          if (this.connection !== 'live') this.schedulePresence()
          this.connection = 'live'
          switch (update.case) {
            case 'batch': this.receive(update.value); break
            case 'page': this.reset(update.value); break
            case 'presence': this.viewers = update.value.viewers.filter(item => item.clientId !== this.clientId); break
          }
          this.notify()
        }
      } catch (reason) {
        if (signal.aborted) return
        if (!controller.signal.aborted && this.denied(reason)) return
      }
      if (signal.aborted) return
      this.connection = 'offline'
      this.viewers = []
      this.notify()
      await new Promise<void>(resolve => setTimeout(resolve, controller.signal.aborted ? 80 : 800))
    }
  }

  private scheduleSend(delay = 130) {
    if (this.sending || !this.view || !sendableSteps(this.view.state)) return
    clearTimeout(this.sendTimer)
    this.sendTimer = setTimeout(() => void this.send(), delay)
  }

  private async send() {
    const view = this.view
    const signal = this.lifetime.signal
    if (!view || this.sending || signal.aborted) return
    const pending = sendableSteps(view.state)
    if (!pending) return
    const stepsJson = pending.steps.slice(0, 100).map(step => JSON.stringify(step.toJSON()))
    const key = JSON.stringify([pending.version,stepsJson])
    if (this.attempt?.key !== key) this.attempt = {key,id:crypto.randomUUID()}
    this.sending = true
    let retry = 0
    try {
      const result = await knowledgeApi.applyPageSteps({...this.page,baseRevision:BigInt(pending.version),stepsJson,
        clientId:this.clientId,operationId:this.attempt.id}, {signal,timeoutMs:10_000})
      if (result.batch) this.receive(result.batch)
      this.attempt = undefined
    } catch (reason) {
      if (signal.aborted || this.denied(reason)) return
      const code = ConnectError.from(reason).code
      if (code === Code.Aborted) {
        this.watchRequest?.abort()
        retry = 300
      } else if ([Code.Unavailable, Code.DeadlineExceeded, Code.Canceled].includes(code)) {
        this.connection = 'offline'
        retry = 800
      } else {
        this.failure = errorMessage(reason)
      }
      this.notify()
    } finally {
      this.sending = false
      if (!this.failure) this.scheduleSend(retry)
    }
  }

  private schedulePresence() {
    if (this.presenceTimer) return
    this.presenceTimer = setTimeout(() => {
      this.presenceTimer = undefined
      const view = this.view
      if (!view || sendableSteps(view.state)) return
      const {anchor,head} = view.state.selection
      void knowledgeApi.updatePagePresence({...this.page,clientId:this.clientId,revision:BigInt(getVersion(view.state)),anchor,head},
        {signal:this.lifetime.signal,timeoutMs:4_000}).catch(reason => {
          if (!this.lifetime.signal.aborted) this.denied(reason)
        })
    }, 200)
  }
}
