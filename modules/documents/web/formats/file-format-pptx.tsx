import { locale, t } from '../../../../web/src/shared/i18n'
import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { PptxEditor, useFonts, type PptxEditorRef } from '@pptx-editor.dev/react'
import { setHarfBuzzWasmUrl } from '@pptx-editor.dev/core/layout'
import wasm from '@pptx-editor.dev/core/harfbuzz.wasm?url'
import { createTranslator, englishCatalog } from '@pptx-editor.dev/i18n'
import zhCN from '@pptx-editor.dev/i18n/zh-CN'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { inspectOfficeFile } from './file-format-office-guard'
import { officeFonts } from './file-format-local-fonts'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import type { OfficeContentProps } from './file-format-content'
import '@pptx-editor.dev/react/styles.css'

setHarfBuzzWasmUrl(wasm)
const mime = 'application/vnd.openxmlformats-officedocument.presentationml.presentation'
type SlideEditor = NonNullable<ReturnType<PptxEditorRef['getEditor']>>

function Slides({data, editable, onDraft, onEditableData, readOnly}: OfficeContentProps & {readOnly: boolean}) {
  const bytes = useMemo(() => new Uint8Array(data), [data])
  const catalog = locale() === 'en' ? englishCatalog : zhCN
  const fonts = useFonts(...officeFonts)
  const {mode} = usePreferences()
  const currentRevision = useRef<number | undefined>(undefined)
  const container = useRef<HTMLDivElement>(null)
  const [available, setAvailable] = useState(false)
  const [narrow, setNarrow] = useState(false)

  useLayoutEffect(() => {
    // The editor sets these two labels only when it creates the canvas input.
    const input = container.current?.querySelector('.pptx-surface__input')
    if (!input) return
    const translate = createTranslator(catalog)
    input.setAttribute('aria-label', translate('canvas.inputAriaLabel'))
    input.setAttribute('aria-description', translate('canvas.inputDescription'))
  }, [catalog])

  useLayoutEffect(() => {
    const element = container.current
    if (!element) return
    const measure = () => setNarrow(element.clientWidth < 520)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => observer.disconnect()
  }, [])

  function changed(editor: SlideEditor) {
    const snapshot = editor.snapshot()
    const canEdit = !readOnly && snapshot.status === 'ready' && !snapshot.openFailure && !snapshot.readOnlyReason && !snapshot.pendingSlides
    setAvailable(canEdit)
    onEditableData?.(canEdit ? data : undefined)
    if (currentRevision.current === snapshot.revision) return
    currentRevision.current = snapshot.revision
    if (!editable || !canEdit) return
    if (!snapshot.canUndo) {
      onDraft(undefined)
      return
    }
    onDraft(async () => {
      const bytes = editor.save()
      if (!bytes) throw new DisplayError(() => t('documents.slidesSaveError'))
      return new Blob([bytes], {type: mime})
    })
  }

  return <div className="file-format-office-editor" ref={container}>
    <PptxEditor document={bytes} mode={editable && available ? 'edit' : 'view'} locale={catalog} fonts={fonts} colorMode={mode}
      onReady={changed} onChange={changed} toolbar={editable && available}
      slideRail={{orientation: narrow ? 'horizontal' : 'vertical'}} />
  </div>
}

export default function PPTXContent(props: OfficeContentProps) {
  const inspection = useMemo(() => {
    try {return inspectOfficeFile(props.data, 'pptx')}
    catch (error) {return error instanceof DisplayError ? error : new DisplayError(() => t('documents.slidesError'))}
  }, [props.data])
  if (inspection instanceof DisplayError) return <p role="status">{inspection.message}</p>
  return <Slides {...props} readOnly={inspection.readOnly} />
}
