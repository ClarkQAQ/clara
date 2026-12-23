import { t } from '../i18n'
import { createContext, useCallback, useContext, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { X } from 'lucide-react'
import { errorMessage } from './errors'
import './errors.css'

type ErrorReporter = (reason: unknown) => void
type RegisterDialog = (dialog: HTMLDialogElement) => () => void
const ErrorContext = createContext<ErrorReporter | null>(null)
const DialogContext = createContext<RegisterDialog | null>(null)
const ActiveDialogContext = createContext<HTMLDialogElement | null>(null)

export function ErrorProvider({ children }: {children: ReactNode}) {
  const [errors, setErrors] = useState<unknown[]>([])
  const region = useRef<HTMLDivElement>(null)
  const [dialogs, setDialogs] = useState<HTMLDialogElement[]>([])
  const activeDialog = dialogs.at(-1) ?? null
  const portalTarget = activeDialog ?? document.body
  const registerDialog = useCallback<RegisterDialog>(dialog => {
    setDialogs(current => [...current, dialog])
    return () => setDialogs(current => current.filter(item => item !== dialog))
  }, [])
  const report = useCallback<ErrorReporter>(reason => {
    const message = errorMessage(reason)
    if (!message) return
    setErrors(current => current.some(item => errorMessage(item) === message) ? current : [...current, reason].slice(-3))
  }, [])

  useLayoutEffect(() => {
    const element = region.current
    if (!element?.isConnected) return
    element.hidePopover()
    if (errors.length) element.showPopover()
  }, [errors, portalTarget])

  return <ErrorContext.Provider value={report}>
    <DialogContext.Provider value={registerDialog}>
      <ActiveDialogContext.Provider value={activeDialog}>{children}</ActiveDialogContext.Provider>
    </DialogContext.Provider>
    {createPortal(<div ref={region} className="global-errors" popover="manual" aria-label={t('shared.errors')}>
      {errors.map(reason => <div className="global-error" role="alert" key={errorMessage(reason)}>
        <span>{errorMessage(reason)}</span>
        <button type="button" className="icon" aria-label={t('shared.dismissError')} title={t('shared.dismissError')}
          onClick={() => setErrors(current => current.filter(item => item !== reason))}><X /></button>
      </div>)}
    </div>, portalTarget)}
  </ErrorContext.Provider>
}

export function useErrorReporter() {
  const report = useContext(ErrorContext)
  if (!report) throw new Error('ErrorProvider is missing')
  return report
}

export function useErrorDialogTarget() {
  const register = useContext(DialogContext)
  if (!register) throw new Error('ErrorProvider is missing')
  return register
}

export function useActiveDialog() {
  return useContext(ActiveDialogContext)
}
