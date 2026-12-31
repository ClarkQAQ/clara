import { t, useLocale } from '../../../../../web/src/shared/i18n'
import { memo, useState } from 'react'
import { Circle, CircleCheck, ListChecks } from 'lucide-react'
import { ChevronRightIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { type PlanStep, stepLabels } from '../process/process-items'
import { FoldContent } from '../fold-content'

export const PlanChecklist = memo(function PlanChecklist({steps, current, live}: {steps: PlanStep[]; current: boolean; live: boolean}) {
  useLocale()
  const [expanded, setExpanded] = useState(false)
  return <div className="plan-update">
    {!current && <button type="button" className="turn-activity" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      <ListChecks aria-hidden="true" />{t('chat.prompt.steps')}
      <span>{steps.filter(item => item.status === 'completed').length}/{steps.length}</span>
      <ChevronRightIcon className="disclosure-chevron" />
    </button>}
    <FoldContent open={current || expanded}>
      <ol className="plan-checklist" aria-label={t('chat.prompt.steps')} data-live={live || undefined}>
        {steps.map(({step, status}, index) => <li key={index} data-status={status}>
          <span role="img" aria-label={t(stepLabels[status])}>
            {status === 'completed' ? <CircleCheck /> : status === 'pending' ? <Circle /> :
              <span className="plan-dots"><i /><i /><i /><i /></span>}
          </span>
          <span>{step}</span>
        </li>)}
      </ol>
    </FoldContent>
  </div>
})
