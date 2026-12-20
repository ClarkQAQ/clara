import { wikiMarkdownLimitError } from '../../documents/editor/wiki-markdown-limit'
import { Code, ConnectError } from '@connectrpc/connect'
import type { Node, Schema } from 'prosemirror-model'
import { EditorState, type Plugin } from 'prosemirror-state'
import type { EditorView } from 'prosemirror-view'
import { DisplayError, errorMessage } from '../../../shared/errors/errors'
import { knowledgeApi } from '../knowledge-api'
import type { KnowledgeSpace } from '../../../rpc/cloud/v1/knowledge_spaces_pb'
import type { MarkdownSnapshot, WikiEditorDocument, WikiEditorMode, WikiEditorSession, WikiSyncStatus } from '../../documents/editor/wiki-collaboration'
import { parseWikiMarkdown, serializeWikiMarkdown, updateWikiSource } from '../../documents/editor/wiki-document'

function snapshot(space: KnowledgeSpace): MarkdownSnapshot {
  return {revision:space.metadataRevision, markdown:space.markdown ?? ''}
}

export class SpaceWikiSession implements WikiEditorSession {
  private readonly lifetime = new AbortController()
  private view?: EditorView
  private saved?: Node
  private unrenderable = false
  private source?: string
  private conflict?: KnowledgeSpace
  private incoming?: KnowledgeSpace
  private failure?: string
  private offline = false
  private composing = false
  private timer?: ReturnType<typeof setTimeout>
  private sending?: Promise<boolean>

  constructor(private space: KnowledgeSpace, private readonly schema: Schema, private readonly plugins: readonly Plugin[],
    private readonly publish: (status: WikiSyncStatus) => void,
    private readonly savedSpace: (space: KnowledgeSpace) => void, private readonly revoked: () => void) {}

  state(document: WikiEditorDocument) {
    return EditorState.create({doc:this.parse(document.markdown), plugins:this.plugins})
  }

  private parse(markdown: string) {
    try {
      const doc = parseWikiMarkdown(markdown, this.schema)
      this.unrenderable = false
      return doc
    } catch {
      this.unrenderable = true
      return this.schema.topNodeType.createAndFill()!
    }
  }

  connect(view: EditorView, document: WikiEditorDocument, mode: WikiEditorMode) {
    this.view = view
    this.saved = view.state.doc
    if (mode === 'source' || this.unrenderable) this.source = document.markdown
    this.notify()
  }

  close() {
    this.lifetime.abort()
    clearTimeout(this.timer)
    this.view = undefined
  }

  private isDirty() {
    return this.source !== undefined ? this.source !== (this.space.markdown ?? '') :
      !!this.view && (!this.saved || !this.view.state.doc.eq(this.saved))
  }

  private notify() {
    const base = snapshot(this.space)
    this.publish({revision:base.revision, dirty:this.isDirty() || !!this.sending, error:this.failure,
      connection:this.offline ? 'offline' : 'live', viewers:[], mode:this.source === undefined ? 'render' : 'source',
      source:this.source === undefined ? undefined : {base, markdown:this.source},
      conflict:this.conflict && snapshot(this.conflict)})
  }

  changed() {
    if (this.conflict && !this.isDirty()) this.useRemote(this.conflict)
    this.failure = undefined
    if (this.isDirty()) {
      this.schedule()
    }
    this.notify()
  }

  changeSource(markdown: string) {
    if (this.source === undefined || !this.view) return
    this.source = markdown
    if (this.conflict && (markdown === (this.conflict.markdown ?? '') || !this.isDirty())) this.resolveConflict(true)
    else this.changed()
  }

  editSource(value: string) {
    if (this.source !== undefined) this.changeSource(updateWikiSource(this.source,value))
  }

  composeSource(composing: boolean) {
    this.composing = composing
    if (!composing) this.schedule()
  }

  observeSpace(space: KnowledgeSpace) {
    if (!this.view || space.metadataRevision <= this.space.metadataRevision ||
        space.metadataRevision < (this.conflict?.metadataRevision ?? 0n)) return
    if (this.sending) {
      if (!this.incoming || space.metadataRevision > this.incoming.metadataRevision) this.incoming = space
    } else {
      this.accept(space)
      this.notify()
      this.schedule()
    }
  }

  private accept(space: KnowledgeSpace) {
    if (space.metadataRevision <= this.space.metadataRevision ||
        space.metadataRevision < (this.conflict?.metadataRevision ?? 0n)) return
    if (snapshot(space).markdown === snapshot(this.space).markdown) {
      this.space = space
      this.conflict = undefined
    } else if (this.isDirty() && this.currentMarkdown() !== snapshot(space).markdown) {
      this.conflict = space
    } else {
      this.useRemote(space)
    }
  }

