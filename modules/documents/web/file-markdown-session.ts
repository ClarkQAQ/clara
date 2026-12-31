import { t } from '../../../web/src/shared/i18n'
import type { Schema } from 'prosemirror-model'
import { EditorState, type Plugin } from 'prosemirror-state'
import type { EditorView } from 'prosemirror-view'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { fileMarkdownHeader, openFileMarkdown } from './file-markdown-source'
import type { MarkdownSnapshot, WikiEditorMode, WikiEditorSession, WikiSyncStatus } from './editor/wiki-collaboration'
import { parseWikiMarkdown, updateWikiSource } from './editor/wiki-document'

export type MarkdownFile = {
  source: string
  name?: string
  label?: string
  path?: string
  image?: (path: string, signal: AbortSignal) => Promise<Blob>
  change: (write: () => string, dirty: boolean) => void
}

function openDocument(source: string, schema: Schema) {
  const normalized = source.replace(/\r\n?/g, '\n')
  const bom = normalized.startsWith('\uFEFF') ? '\uFEFF' : ''
  const prefix = fileMarkdownHeader(normalized)?.prefix ?? bom
  const body = normalized.slice(prefix.length)
  try {
    const {doc, write} = openFileMarkdown(body, schema)
    return {doc, write: (next: typeof doc) => {
      const value = write(next)
      const separator = value && prefix.length > bom.length && !prefix.endsWith('\n') ? '\n\n' : ''
      return updateWikiSource(source, prefix + separator + value)
    }}
  } catch {
    try {
      return {doc:parseWikiMarkdown(body, schema)}
    } catch {
      return {doc:schema.topNodeType.createAndFill()!, sourceOnly:true}
    }
  }
}

export class FileMarkdownSession implements WikiEditorSession {
  private view?: EditorView
  private base!: MarkdownSnapshot
  private opened!: ReturnType<typeof openDocument>
  private rendered = ''
  private source?: string
  private composing = false

  constructor(private readonly schema: Schema, private readonly plugins: readonly Plugin[],
    private readonly publish: (status: WikiSyncStatus) => void, private readonly change: MarkdownFile['change']) {}

  state(snapshot: MarkdownSnapshot) {
    this.rendered = snapshot.markdown
    this.opened = openDocument(this.rendered, this.schema)
    return EditorState.create({doc:this.opened.doc, plugins:this.plugins})
  }

  connect(view: EditorView, base: MarkdownSnapshot) {
    this.view = view
    this.base = base
    if (this.opened.sourceOnly) this.source = base.markdown
    this.notify()
  }

  close() { this.view = undefined }

  private renderedDraft() {
    const doc = this.view?.state.doc
    const {write} = this.opened
    if (doc && write && !doc.eq(this.opened.doc)) return () => write(doc)
    return undefined
  }

  private notify() {
    this.publish({revision:0n, dirty:this.value() !== this.base.markdown, viewers:[], connection:'live',
      previewOnly:!this.opened.write, mode:this.source === undefined ? 'render' : 'source',
      source:this.source === undefined ? undefined : {base:this.base, markdown:this.source}})
  }

  changed() {
    if (!this.view) return
    const source = this.source ?? this.rendered
    const render = this.source === undefined ? this.renderedDraft() : undefined
    const write = render ?? (() => source)
    const dirty = this.source === undefined && this.rendered === this.base.markdown
      ? !!render : write() !== this.base.markdown
    this.change(write, dirty)
  }

  composeSource(composing: boolean) { this.composing = composing }

  editSource(value: string) {
    if (this.source === undefined) return
    this.source = updateWikiSource(this.source, value)
    this.changed()
    this.notify()
  }

  async switchMode(mode: WikiEditorMode) {
    if (!this.view || this.composing || this.view.composing) return false
    if (mode === 'source') this.source = this.value()
    else if (this.source !== undefined) {
      if (this.source !== this.renderedValue()) {
        this.view.updateState(this.state({...this.base, markdown:this.source}))
      }
      if (this.opened.sourceOnly) throw new DisplayError(() => t('documents.markdownPreview'))
      this.source = undefined
    }
    this.notify()
    return true
  }

  private renderedValue() { return this.renderedDraft()?.() ?? this.rendered }
  private value() { return this.source ?? this.renderedValue() }

  async markdown() { return this.value() }
}
