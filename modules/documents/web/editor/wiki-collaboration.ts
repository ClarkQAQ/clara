import { watchPage } from '../../../../web/src/shared/api/page-events'
import { webTimeouts } from '../../../../web/src/shared/api/timeouts'
import { t } from '../../../../web/src/shared/i18n'
import { changedRange, mergeSource } from './merge-source'
import { bodyCursors } from './wiki-presence'
import { sourcePosition, type TextCursor } from './text-cursor'
import { wikiMarkdownLimitError } from './wiki-markdown-limit'
import { Code, ConnectError } from '@connectrpc/connect'
import { collab, getVersion, receiveTransaction, sendableSteps } from 'prosemirror-collab'
import type { Schema } from 'prosemirror-model'
import { EditorState, type Plugin } from 'prosemirror-state'
import { Step } from 'prosemirror-transform'
import type { EditorView } from 'prosemirror-view'
import { knowledgeApi, type PageKey } from '@clara/knowledge/web/knowledge-api'
import { errorMessage, isNetworkError } from '../../../../web/src/shared/errors/errors'
import type { KnowledgePage, KnowledgePagePresence, KnowledgeStepBatch } from '../../../../web/src/rpc/cloud/v1/pages_pb'
import { parseWikiMarkdown, serializeWikiMarkdown, updateWikiSource } from './wiki-document'

export type WikiEditorMode = 'source' | 'render'

export type MarkdownSnapshot = {revision: bigint; markdown: string}
export type WikiEditorDocument = MarkdownSnapshot & {documentJson?: string}
type SourceDraft = {base: MarkdownSnapshot; markdown: string; conflict?: MarkdownSnapshot}

export type WikiSyncStatus = {
  revision: bigint; dirty: boolean; connection: 'connecting' | 'live' | 'offline';
  viewers: KnowledgePagePresence[]; cursors?: KnowledgePagePresence[]; draft?: string; error?: string; source?: SourceDraft
  mode?: WikiEditorMode; previewOnly?: boolean; conflict?: MarkdownSnapshot
}

export type WikiEditorSession = Pick<WikiCollaboration, 'state' | 'connect' | 'close' | 'changed' |
  'editSource' | 'switchMode' | 'markdown'> & Partial<Pick<WikiCollaboration,
    'setCursor' | 'changeSource' | 'composeSource' | 'resolveConflict' | 'retry' | 'clearDraft'>>

export class WikiCollaboration {
  readonly clientId: string
  private readonly sourceClientId: string
  private readonly lifetime = new AbortController()
  private watchRequest?: AbortController
  private sendTimer?: ReturnType<typeof setTimeout>
  private presenceTimer?: ReturnType<typeof setTimeout>
  private view?: EditorView
  private connection: WikiSyncStatus['connection'] = 'connecting'
  private viewers: KnowledgePagePresence[] = []
  private highlight?: KnowledgePagePresence
  private highlightTimer?: ReturnType<typeof setTimeout>
  private draft?: string
  private failure?: () => string
  private sending?: Promise<boolean>
  private attempt?: {key: string; id: string}
  private source?: SourceDraft
  private sourceAttempt?: {markdown: string; baseRevision: bigint; id: string}
  private sourceRefresh?: Promise<KnowledgePage>
  private confirmed?: MarkdownSnapshot
  private composing = false
  private queuedUpdates: (KnowledgeStepBatch | KnowledgePage)[] = []
  private readonly page: PageKey & {sessionId:string}
  private readonly role: string
  private metadataRevision: bigint
  private cursor?: TextCursor

  constructor(accountId: string, page: KnowledgePage, private readonly schema: Schema, private readonly plugins: readonly Plugin[],
    private readonly publish: (status: WikiSyncStatus) => void, private readonly revoked: () => void,
    private readonly snapshot: (page:KnowledgePage) => void) {
    this.page = {pageId:page.id, sessionId:page.sessionId}
    this.metadataRevision = page.metadataRevision
    this.role = page.role
    this.clientId = accountId + ':' + crypto.randomUUID()
    this.sourceClientId = accountId + ':' + crypto.randomUUID()
  }

