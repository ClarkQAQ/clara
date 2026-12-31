import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import { promptGroups, promptLabel } from '../timeline/context-prompts'
import type { ConversationContextPrompt } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { ContextSection, Disclosure, DetailBody } from './sections'
import { number, roles, operations } from './metrics'

export function PromptSections({prompts, total}: {prompts: ConversationContextPrompt[]; total: bigint}) {
  const groups = promptGroups(prompts)
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const allOpen = expanded.size === groups.size
  return <ContextSection title={t('chat.prompts.active')} actions={groups.size > 1 && <button type="button" className="chip" onClick={() => {
    setExpanded(allOpen ? new Set() : new Set(groups.keys()))
  }}>{allOpen ? t('chat.prompts.collapse') : t('chat.prompts.expand')}</button>}>
    {groups.size ? <div className="context-group">
      {Array.from(groups, ([label, sections]) => <Disclosure key={label} label={t(label)}
        meta={t('chat.prompts.count', { amount: sections.length, characters: number(sections.reduce((sum, s) => sum + s.characters, 0n)) })}
        open={expanded.has(label)} onToggle={open => setExpanded(previous => {
          const next = new Set(previous)
          if (open) next.add(label)
          else next.delete(label)
          return next
        })}>
        {sections.map((section, index) => <div className="context-prompt" key={index}>
          <div className="context-prompt-label">{promptLabel(section)}
            {section.before !== undefined && <small>{section.before > total ? t('chat.prompts.next') : t('chat.prompts.before', { sequence: section.before })}</small>}
          </div>
          <PromptBody section={section} />
        </div>)}
      </Disclosure>)}
    </div> : <p className="context-note">{t('chat.prompts.empty')}</p>}
  </ContextSection>
}

function PromptBody({section}: {section: ConversationContextPrompt}) {
  return <>
    <p className="context-note">{[roles[section.role] ?? section.role, section.source, section.scope].filter(Boolean).join(' · ')}</p>
    <DetailBody text={section.text} truncated={section.truncated} />
  </>
}

export function PromptInjection({changes, tail}: {changes: ConversationContextPrompt[]; tail: boolean}) {
  const first = changes[0]
  const operation = operations[first.operation]
  const label = changes.length > 1 ? t('chat.prompts.injection')
    : operation ? t('chat.prompts.change', { operation, prompt: promptLabel(first) }) : promptLabel(first)
  return <li className="context-injection">
    <Disclosure label={label} meta={[tail ? t('chat.prompts.next') : '', changes.length > 1 ? t('common.itemCount', { count: changes.length }) : ''].filter(Boolean).join(' · ')}>
      {changes.length === 1 ? <PromptBody section={first} /> : <div className="context-group">
        {changes.map((section, index) => <Disclosure key={index}
          label={promptLabel(section)} meta={operations[section.operation] ?? section.operation}>
          <PromptBody section={section} />
        </Disclosure>)}
      </div>}
    </Disclosure>
  </li>
}
