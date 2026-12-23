import { locale, t } from '../../../shared/i18n'
import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { DocxEditor, useFonts, type DocxEditorRef } from '@docx-editor.dev/react'
import { setHarfBuzzWasmUrl } from '@docx-editor.dev/core/layout'
import wasm from '@docx-editor.dev/core/harfbuzz.wasm?url'
import english from '@docx-editor.dev/i18n/en'
import zhCN from '@docx-editor.dev/i18n/zh-CN'
import { DisplayError } from '../../../shared/errors/errors'
import { inspectOfficeFile } from './file-format-office-guard'
import { officeFonts } from './file-format-local-fonts'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import type { OfficeContentProps } from './file-format-content'
import '@docx-editor.dev/react/styles.css'

setHarfBuzzWasmUrl(wasm)
const mime = 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
type WordEditor = NonNullable<ReturnType<DocxEditorRef['getEditor']>>

function WordEditorContent({data, name, editable, onDraft, onEditableData, readOnly}: OfficeContentProps & {readOnly: boolean}) {
  const fonts = useFonts(...officeFonts)
  const {mode} = usePreferences()
  const view = useRef<DocxEditorRef>(null)
  const [editor, setEditor] = useState<WordEditor>()
  const [available, setAvailable] = useState<boolean>()
  const [failed, setFailed] = useState(false)
  const [opened, setOpened] = useState(false)

  useLayoutEffect(() => {
    if (!editor || available !== undefined || failed) return
    function update() {
      const snapshot = editor?.snapshot()
      if (!snapshot || snapshot.isLoading || snapshot.isOpening) return
      if (snapshot.openFailure || snapshot.parseError) {
        setFailed(true)
        onEditableData?.(undefined)
        return
      }
      const canEdit = !readOnly && snapshot.editable && !snapshot.documentProtection?.enforced
      setAvailable(previous => previous ?? canEdit)
      onEditableData?.(canEdit ? data : undefined)
      setOpened(true)
    }
    update()
    return editor.on('selectionChange', update)
  }, [editor, data, readOnly, onEditableData, available, failed])

  useLayoutEffect(() => {
    if (opened && available) editor?.setEditingMode(editable ? 'editing' : 'viewing')
  }, [editor, opened, available, editable])

  if (failed) return <p role="status">{t('documents.documentPreviewError')}</p>
  return <div className="file-format-office-editor" inert={!opened || undefined}>
    <DocxEditor ref={view} document={data} title={name} mode={readOnly ? 'view' : 'edit'} locale={locale()} i18n={locale() === 'en' ? english : zhCN}
      fonts={fonts} colorMode={mode} menu={false} chrome={editable && !!available} onReady={setEditor}
      loadingIndicator={<p role="status">{t('documents.loadingDocument')}</p>}
      onChange={change => {
        if (!editable || !available || change.source) return
        if (!view.current?.snapshot().canUndo) {
          onDraft(undefined)
          return
        }
        onDraft(async () => {
          const editor = view.current
          if (!editor?.snapshot().editable) throw new DisplayError(() => t('documents.documentSaveError'))
          const bytes = await editor.save()
          if (!bytes) throw new DisplayError(() => t('documents.documentSaveError'))
          return new Blob([bytes], {type: mime})
        })
      }} />
  </div>
}

export default function DOCXContent(props: OfficeContentProps) {
  const inspection = useMemo(() => {
    try {return inspectOfficeFile(props.data, 'docx')}
    catch (error) {return error instanceof DisplayError ? error : new DisplayError(() => t('documents.documentPreviewError'))}
  }, [props.data])
  if (inspection instanceof DisplayError) return <p role="status">{inspection.message}</p>
  return <WordEditorContent {...props} readOnly={inspection.readOnly} />
}