  state(page: WikiEditorDocument) {
    const doc = page.documentJson ? this.schema.nodeFromJSON(JSON.parse(page.documentJson)) : parseWikiMarkdown(page.markdown, this.schema)
    return EditorState.create({doc, plugins: [...this.plugins, collab({version:Number(page.revision),clientID:this.clientId})]})
  }

  private pendingEdits() {
    return this.view && sendableSteps(this.view.state)
  }

  setCursor(cursor?:TextCursor) {
    this.cursor = cursor
    this.schedulePresence()
  }

  connect(view: EditorView, page: WikiEditorDocument, mode: WikiEditorMode) {
    this.view = view
    this.confirmed = page
    if (mode === 'source') this.source = {base: page, markdown: page.markdown}
    this.notify()
    void this.watch()
    window.addEventListener('online',() => {
      if (this.connection !== 'offline') return
      this.watchRequest?.abort()
      this.scheduleSend(0)
    },{signal:this.lifetime.signal})
    this.schedulePresence()
  }

  close() {
    this.lifetime.abort()
    this.watchRequest?.abort()
    clearTimeout(this.sendTimer)
    clearTimeout(this.presenceTimer)
    clearTimeout(this.highlightTimer)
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

  changeSource(markdown: string) {
    if (!this.source) return
    this.source = {...this.source, markdown}
    if (this.source.conflict) this.acceptSource(this.source.conflict)
    this.changed()
  }

  editSource(value: string) {
    if (this.source) this.changeSource(updateWikiSource(this.source.markdown,value))
  }

  composeSource(composing: boolean) {
    this.composing = composing
    if (composing) return
    const queued = this.queuedUpdates
    this.queuedUpdates = []
    for (const update of queued) {
      if ('stepsJson' in update) this.receive(update)
      else this.reset(update)
    }
    this.refreshSource()
    this.scheduleSend()
  }

  resolveConflict(useRemote: boolean) {
    const source = this.source
    if (!source?.conflict) return
    this.source = {base: source.conflict, markdown: useRemote ? source.conflict.markdown : source.markdown}
    this.sourceAttempt = undefined
    this.changed()
  }

  retry() {
    this.failure = undefined
    this.notify()
    void this.send()
  }

  async switchMode(mode: WikiEditorMode) {
    if (!this.view || this.composing || this.view.composing) return false
    while (this.dirty()) {
      if (!(await this.send())) return false
    }
    this.cursor = undefined
    if (mode === 'source') {
      let snapshot = this.confirmed
      if (snapshot?.revision !== this.version()) {
        const page = await this.fetchPage()
        if (!this.view || this.dirty()) return false
        this.reset(page)
        snapshot = page
      }
      if (!snapshot) return false
      this.source = {base: snapshot, markdown: snapshot.markdown}
      this.refreshSource()
    } else {
      // Apply the confirmed source revision before showing the visual editor.
      const source = this.source
      if (source && source.base.revision > this.version()) {
        const page = await this.fetchPage()
        this.reset(page)
        if (!this.view || this.dirty() || source.base.revision > this.version()) return false
      }
      this.source = undefined
    }
    this.notify()
    this.schedulePresence()
    return true
  }

  async markdown() {
    const local = () => this.source?.markdown ?? (this.view && this.pendingEdits()
      ? serializeWikiMarkdown(this.view.state.doc) : undefined)
    const pending = local()
    if (pending !== undefined) return pending
    if (this.confirmed?.revision === this.version()) return this.confirmed.markdown
    const page = await this.fetchPage()
    return local() ?? page.markdown
  }

  private version() {
    return this.view ? BigInt(getVersion(this.view.state)) : -1n
  }

  private dirty() {
    return !!(this.source && (this.source.markdown !== this.source.base.markdown || this.sourceAttempt)
      || this.pendingEdits())
  }

  private async fetchPage() {
    try {
      return await knowledgeApi.getPage({pageId:this.page.pageId}, {signal: this.lifetime.signal, timeoutMs: webTimeouts.http_timeout})
    } catch (reason) {
      if (!this.lifetime.signal.aborted) this.denied(reason)
      throw reason
    }
  }

  private acceptSource(snapshot: MarkdownSnapshot) {
    if (!this.confirmed || snapshot.revision > this.confirmed.revision) this.confirmed = snapshot
    const source = this.source
    if (!source || snapshot.revision <= source.base.revision || snapshot.revision < (source.conflict?.revision ?? 0n)) return
    const markdown = mergeSource(source.base.markdown,source.markdown,snapshot.markdown)
    this.source = markdown === undefined ? {...source,conflict:snapshot} : {base:snapshot,markdown}
  }

  private refreshSource() {
    const source = this.source
    const revision = this.version()
    const needsSource = source ? (source.conflict?.revision ?? source.base.revision) < revision :
      this.confirmed?.revision !== revision && this.viewers.some(person =>
        person.mode === 'source' && person.field === 'markdown' && person.revision === revision)
    if (!needsSource || this.sourceRefresh || this.composing) return
    const sessionId = this.page.sessionId
    const request = this.fetchPage()
    this.sourceRefresh = request
    void request.then(page => {
      if (!this.view || sessionId !== this.page.sessionId) return
      this.reset(page)
      this.scheduleSend()
    }, () => {
      // The watch will request a fresh snapshot on its next update.
    }).finally(() => {
      this.sourceRefresh = undefined
      if (this.view && revision !== this.version()) this.refreshSource()
    })
  }

  private notify() {
    if (!this.view) return
    const revision = this.version()
    const markdown = this.confirmed?.revision === revision ? this.confirmed.markdown : undefined
    const viewers = this.highlight ? [...this.viewers,this.highlight] : this.viewers
    const cursors = this.dirty() || this.source?.conflict ? undefined :
      bodyCursors(viewers,revision,this.view.state.doc,markdown,!!this.source)
    const failure = this.failure
    this.publish({revision, dirty:this.dirty() || this.draft !== undefined, connection:this.connection,
      viewers:this.viewers, cursors, draft:this.draft, get error() { return failure?.() }, source:this.source})
  }

  private receive(batch: KnowledgeStepBatch) {
    if (this.composing) {
      this.queuedUpdates.push(batch)
      return
    }
    const view = this.view
    if (!view) return
    const version = this.version()
    if (batch.toRevision <= version) return
    if (batch.fromRevision !== version || batch.toRevision - batch.fromRevision !== BigInt(batch.stepsJson.length)) {
      this.watchRequest?.abort()
      return
    }
    const steps = batch.stepsJson.map(step => Step.fromJSON(this.schema, JSON.parse(step)))
    const before = view.state
    const pending = sendableSteps(before)
    const after = before.apply(receiveTransaction(before, steps, steps.map(() => batch.clientId), {mapSelectionBackward:true}))
    if (batch.clientId !== this.clientId && pending && (sendableSteps(after)?.steps.length ?? 0) < pending.steps.length) {
      this.draft = serializeWikiMarkdown(before.doc)
    }
    view.updateState(after)
    if (batch.clientId === this.sourceClientId && this.sourceAttempt?.baseRevision === batch.fromRevision) {
      this.confirmSource(batch.toRevision, this.sourceAttempt.markdown)
    }
    if (!this.source) this.failure = undefined
    this.notify()
    this.scheduleSend()
    this.schedulePresence()
  }

  private highlightAgentChange(page:KnowledgePage) {
    clearTimeout(this.highlightTimer)
    this.highlight = undefined
    const before = this.confirmed
    if (!before || before.revision !== this.version() || page.markdown === before.markdown) return
    const agents = this.viewers.filter(person =>
      person.agent && person.revision === before.revision && (person.head || person.anchor))
    if (!agents.length) return
    const {start,end,text} = changedRange(before.markdown,page.markdown)
    const matches = agents.filter(person => person.anchor === start && person.head === end)
    if (matches.length !== 1) return
    this.highlight = {...matches[0],revision:page.revision,head:start+text.length}
    this.highlightTimer = setTimeout(() => {
      this.highlight = undefined
      this.notify()
    },1600)
  }

  private reset(page: KnowledgePage) {
    if (this.composing) {
      this.queuedUpdates.push(page)
      return
    }
    const view = this.view
    if (!view) return
    const restarted = page.sessionId !== this.page.sessionId
    if (restarted || page.metadataRevision >= this.metadataRevision) {
      this.metadataRevision = page.metadataRevision
      this.snapshot(page)
    }
    if (!restarted && page.revision <= this.version()) {
      this.acceptSource(page)
      this.notify()
      return
    }
    if (this.pendingEdits()) {
      const draft = serializeWikiMarkdown(view.state.doc)
      if (draft !== page.markdown) this.draft = draft
    }
    if (restarted) {
      this.highlightAgentChange(page)
      this.page.sessionId = page.sessionId
      this.viewers = []
      this.sourceAttempt = undefined
      this.confirmed = page
      if (this.source) {
        const {base,markdown} = this.source
        this.source = markdown !== base.markdown && markdown !== page.markdown
          ? {base:page,markdown,conflict:page} : {base:page,markdown:page.markdown}
      }
    } else this.acceptSource(page)
    view.updateState(this.state(page))
    this.attempt = undefined
    this.failure = undefined
    this.notify()
    this.schedulePresence()
    this.scheduleSend()
  }

  private disconnected(reason:unknown) {
    const {code,cause} = ConnectError.from(reason)
    if (![Code.Unavailable, Code.DeadlineExceeded, Code.Canceled].includes(code) && !isNetworkError(cause)) return false
    this.connection = 'offline'
    this.watchRequest?.abort()
    return true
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
        for await (const {update} of watchPage('document',{...this.page,afterRevision,afterMetadataRevision:this.metadataRevision,clientId:this.clientId}, controller.signal)) {
          if (signal.aborted || controller.signal.aborted) break
          if (this.connection !== 'live') this.schedulePresence()
          this.connection = 'live'
          switch (update.case) {
            case 'batch': this.receive(update.value); break
            case 'page': this.reset(update.value); break
            case 'presence':
              if (update.value.role && this.role !== update.value.role) {
                this.revoked()
                return
              }
              this.viewers = update.value.viewers.filter(item => item.clientId !== this.clientId)
                .map(person => person.name ? person : {...person,name:person.agent ? 'Agent' : t('documents.collaborator')})
              break
          }
          this.refreshSource()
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
    if (this.sending || !this.view || !this.canSend()) return
    clearTimeout(this.sendTimer)
    this.sendTimer = setTimeout(() => void this.send(), delay)
  }

  private canSend() {
    return this.dirty() && !this.failure && !this.composing && !this.source?.conflict
  }

  private send() {
    if (this.sending) return this.sending
    if (!this.view || !this.canSend()) return Promise.resolve(false)
    clearTimeout(this.sendTimer)
    const request = this.source ? this.sendSource() : this.sendSteps()
    this.sending = request.finally(() => {
      this.sending = undefined
      this.scheduleSend(this.connection === 'offline' ? 800 : 130)
    })
    return this.sending
  }

  private async sendSteps() {
    const view = this.view
    const signal = this.lifetime.signal
    if (!view || signal.aborted) return false
    const pending = sendableSteps(view.state)
    if (!pending) return false
    const stepsJson = pending.steps.slice(0, 100).map(step => JSON.stringify(step.toJSON()))
    const key = JSON.stringify([pending.version,stepsJson])
    if (this.attempt?.key !== key) this.attempt = {key,id:crypto.randomUUID()}
    const sessionId = this.page.sessionId
    try {
      const result = await knowledgeApi.applyPageSteps({...this.page,baseRevision:BigInt(pending.version),stepsJson,
        clientId:this.clientId,operationId:this.attempt.id}, {signal,timeoutMs: webTimeouts.http_timeout})
      if (sessionId !== this.page.sessionId) return false
      if (result.batch) this.receive(result.batch)
      if (result.page) this.reset(result.page)
      this.attempt = undefined
      if (result.batch) return true
      this.watchRequest?.abort()
      return false
    } catch (reason) {
      if (sessionId !== this.page.sessionId || signal.aborted || this.denied(reason)) return false
      const code = ConnectError.from(reason).code
      if (code === Code.Aborted) {
        this.watchRequest?.abort()
      } else if (!this.disconnected(reason)) {
        this.failure = () => errorMessage(reason)
      }
      this.notify()
      return false
    }
  }

  private confirmSource(revision: bigint, markdown: string) {
    this.sourceAttempt = undefined
    if (!this.confirmed || revision > this.confirmed.revision) this.confirmed = {revision, markdown}
    if (this.source && revision > this.source.base.revision) {
      const conflict = this.source.conflict
      this.source = {base: {revision, markdown}, markdown: this.source.markdown}
      if (conflict) this.acceptSource(conflict)
    }
  }

  private async sendSource() {
    const source = this.source
    const signal = this.lifetime.signal
    if (!source || signal.aborted) return false
    const attempt = this.sourceAttempt ?? {
      markdown: source.markdown, baseRevision: source.base.revision, id: crypto.randomUUID(),
    }
    const limitError = wikiMarkdownLimitError(attempt.markdown)
    if (limitError) {
      this.failure = limitError
      this.notify()
      return false
    }
    this.sourceAttempt = attempt
    const sessionId = this.page.sessionId
    try {
      const result = await knowledgeApi.applyPageSteps({...this.page, baseRevision: attempt.baseRevision, markdown: attempt.markdown,
        clientId: this.sourceClientId, operationId: attempt.id}, {signal, timeoutMs: webTimeouts.http_timeout})
      if (sessionId !== this.page.sessionId) return false
      if (result.batch) {
        this.receive(result.batch)
        this.confirmSource(result.batch.toRevision, attempt.markdown)
      } else if (result.page) {
        this.confirmSource(result.page.revision, attempt.markdown)
      }
      if (result.page) this.reset(result.page)
      this.refreshSource()
      this.notify()
      return true
    } catch (reason) {
      if (sessionId !== this.page.sessionId || signal.aborted || this.denied(reason)) return false
      const code = ConnectError.from(reason).code
      if (code === Code.Aborted) {
        this.sourceAttempt = undefined
        try {
          const page = await this.fetchPage()
          if (sessionId === this.page.sessionId) this.reset(page)
        } catch (refreshError) {
          if (!this.disconnected(refreshError)) this.failure = () => errorMessage(refreshError)
        }
      } else if (!this.disconnected(reason)) {
        this.sourceAttempt = undefined
        this.failure = () => code === Code.InvalidArgument ? t('documents.invalidMarkdown') : errorMessage(reason)
      }
      this.notify()
      return false
    }
  }

  private schedulePresence() {
    if (this.presenceTimer || !this.view) return
    this.presenceTimer = setTimeout(() => {
      this.presenceTimer = undefined
      const view = this.view
      if (!view) return
      const {anchor,head} = view.state.selection
      let position = this.cursor ?? (this.source ? {field:'markdown',anchor:0,head:0} : {field:'markdown',anchor,head})
      if (position.field === 'markdown' && (this.dirty() || this.source?.conflict)) return
      if (position.field === 'markdown' && this.source) {
        const {markdown} = this.source
        position = {...position,anchor:sourcePosition(markdown,position.anchor,true),head:sourcePosition(markdown,position.head,true)}
      }
      const mode = this.cursor || this.source ? 'source' : 'rich'
      void knowledgeApi.updatePagePresence({...this.page,clientId:this.clientId,revision:this.version(),mode,...position},
        {signal:this.lifetime.signal,timeoutMs: webTimeouts.http_timeout}).catch(reason => {
          if (!this.lifetime.signal.aborted) this.denied(reason)
        })
    }, 100)
  }
}
