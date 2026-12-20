import { wikiMarkdownLimitError } from './wiki-markdown-limit'
import { presence, presencePlugin } from './wiki-presence'
import { useEffect, useRef, useState } from 'react'
import { Editor } from '@tiptap/core'
import { Plugin } from 'prosemirror-state'
import type { EditorView } from 'prosemirror-view'
import { FileMarkdownSession, type MarkdownFile } from '../file-markdown-session'
import { openLibraryFilePath } from '../../library/library-nodes'
import { blockItems, markdownExtensions, type InsertAction } from './markdown-blocks'
import { localMarkdownPath } from './markdown-path'
import { markdownNodeViews, type MarkdownEmbed } from './markdown-nodes'
import { DisplayError } from '../../../shared/errors/errors'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { isKnowledgeAttachmentHref, previewKnowledgeAttachment } from '../../knowledge/knowledge-api'
import { knowledgeRoute } from '../../knowledge/knowledge-route'
import type { KnowledgePage, KnowledgeSpace } from '../../../rpc/cloud/v1/knowledge_spaces_pb'
import { SpaceWikiSession } from '../../knowledge/page/space-wiki-session'
import { WikiCollaboration, type WikiEditorMode, type WikiEditorSession, type WikiSyncStatus } from './wiki-collaboration'
import { checkWikiDocument, safeWikiURL, wikiSchema } from './wiki-schema'
import { serializeWikiMarkdown } from './wiki-document'

export type EditorProps = {
  editable: boolean; toolbar?: HTMLElement | null
  onLink?: (href: string) => boolean
  onStatus?: (status: WikiSyncStatus) => void
  onRevoked?: () => void
} & (
  {page: KnowledgePage; accountId: string; onAttachment: (imagesOnly: boolean) => void; space?: never; onSpaceChanged?: never; file?: never} |
  {space: KnowledgeSpace; onSpaceChanged: (space: KnowledgeSpace) => void; page?: never; accountId?: never; onAttachment?: never; file?: never} |
  {file: MarkdownFile; page?: never; accountId?: never; onAttachment?: never; space?: never; onSpaceChanged?: never}
)