  private useRemote(space: KnowledgeSpace) {
    const markdown = snapshot(space).markdown
    this.space = space
    if (this.source !== undefined) this.source = markdown
    else if (this.view) {
      const state = this.state(snapshot(space))
      this.view.updateState(state)
      this.saved = state.doc
      if (this.unrenderable) this.source = markdown
    }
    this.conflict = undefined
    this.failure = undefined
  }

  resolveConflict(useRemote: boolean) {
    const conflict = this.conflict
    if (!conflict) return
    if (useRemote) this.useRemote(conflict)
    else {
      this.space = conflict
      if (this.source === undefined) {
        try {
          this.saved = parseWikiMarkdown(snapshot(conflict).markdown, this.schema)
        } catch {
          this.saved = undefined
        }
      }
      this.conflict = undefined
      this.failure = undefined
    }
    this.notify()
    this.schedule()
  }

  private currentMarkdown() {
    if (this.source !== undefined) return this.source
    if (this.view && this.isDirty()) return serializeWikiMarkdown(this.view.state.doc)
    return snapshot(this.space).markdown
  }

  async markdown() {
    return this.currentMarkdown()
  }

  async switchMode(mode: WikiEditorMode) {
    if (!this.view || this.view.composing || this.composing || this.conflict) return false
    while (this.isDirty() || this.sending) {
      if (!(await this.send())) return false
    }
    if (!this.view || this.conflict) return false
    if (mode === 'source') this.source = snapshot(this.space).markdown
    else {
      if (this.source !== undefined) {
        let doc: Node
        try {
          doc = parseWikiMarkdown(this.source, this.schema)
        } catch {
          throw new DisplayError('此 Markdown 暂时无法可视化编辑，请在原文模式修改。')
        }
        if (!doc.eq(this.view.state.doc)) this.view.updateState(EditorState.create({doc, plugins:this.plugins}))
        this.saved = this.view.state.doc
      }
      this.source = undefined
    }
    this.notify()
    return true
  }

  retry() {
    this.failure = undefined
    void this.send()
  }

  private canSend() {
    return this.isDirty() && !this.failure && !this.conflict && !this.composing
  }

  private schedule() {
    if (this.sending || !this.canSend()) return
    clearTimeout(this.timer)
    this.timer = setTimeout(() => void this.send(), this.offline ? 1200 : 250)
  }

  private send() {
    if (this.sending) return this.sending
    if (!this.view || !this.canSend()) return Promise.resolve(false)
    if (this.view.composing) {
      this.schedule()
      return Promise.resolve(false)
    }
    clearTimeout(this.timer)
    this.sending = this.commit().finally(() => {
      this.sending = undefined
      if (this.lifetime.signal.aborted) return
      if (this.incoming) this.accept(this.incoming)
      this.incoming = undefined
      this.notify()
      this.schedule()
    })
    return this.sending
  }

  private handleFailure(reason: unknown) {
    const code = ConnectError.from(reason).code
    if ([Code.PermissionDenied, Code.NotFound, Code.Unauthenticated].includes(code)) {
      this.failure = '空间的编辑权限已变更。'
      this.revoked()
    } else if ([Code.Unavailable, Code.DeadlineExceeded, Code.Canceled].includes(code)) {
      this.offline = true
    } else {
      this.failure = code === Code.InvalidArgument ? '无法保存这段 Markdown，请检查正文格式。' : errorMessage(reason)
    }
  }

  private async commit() {
    const {signal} = this.lifetime
    if (signal.aborted || !this.view) return false
    const doc = this.view.state.doc
    const markdown = this.currentMarkdown()
    const limitError = wikiMarkdownLimitError(markdown)
    if (limitError) {
      this.failure = limitError
      return false
    }
    const {id:spaceId,name,description,metadataRevision:baseMetadataRevision} = this.space
    try {
      const space = await knowledgeApi.updateSpace({spaceId,name,description,baseMetadataRevision,markdown}, {signal, timeoutMs:10_000})
      if (signal.aborted) return false
      this.space = space
      this.saved = doc
      this.offline = false
      this.savedSpace(space)
      return true
    } catch (reason) {
      if (signal.aborted) return false
      if (ConnectError.from(reason).code !== Code.Aborted) {
        this.handleFailure(reason)
        return false
      }
      try {
        const latest = await knowledgeApi.getSpace({spaceId}, {signal, timeoutMs:10_000})
        if (signal.aborted) return false
        this.offline = false
        this.accept(latest)
        this.savedSpace(latest)
        return !this.conflict
      } catch (refreshError) {
        if (!signal.aborted) this.handleFailure(refreshError)
        return false
      }
    }
  }
}
