import type { ConversationContextMessage, ConversationContextPrompt } from '../../../rpc/cloud/v1/conversations_pb'

const groupLabels: Record<string, string> = {
  core: '核心指令', capabilities: '能力与权限', mode: '协作模式', workspace: '工作区指令',
  resources: '技能与知识', environment: '运行环境', task: '任务与记忆',
}

const promptLabels: Record<string, string> = {
  base: '基础提示词', permissions_instructions: '权限说明', agent_role: '助手角色', context_instructions: '上下文使用规则',
  collaboration_mode: '当前模式', tool_workflow: '工具使用流程', message_history: '消息历史规则',
  communication_style: '沟通风格', face_expression: '表情规则', account_memory: '记忆使用规则',
  account_memory_file: '记忆', global_instructions: '全局指令', workspace_instructions: '工作区说明', workspace_rules: '工作区规则',
  workspace_state: '工作区状态', workspace_updates: '工作区更新', memory_updates: '记忆更新', knowledge_updates: '知识更新',
  knowledge_policy: '知识使用规则', knowledge_sources: '知识来源', shared_skills: '共享技能', calendar_instructions: '日历规则',
  display_name: '名称', identity: '身份信息', agent_identity: '身份信息', search: '搜索规则', coding: '编程规则',
  hashline: '文本编辑规则', commands: '命令运行规则', checklist: '执行清单规则', review: '审查规则',
  plan_questions: '计划提问规则', exploration: '探索规则', plan_child: '子任务规划规则',
  task_assignment: '任务分配', background_terminals: '后台终端', tick_findings: '定时检查结果',
}

const environmentLabels: Record<string, string> = {
  cwd: '工作目录', shell: '命令行环境', current_date: '当前日期', timezone: '时区', filesystem: '文件系统权限',
}

export function promptLabel(prompt: ConversationContextPrompt) {
  const kind = prompt.kind === 'mode_workflow' ? prompt.scope : prompt.kind
  switch (kind) {
    case 'environment': return environmentLabels[prompt.source] ?? '运行环境'
    case 'skills': return prompt.source === 'prompt' ? '技能使用规则' : '技能清单'
    case 'plan': return prompt.source === 'prompt' ? '计划模式规则' : '执行清单'
    case 'goal': return prompt.source === 'prompt' ? '持续目标规则' : '当前持续目标'
    case 'tasks': return prompt.source === 'prompt' ? '子任务规则' : '当前子任务'
    case 'approved_plan': return prompt.source === 'prompt' ? '方案执行规则' : '已批准的方案'
    default: return promptLabels[kind] ?? (kind || '提示词')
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
  return groupBy(prompts, prompt => groupLabels[prompt.group] ?? '其他提示词')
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
