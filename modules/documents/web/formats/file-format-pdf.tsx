import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { getDocument, GlobalWorkerOptions, version, type PDFDocumentProxy, type RenderTask } from 'pdfjs-dist'
import worker from 'pdfjs-dist/build/pdf.worker.min.mjs?url'

GlobalWorkerOptions.workerSrc = worker
const assets = `${import.meta.env.BASE_URL}assets/pdfjs/${version}/`

export default function PDFContent({data, name}: {data: ArrayBuffer; name: string}) {
  const [document, setDocument] = useState<PDFDocumentProxy>()
  const [page, setPage] = useState(1)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<'documents.pdfPassword' | 'documents.pdfError' | 'documents.pageError'>()
  const view = useRef<HTMLCanvasElement>(null)

  useEffect(() => {
    let active = true
    const loadingTask = getDocument({data: new Uint8Array(data.slice(0)), disableFontFace: true, useWasm: false,
      cMapUrl: assets + 'cmaps/', standardFontDataUrl: assets + 'standard_fonts/', useSystemFonts: true,
      useWorkerFetch: false, enableHWA: false})
    setDocument(undefined)
    setPage(1)
    setError(undefined)
    setLoading(true)
    void loadingTask.promise.then(pdf => {
      if (active) setDocument(pdf)
    }).catch(error => {
      if (!active) return
      setLoading(false)
      setError(error instanceof Error && error.name === 'PasswordException' ? 'documents.pdfPassword' : 'documents.pdfError')
    })
    return () => {
      active = false
      void loadingTask.destroy().catch(() => {})
    }
  }, [data])

  useEffect(() => {
    const canvas = view.current
    if (!document || !canvas) return
    let active = true
    let render: RenderTask | undefined
    setLoading(true)
    setError(undefined)
    void document.getPage(page).then(pdfPage => {
      if (!active) return
      const width = Math.min(1600, Math.max(800, canvas.clientWidth * window.devicePixelRatio))
      const original = pdfPage.getViewport({scale: 1})
      const scale = Math.min(width / original.width, Math.sqrt(6_000_000 / (original.width * original.height)))
      const viewport = pdfPage.getViewport({scale})
      canvas.width = Math.max(1, Math.floor(viewport.width))
      canvas.height = Math.max(1, Math.floor(viewport.height))
      render = pdfPage.render({canvas, viewport})
      return render.promise.finally(() => pdfPage.cleanup())
    }).then(() => {
      if (active) setLoading(false)
    }).catch(() => {
      if (!active) return
      setLoading(false)
      setError('documents.pageError')
    })
    return () => {
      active = false
      render?.cancel()
    }
  }, [document, page])

  function openPage(next: number) {
    setLoading(true)
    setPage(next)
  }

  return <div className="file-format-pdf">
    {document && <div className="file-format-pagination">
      <button type="button" className="icon" aria-label={t('common.previousPage')} disabled={page === 1}
        onClick={() => openPage(page - 1)}><ChevronLeft aria-hidden="true" /></button>
      <span aria-live="polite">{page} / {document.numPages}</span>
      <button type="button" className="icon" aria-label={t('common.nextPage')} disabled={page === document.numPages}
        onClick={() => openPage(page + 1)}><ChevronRight aria-hidden="true" /></button>
    </div>}
    {error ? <p className="subtle" role="status">{t(error)}</p> : loading && <p className="subtle" role="status">{t('documents.loadingPdf')}</p>}
    <canvas ref={view} hidden={!!error || !document} style={{visibility: loading ? 'hidden' : undefined}} aria-label={t('documents.pageNumber', { name, page })} role="img" />
  </div>
}
