import { t } from '../../../../web/src/shared/i18n'
import type { Node } from 'prosemirror-model'
import { Plugin } from 'prosemirror-state'
import { Decoration, DecorationSet, type EditorView, type NodeViewConstructor } from 'prosemirror-view'
import { prepareFilePreview } from '../../../../web/src/shared/api/transfers'
import type { MarkdownFile } from '../file-markdown-session'
import { safeWikiURL } from './wiki-schema'
import { localMarkdownPath } from './markdown-path'
import { taskNodeView } from './wiki-editor-commands'

export type MarkdownEmbed = {
  type: 'math_inline' | 'math_block' | 'mermaid' | 'language' | 'footnote'
  node?: Node
  position?: () => number | undefined
}

function imageView(file?: Pick<MarkdownFile, 'image' | 'path'>): NodeViewConstructor {
  return node => {
    const dom = document.createElement('img')
    dom.alt = node.attrs.alt || ''
    dom.title = node.attrs.title || ''
    dom.referrerPolicy = 'no-referrer'
    dom.loading = 'lazy'
    dom.decoding = 'async'
    const href = String(node.attrs.src)
    const controller = new AbortController()
    const {signal} = controller
    let url: string | undefined
    async function load() {
      if (!safeWikiURL(href)) return
      if (/^https?:\//i.test(href)) {
        dom.src = href
        return
      }
      const path = localMarkdownPath(href, file?.path)
      let blob: Blob
      if (path && file?.image && !href.startsWith('/')) blob = await file.image(path.slice(1), signal)
      else if (path && (file?.path || /^\/(?:files|conversation|mnt|shared)\//.test(path))) {
        const grant = await prepareFilePreview(path, signal)
        if (!signal.aborted) dom.src = grant.url
        return
      } else return
      if (signal.aborted || !/^image\/(png|jpeg|webp|gif|avif)/.test(blob.type)) return
      url = URL.createObjectURL(blob)
      dom.src = url
    }
    void load().catch(() => {dom.alt ||= t('documents.imageError')})
    return {dom, destroy() {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }}
  }
}

function button(label: string, action: () => void) {
  const dom = document.createElement('button')
  dom.type = 'button'
  dom.contentEditable = 'false'
  dom.textContent = label
  dom.onmousedown = event => event.preventDefault()
  dom.onclick = action
  return dom
}

const footnoteOrigin = new WeakMap<EditorView, HTMLButtonElement>()

function footnoteView(reference: boolean): NodeViewConstructor {
  return (node, view) => {
    const label = node.attrs.label
    const dom = document.createElement(reference ? 'sup' : 'aside')
    const contentDOM = reference ? undefined : document.createElement('div')
    const target = reference ? 'footnote' : 'footnoteRef'
    dom.dataset[reference ? 'footnoteRef' : 'footnote'] = label
    const jump = button(reference ? '[' + label + ']' : label + ' ↩', () => {
      const origin = footnoteOrigin.get(view)
      if (reference) footnoteOrigin.set(view, jump)
      else if (origin?.isConnected && origin.parentElement?.dataset.footnoteRef === label) {
        origin.scrollIntoView({block:'center'})
        origin.focus({preventScroll:true})
        return
      }
      const nodes = view.dom.querySelectorAll<HTMLElement>(reference ? '[data-footnote]' : '[data-footnote-ref]')
      const match = Array.from(nodes).find(element => element.dataset[target] === label)
      match?.scrollIntoView({block:'center'})
      match?.querySelector('button')?.focus({preventScroll:true})
    })
    jump.setAttribute('aria-label', (reference ? t('documents.toFootnote') : t('documents.fromFootnote')) + label)
    dom.append(jump)
    if (contentDOM) dom.append(contentDOM)
    return {dom, contentDOM, stopEvent:event => event.target === jump}
  }
}

type Edit = (embed: MarkdownEmbed) => void

function embedView(edit: Edit): NodeViewConstructor {
  return (node, view, position) => {
    const diagram = node.type.name === 'code_block'
    const block = !node.isInline
    const type = diagram ? 'mermaid' : block ? 'math_block' : 'math_inline'
    const dom = document.createElement(block ? 'div' : 'span')
    dom.className = diagram ? 'md-diagram' : 'md-equation'
    dom.contentEditable = 'false'
    const value = diagram ? node.textContent : node.attrs.latex
    dom.textContent = value
    if (view.editable) {
      dom.tabIndex = 0
      dom.setAttribute('role','button')
      dom.setAttribute('aria-label',diagram ? t('documents.editDiagram') : t('documents.editEquation'))
      dom.onclick = () => {if (view.editable) edit({type, node, position})}
      dom.onkeydown = event => {
        if (event.key !== 'Enter' && event.key !== ' ') return
        event.preventDefault()
        dom.click()
      }
    }
    async function render() {
      if (diagram) dom.innerHTML = await (await import('./markdown-diagram')).renderDiagram(value)
      else (await import('./markdown-equation')).renderEquation(dom, value, block)
    }
    void render().catch(() => {
      dom.classList.add('md-render-error')
      dom.textContent = value
    })
    return {dom, stopEvent:() => true, ignoreMutation:() => true}
  }
}

function codeView(edit: Edit, report: (reason: unknown) => void): NodeViewConstructor {
  return (node, view, position, decorations, inner) => {
    if (isDiagram(node)) return embedView(edit)(node, view, position, decorations, inner)
    const dom = document.createElement('div')
    dom.className = 'md-code'
    const header = document.createElement('div')
    header.contentEditable = 'false'
    const language = button(node.attrs.params || t('documents.plainText'), () => {
      if (view.editable) edit({type:'language', position, node})
    })
    language.disabled = !view.editable
    language.setAttribute('aria-label', t('documents.codeLanguage'))
    let timer: number
    const copy = button(t('common.copy'), () => {
      void navigator.clipboard.writeText(node.textContent).then(() => {
        copy.textContent = t('common.copied')
        window.clearTimeout(timer)
        timer = window.setTimeout(() => {copy.textContent = t('common.copy')}, 1500)
      }).catch(report)
    })
    header.append(language, copy)
    const pre = document.createElement('pre')
    const contentDOM = document.createElement('code')
    pre.append(contentDOM)
    dom.append(header, pre)
    return {dom, contentDOM, stopEvent:event => header.contains(event.target as HTMLElement),
      ignoreMutation:mutation => header.contains(mutation.target),
      update(next) {
        if (next.type !== node.type || next.attrs.params !== node.attrs.params) return false
        node = next
        return true
      },
      destroy() {window.clearTimeout(timer)}}
  }
}

function isDiagram(node: Node) {
  return /^mermaid(?:\s|$)/i.test(node.attrs.params)
}

export function markdownNodeViews(edit: Edit, report: (reason: unknown) => void, file?: Pick<MarkdownFile, 'image' | 'path'>) {
  return {
    list_item:taskNodeView, image:imageView(file), code_block:codeView(edit, report),
    math_inline:embedView(edit), math_block:embedView(edit), footnote:footnoteView(false), footnote_ref:footnoteView(true),
  }
}

export function highlightPlugin() {
  type Highlight = typeof import('./markdown-highlight').highlight
  let highlight: Highlight | undefined
  let requested = false
  let view: EditorView | undefined
  const cache = new WeakMap<Node, ReturnType<Highlight>>()
  function decorations(doc: Node) {
    const ranges: Decoration[] = []
    doc.descendants((node, pos) => {
      if (node.type.name !== 'code_block') return !node.isTextblock
      if (!node.attrs.params || isDiagram(node)) return false
      if (!requested) {
        requested = true
        void import('./markdown-highlight').then(module => {
          highlight = module.highlight
          if (view && !view.isDestroyed) view.dispatch(view.state.tr.setMeta('highlight', true))
        }).catch(() => {requested = false})
      }
      if (!highlight) return false
      const spans = cache.get(node) ?? highlight(node.attrs.params.split(/\s/)[0], node.textContent)
      cache.set(node, spans)
      for (const {from, to, style} of spans) {
        ranges.push(Decoration.inline(pos + 1 + from, pos + 1 + to, {class:style}))
      }
      return false
    })
    return DecorationSet.create(doc, ranges)
  }
  const plugin: Plugin<DecorationSet> = new Plugin<DecorationSet>({
    state:{
      init:(_, state) => decorations(state.doc),
      apply:(tr, set) => tr.docChanged || tr.getMeta('highlight') ? decorations(tr.doc) : set,
    },
    props:{decorations:state => plugin.getState(state)},
    view(current) {
      view = current
      return {destroy() {view = undefined}}
    },
  })
  return plugin
}