export function useMarkdownSession(props: EditorProps) {
  const { file, page, space, accountId, editable, onAttachment } = props
  const spaceId = page?.spaceId ?? space?.id ?? ''
  const pageId = page?.id
  const markdown = page?.markdown ?? space?.markdown ?? file?.source ?? ''
  const editor = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView>(null)
  const session = useRef<WikiEditorSession>(null)
  const report = useErrorReporter()
  const [link, setLink] = useState<'link' | 'image'>()
  const [embed,setEmbed] = useState<MarkdownEmbed>()
  const [instance,setInstance] = useState<{editor:Editor; handle:HTMLElement}>()
  const [reference, setReference] = useState<HTMLElement>()
  const referencePicked = useRef(false)
  const [mode, setMode] = useState<WikiEditorMode>('render')
  const [status, setStatus] = useState<WikiSyncStatus>()
  const visualEditing = editable && !status?.previewOnly
  const options = useRef(props)
  options.current = props

  function insert(action: InsertAction) {
    if (action === 'link' || action === 'image') setLink(action)
    else if (action === 'reference') {
      referencePicked.current = false
      setReference(view.current?.dom)
    } else if (action === 'upload' || action === 'attachment') options.current.onAttachment?.(action === 'upload')
    else setEmbed({type:action})
  }

  useEffect(() => {
    const mount = editor.current
    if (!mount) return
    function publish(status: WikiSyncStatus) {
      const current = view.current
      if (page && current) {
        current.updateState(current.state.apply(current.state.tr
          .setMeta('wiki-presence-revision', Number(status.revision)).setMeta(presence,status.viewers)))
      }
      setStatus(status)
      if (status.mode) setMode(status.mode)
      options.current.onStatus?.(status)
    }
    const handle = document.createElement('div')
    handle.className = 'md-block-handle'
    handle.style.visibility = 'hidden'
    const validation = new Plugin({
      filterTransaction(tr) {
        if (!tr.docChanged) return true
        try {
          if (file) checkWikiDocument(tr.doc)
          else {
            const limitError = wikiMarkdownLimitError(serializeWikiMarkdown(tr.doc))
            if (limitError) {
              report(new DisplayError(limitError))
              return false
            }
          }
          return true
        } catch {
          report(new DisplayError('编辑内容超出页面支持范围，原内容已保留'))
          return false
        }
      },
    })
    const tiptap = new Editor({
      element:mount, schemaSpec:wikiSchema.spec, injectCSS:false, editable,
      content:{type:'doc',content:[{type:'paragraph'}]},
      extensions:markdownExtensions(handle, mount.closest('dialog') ?? document.body,
        current => blockItems(current,insert,!file,!!onAttachment), page ? [validation,presencePlugin()] : [validation]),
      onTransaction({transaction}) {
        if (transaction.docChanged || (page && transaction.selectionSet)) session.current?.changed()
      },
      editorProps:{
        attributes:{class:'wiki-prose',role:'textbox','aria-label':file?.label ?? (file ? '文件正文' : page ? '页面正文' : '空间正文'),
          'aria-multiline':'true',tabindex:'0'},
        handleKeyDown(view, event) {
          if (event.isComposing || view.composing || event.key === 'Process' || !view.editable) return false
          if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
            event.stopPropagation()
            setLink('link')
            return true
          }
          return false
        },
        handleClick(view, _pos, event) {
          const target = event.target instanceof Element ? event.target.closest('a') : null
          const href = target?.getAttribute('href')
          if (!href || (!event.metaKey && !event.ctrlKey && view.editable)) return false
          if (isKnowledgeAttachmentHref(href)) {
            void previewKnowledgeAttachment(href).catch(report)
            return true
          }
          event.preventDefault()
          if (options.current.onLink?.(href)) return true
          const path = localMarkdownPath(href,file?.path)
          if (path && !knowledgeRoute(href) && (file?.path || path.startsWith('/mnt/files/'))) void openLibraryFilePath(path).catch(report)
          else if (safeWikiURL(href)) window.open(href,'_blank','noopener,noreferrer')
          return true
        },
      },
    })
    const current = tiptap.view
    const {schema, plugins} = current.state
    const revoked = () => options.current.onRevoked?.()
    const synchronizer: WikiEditorSession = page
      ? new WikiCollaboration(accountId,{spaceId,pageId:page.id},schema,plugins,publish,revoked)
      : space ? new SpaceWikiSession(space,schema,plugins,publish,updated => options.current.onSpaceChanged?.(updated),revoked)
      : new FileMarkdownSession(schema,plugins,publish,(write,dirty) => options.current.file?.change(write,dirty))
    const snapshot = page ?? {revision:space?.metadataRevision ?? 0n,markdown}
    session.current = synchronizer
    view.current = current
    current.setProps({nodeViews:markdownNodeViews(setEmbed,report,file)})
    current.updateState(synchronizer.state(snapshot))
    synchronizer.connect(current,snapshot,'render')
    setInstance({editor:tiptap,handle})
    return () => {
      synchronizer.close()
      tiptap.destroy()
      view.current = null
      session.current = null
    }
  }, [accountId,pageId,spaceId,report])

  useEffect(() => {
    if (!instance || instance.editor.isDestroyed) return
    if (instance.editor.isEditable !== visualEditing) {
      instance.editor.setEditable(visualEditing,false)
      instance.editor.view.setProps({nodeViews:markdownNodeViews(setEmbed,report,options.current.file)})
    }
    instance.editor.view.dom.setAttribute('aria-readonly',String(!visualEditing))
  }, [instance,visualEditing,report])
  useEffect(() => {
    if (space && session.current instanceof SpaceWikiSession) session.current.observeSpace(space)
  }, [space])

  return {
    editor, session, view, instance, markdown, spaceId, pageId, status, visualEditing,
    link, setLink, embed, setEmbed, reference, setReference, referencePicked, mode, setMode, insert,
  }
}
