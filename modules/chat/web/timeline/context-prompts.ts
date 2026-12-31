import { t } from '../../../../web/src/shared/i18n'
import type { ConversationContextMessage, ConversationContextPrompt } from '../../../../web/src/rpc/cloud/v1/conversations_pb'

const groupLabels = {
  core: 'chat.prompt.core',
  capabilities: 'chat.prompt.capabilities',
  mode: 'chat.prompt.collaboration',
  workspace: 'chat.prompt.workspace',
  resources: 'chat.prompt.knowledge',
  environment: 'chat.prompt.environment',
  task: 'chat.prompt.tasks',
} as const

const promptLabels: Record<string, string> = {
  get base() { return t('chat.prompt.base') },
  get permissions_instructions() { return t('chat.prompt.permissions') },
  get agent_role() { return t('chat.prompt.assistant') },
  get context_instructions() { return t('chat.prompt.context') },
  get collaboration_mode() { return t('chat.prompt.mode') },
  get tool_workflow() { return t('chat.prompt.tools') },
  codemode: 'Code Mode',
  get terminals() { return t('chat.prompt.terminals') },
  get subagents() { return t('chat.prompt.subagents') },
  get child_messages() { return t('chat.prompt.childMessages') },
  get reply() { return t('chat.prompt.reply') },
  get local_commands() { return t('chat.prompt.localCommands') },
  get connected_device() { return t('chat.prompt.connectedDevice') },
  get interactive_replies() { return t('chat.prompt.interactiveReplies') },
  get message_history() { return t('chat.prompt.history') },
  get communication_style() { return t('chat.prompt.style') },
  get face_expression() { return t('chat.prompt.emoji') },
  get account_memory() { return t('chat.prompt.memoryRules') },
  get account_memory_file() { return t('chat.prompt.memory') },
  get global_instructions() { return t('chat.prompt.global') },
  get workspace_instructions() { return t('chat.prompt.workspaceInfo') },
  get workspace_rules() { return t('chat.prompt.workspaceRules') },
  get workspace_state() { return t('chat.prompt.workspaceState') },
  get workspace_updates() { return t('chat.prompt.workspaceUpdates') },
  get memory_updates() { return t('chat.prompt.memoryUpdates') },
  get knowledge_updates() { return t('chat.prompt.knowledgeUpdates') },
  get knowledge_policy() { return t('chat.prompt.knowledgeRules') },
  get knowledge_sources() { return t('chat.prompt.sources') },
  get shared_skills() { return t('chat.prompt.sharedSkills') },
  get calendar_instructions() { return t('chat.prompt.calendar') },
  get display_name() { return t('common.name') },
  get identity() { return t('chat.prompt.identity') },
  get agent_identity() { return t('chat.prompt.identity') },
  get search() { return t('chat.prompt.search') },
  get coding() { return t('chat.prompt.coding') },
  get editing() { return t('chat.prompt.editing') },
  get hashline() { return t('chat.prompt.editing') },
  get commands() { return t('chat.prompt.command') },
  get checklist() { return t('chat.prompt.checklist') },
  get review() { return t('chat.prompt.review') },
  get questions() { return t('chat.prompt.userQuestions') },
  get swarm() { return t('chat.model.swarmMode') },
  get persistent() { return t('chat.model.persistentMode') },
  get plan_questions() { return t('chat.prompt.questions') },
  get exploration() { return t('chat.prompt.exploration') },
  get plan_child() { return t('chat.prompt.subtaskPlanning') },
  get task_assignment() { return t('chat.prompt.delegation') },
  get background_terminals() { return t('chat.prompt.terminal') },
}

const environmentLabels: Record<string, string> = {
  get cwd() { return t('chat.prompt.cwd') },
  get shell() { return t('chat.prompt.shell') },
  get current_date() { return t('chat.prompt.date') },
  get timezone() { return t('chat.prompt.timezone') },
  get filesystem() { return t('chat.prompt.filesystem') },
}

export function promptLabel(prompt: ConversationContextPrompt) {
  const kind = prompt.kind === 'mode_workflow' ? prompt.scope : prompt.kind
  switch (kind) {
    case 'environment': return environmentLabels[prompt.source] ?? t('chat.prompt.environment')
    case 'skills': return prompt.source === 'prompt' ? t('chat.prompt.skills') : t('chat.prompt.skillList')
    case 'plan': return prompt.source === 'prompt' ? t('chat.prompt.plan') : t('chat.prompt.steps')
    case 'tasks': return prompt.source === 'prompt' ? t('chat.prompt.subtasks') : t('chat.prompt.currentTask')
    case 'approved_plan': return prompt.source === 'prompt' ? t('chat.prompt.implementation') : t('chat.prompt.approved')
    default: return promptLabels[kind] ?? (kind || t('chat.prompt.label'))
  }
}

function groupBy<K>(prompts: ConversationContextPrompt[], key: (prompt: ConversationContextPrompt) => K) {
  const groups = new Map<K, ConversationContextPrompt[]>()
  for (const prompt of prompts) {
    const label = key(prompt)
    const group = groups.get(label)
    if (group) group.push(prompt)
    else groups.set(label, [prompt])
  }
  return groups
}

export function promptGroups(prompts: ConversationContextPrompt[]) {
  return groupBy(prompts, prompt => Object.hasOwn(groupLabels, prompt.group)
    ? groupLabels[prompt.group as keyof typeof groupLabels] : 'chat.prompt.other' as const)
}

type TimelineRow = { message: ConversationContextMessage } | { before: bigint; changes: ConversationContextPrompt[] }

// Injections are read once. Reveal earlier anchors as their messages are paged in.
export function promptTimeline(messages: ConversationContextMessage[], injections: ConversationContextPrompt[], total: bigint) {
  const rows: TimelineRow[] = []
  const changes = groupBy(injections, prompt => prompt.before)
  for (const message of messages) {
    const batch = changes.get(message.index)
    if (batch) rows.push({before: message.index, changes: batch})
    rows.push({message})
  }
  const tail = changes.get(total + 1n)
  if (tail) rows.push({before: total + 1n, changes: tail})
  return rows
}
