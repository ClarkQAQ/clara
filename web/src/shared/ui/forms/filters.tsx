import { useId, useState, type FormEvent, type ReactNode } from 'react'
import { accountLocalInput } from '../../lib/account-time'
import { DateTimePicker } from '../date/date-time-picker'
import { useErrorReporter } from '../../errors/error-provider'
import { isFormError } from '../../errors/errors'
import { SettingsSliderIcon } from '../openai-icons'
import { usePreferences } from '../../preferences/preferences-context'
import { message } from './panels'

export function Filters({children, apply, advanced, variant, actions}: {
  children: ReactNode; apply: (data: FormData) => void; advanced?: ReactNode; variant?: 'workspace'; actions?: ReactNode
}) {
  const [expanded, setExpanded] = useState(false)
  const [error, setError] = useState('')
  const report = useErrorReporter()
  const advancedId = useId()
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setError('')
    try {
      apply(new FormData(event.currentTarget))
    } catch (reason) {
      if (isFormError(reason)) setError(message(reason))
      else report(reason)
    }
  }
  return <>
    <form className={variant === 'workspace' ? 'panel-filters workspace-filters' : 'panel-filters'}
      aria-label={variant === 'workspace' ? '筛选记录' : undefined} onSubmit={submit}>
      {variant === 'workspace' ? <>
        <div className="workspace-filter-main">
          <div className="workspace-filter-fields">{children}</div>
          <div className="workspace-filter-actions">
            {actions}
            {advanced && <button type="button" className="chip" aria-expanded={expanded} aria-controls={advancedId}
              onClick={() => setExpanded(!expanded)}><SettingsSliderIcon aria-hidden="true" />更多筛选</button>}
            <button type="submit" className="chip">筛选</button>
          </div>
        </div>
        {advanced && <div className="workspace-filter-fields workspace-filter-extra" id={advancedId} hidden={!expanded}
          onInvalid={event => {
            const field = event.target
            if (expanded || !(field instanceof HTMLInputElement)) return
            event.preventDefault()
            setExpanded(true)
            requestAnimationFrame(() => field.reportValidity())
          }}>{advanced}</div>}
      </> : <>{children}<button type="submit" className="chip"><SettingsSliderIcon />筛选</button></>}
    </form>
    {error && <p className="error" role="alert">{error}</p>}
  </>
}

export function TimeRange({from,until,labelPrefix='',endLabel='结束时间（不含）'}: {
  from?:bigint;until?:bigint;labelPrefix?:string;endLabel?:string
}) {
  const {timezone} = usePreferences()
  return <>
    <DateTimePicker key={'from-' + timezone} mode="date-time" label={labelPrefix + '开始时间'} name="from" timezone={timezone}
      defaultValue={from ? accountLocalInput(from, timezone) : ''} />
    <DateTimePicker key={'until-' + timezone} mode="date-time" label={labelPrefix + endLabel} name="until" timezone={timezone}
      defaultValue={until ? accountLocalInput(until, timezone) : ''} />
  </>
}
