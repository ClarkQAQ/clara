import { t } from '../i18n'
import { useId, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { X } from 'lucide-react'
import { Checkbox } from './checkbox'
import { useErrorDialogTarget, useErrorReporter } from '../errors/error-provider'
import './dialog.css'

type DialogProps = {
  title: string
  close: () => void
  children: ReactNode
  className?: string
  description?: string
  descriptionId?: string
  headerActions?: ReactNode
  hideTitle?: boolean
  titleHint?: boolean
  titleIcon?: ReactNode
  initialFocus?: RefObject<HTMLElement | null>
  closeDisabled?: boolean
}

export function Dialog({ title, close, children, className = '', description, descriptionId, headerActions, hideTitle, titleHint, titleIcon, initialFocus, closeDisabled }: DialogProps) {
  const ref = useRef<HTMLDialogElement>(null)
  const backdropClick = useRef(false)
  const headerDescription = useId()
  const registerErrors = useErrorDialogTarget()
  useLayoutEffect(() => {
    const dialog = ref.current
    if (!dialog) return
    dialog.showModal()
    initialFocus?.current?.focus({preventScroll: true})
    const unregisterErrors = registerErrors(dialog)
    return () => {
      dialog.close()
      unregisterErrors()
    }
  }, [initialFocus, registerErrors])

  const heading = !hideTitle && <h2 title={titleHint ? title : undefined}>{titleIcon}{title}</h2>
  const closeButton = <button type="button" className="icon" aria-label={t('common.close')} disabled={closeDisabled} onClick={close}><X /></button>
  return <dialog ref={ref} aria-label={title} aria-describedby={description ? headerDescription : descriptionId} className={'work-dialog ' + className}
    onCancel={event => {
      event.preventDefault()
      if (!closeDisabled) close()
    }}
    onPointerDown={event => { backdropClick.current = event.target === event.currentTarget }}
    onPointerUp={event => { backdropClick.current &&= event.target === event.currentTarget }}
    onPointerCancel={() => { backdropClick.current = false }}
    onClick={event => {
      const dismiss = event.target === event.currentTarget && backdropClick.current
      backdropClick.current = false
      if (!closeDisabled && dismiss) close()
    }}>
    <div className="dialog-content">
      <header>
        {description ? <div className="dialog-heading">
          {heading}
          <p id={headerDescription}>{description}</p>
        </div> : heading}
        {headerActions ? <div className="dialog-header-actions">{headerActions}{closeButton}</div> : closeButton}
      </header>
      {children}
    </div>
  </dialog>
}

export type ConfirmActionOptions = {
  title: string
  description: ReactNode
  label: string
  danger?: boolean
  checkbox?: { label: string; checked: boolean }
  run: (checked: boolean) => Promise<void>
}

export function ConfirmAction({ action, close }: {action: ConfirmActionOptions; close: () => void}) {
  const report = useErrorReporter()
  const descriptionId = useId()
  const cancel = useRef<HTMLButtonElement>(null)
  const pending = useRef(false)
  const [busy, setBusy] = useState(false)
  const [checked, setChecked] = useState(action.checkbox?.checked ?? false)

  function dismiss() {
    if (!pending.current) close()
  }

  async function submit() {
    if (pending.current) return
    pending.current = true
    setBusy(true)
    try {
      await action.run(checked)
      close()
    } catch (reason) {
      report(reason)
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  return <Dialog title={action.title} className="confirmation-dialog" descriptionId={descriptionId} initialFocus={cancel}
    close={dismiss} closeDisabled={busy}>
    <div className="dialog-confirmation-content">
      <div id={descriptionId}>{action.description}</div>
      {action.checkbox && <label className="dialog-confirmation-checkbox">
        <Checkbox checked={checked} disabled={busy} onChange={event => setChecked(event.target.checked)} />
        {action.checkbox.label}
      </label>}
      <div className="dialog-actions">
        <button ref={cancel} type="button" className="chip" disabled={busy} onClick={dismiss}>{t('common.cancel')}</button>
        <button type="button" className={action.danger ? 'chip danger' : 'primary'} disabled={busy}
          onClick={() => void submit()}>{busy ? t('common.processing') : action.label}</button>
      </div>
    </div>
  </Dialog>
}
