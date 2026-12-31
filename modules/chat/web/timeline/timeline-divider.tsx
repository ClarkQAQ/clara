import type { ReactNode } from 'react'
import { Box, Brain, type LucideIcon } from 'lucide-react'
import type { ModelSelection, ModelSelectionChange } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { ListModelsResponse } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { t } from '../../../../web/src/shared/i18n'
import { defaultEffortLabel, modelReasoningLevels, runtimeLabel, runtimeMode } from '../composer/models/reasoning'

export function TimelineDivider({icon: Icon, children}: {icon: LucideIcon; children: ReactNode}) {
  return <div className="timeline-divider">
    <span className="timeline-divider-label">
      <Icon aria-hidden="true" />{children}
    </span>
  </div>
}

function selectionLabels(selection: ModelSelection, catalog?: ListModelsResponse) {
  const model = catalog?.models.find(item => item.alias === selection.alias)
  const mode = runtimeMode(selection.runtimeMode)
  const level = mode || selection.effort
  const effort = runtimeLabel(mode) || modelReasoningLevels(model).find(item => item.level === level)?.label
    || defaultEffortLabel(level) || t('chat.model.default')
  return {model: model?.displayName || selection.alias || t('chat.model.defaultModel'), level, effort}
}

export function ModelChangeDivider({change, catalog}: {change: ModelSelectionChange; catalog?: ListModelsResponse}) {
  const {previous, current} = change
  if (!previous || !current) return null
  const from = selectionLabels(previous, catalog)
  const to = selectionLabels(current, catalog)
  return <>
    {previous.alias !== current.alias && <TimelineDivider icon={Box}>
      {t('chat.model.changed', from.model === to.model
        ? {from: previous.alias, to: current.alias} : {from: from.model, to: to.model})}
    </TimelineDivider>}
    {from.level !== to.level && <TimelineDivider icon={Brain}>
      {t('chat.model.effortChanged', from.effort === to.effort
        ? {from: from.level || from.effort, to: to.level || to.effort} : {from: from.effort, to: to.effort})}
    </TimelineDivider>}
  </>
}
