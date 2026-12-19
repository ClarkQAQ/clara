import type { AutomationDraft } from './use-automations'

export const presets: (AutomationDraft & { icon: string })[] = [
  {
    title: '每日简报', icon: '📰',
    prompt: '每天汇总我关注的事项和待跟进的工作。',
    expression: '0 9 * * *',
  },
  {
    title: '检查待办', icon: '📋',
    prompt: '检查尚未完成的任务，列出下一步和需要我确认的问题。',
    expression: '0 9 * * 1-5',
  },
  {
    title: '整理文件', icon: '🗂️',
    prompt: '查看资料空间的近期文件，列出需要归类的文件。',
    expression: '0 16 * * 5',
  },
  {
    title: '每周回顾', icon: '📆',
    prompt: '整理本周已完成的工作、未解决的问题和下周计划。',
    expression: '0 16 * * 5',
  },
  {
    title: '进度检查', icon: '📊',
    prompt: '回顾最近的 Agent 会话，汇总工作进度和阻塞。',
    expression: '0 12 * * 1-5',
  },
  {
    title: '准备下周', icon: '🗓️',
    prompt: '根据近期任务给出下周的工作安排建议。',
    expression: '0 17 * * 0',
  },
  {
    title: '处理系统告警', icon: '🔔',
    prompt: '收到系统告警后，汇总异常现象和已知影响，列出需要跟进的事项。',
    expression: '',
    trigger: { case: 'inbox', value: {} },
  },
  {
    title: '整理新邮件', icon: '📧',
    prompt: '收到新邮件后，概述邮件内容，列出需要回复或跟进的事项。',
    expression: '',
    trigger: { case: 'imap', value: {} },
  },
]

export function emptyAutomationDraft(): AutomationDraft {
  return { title: '', prompt: '', expression: '' }
}
