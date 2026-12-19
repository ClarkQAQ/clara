import { useState } from 'react'
import { promptGroups, promptLabel } from '../timeline/context-prompts'
import type { ConversationContextPrompt } from '../../../rpc/cloud/v1/conversations_pb'
import { ContextSection, Disclosure, DetailBody } from './sections'
import { number, roles, operations } from './metrics'

export function PromptSections({prompts, total}: {prompts: ConversationContextPrompt[]; total: bigint}) {
  const groups = promptGroups(prompts)
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const allOpen = expanded.size === groups.size
  return <ContextSection title="当前生效的提示词" actions={groups.size > 1 && <button type="button" className="chip" onClick={() => {
    setExpanded(allOpen ? new Set() : new Set(groups.keys()))
  }}>{allOpen ? '全部折叠' : '全部展开'}</button>}>
    {groups.size ? <div className="context-group">
      {Array.from(groups, ([label, sections]) => <Disclosure key={label} label={label}
        meta={sections.length + ' 项 · ' + number(sections.reduce((sum, s) => sum + s.characters, 0n)) + ' 字'}
        open={expanded.has(label)} onToggle={open => setExpanded(previous => {
          const next = new Set(previous)
          if (open) next.add(label)
          else next.delete(label)
          return next
        })}>
        {sections.map((section, index) => <div className="context-prompt" key={index}>
          <div className="context-prompt-label">{promptLabel(section)}
            {section.before !== undefined && <small>{section.before > total ? '下次请求' : '消息 #' + section.before + ' 前'}</small>}
          </div>
          <PromptBody section={section} />
        </div>)}
      </Disclosure>)}
    </div> : <p className="context-note">没有提示词。</p>}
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
  const label = changes.length === 1 ? (operations[first.operation] ?? '') + promptLabel(first) : '提示词注入'
  return <li className="context-injection">
    <Disclosure label={label} meta={[tail ? '下次请求' : '', changes.length > 1 ? changes.length + ' 项' : ''].filter(Boolean).join(' · ')}>
      {changes.length === 1 ? <PromptBody section={first} /> : <div className="context-group">
        {changes.map((section, index) => <Disclosure key={index}
          label={promptLabel(section)} meta={operations[section.operation] ?? section.operation}>
          <PromptBody section={section} />
        </Disclosure>)}
      </div>}
    </Disclosure>
  </li>
}
