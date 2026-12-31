import { t } from '../../../web/src/shared/i18n'
import type { AutomationDraft } from './use-automations'

export const presets = (): (AutomationDraft & { icon: string })[] => [
  {
    title: t('automations.preset.daily'), icon: '📰',
    prompt: t('automations.preset.dailyPrompt'),
    expression: '0 9 * * *',
  },
  {
    title: t('automations.preset.tasks'), icon: '📋',
    prompt: t('automations.preset.tasksPrompt'),
    expression: '0 9 * * 1-5',
  },
  {
    title: t('automations.preset.files'), icon: '🗂️',
    prompt: t('automations.preset.filesPrompt'),
    expression: '0 16 * * 5',
  },
  {
    title: t('automations.preset.review'), icon: '📆',
    prompt: t('automations.preset.reviewPrompt'),
    expression: '0 16 * * 5',
  },
  {
    title: t('automations.preset.progress'), icon: '📊',
    prompt: t('automations.preset.progressPrompt'),
    expression: '0 12 * * 1-5',
  },
  {
    title: t('automations.preset.nextWeek'), icon: '🗓️',
    prompt: t('automations.preset.nextWeekPrompt'),
    expression: '0 17 * * 0',
  },
  {
    title: t('automations.preset.alerts'), icon: '🔔',
    prompt: t('automations.preset.alertsPrompt'),
    expression: '',
    trigger: { case: 'inbox', value: {} },
  },
  {
    title: t('automations.preset.email'), icon: '📧',
    prompt: t('automations.preset.emailPrompt'),
    expression: '',
    trigger: { case: 'imap', value: {} },
  },
]

export function emptyAutomationDraft(): AutomationDraft {
  return { title: '', prompt: '', expression: '' }
}
