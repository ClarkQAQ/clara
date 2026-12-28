import chat from '../../../../shared/i18n/messages/chat'
import { t, type PlainTag } from '../../../../shared/i18n'

export function isTerminalTool(name?: string) {
  return name?.startsWith('clara__terminal__') ?? false
}

export function terminalFrame(output: string): {terminal?: string; output?: string; skipped?: number} | undefined {
  try {
    return JSON.parse(output)
  } catch {
    const terminal = /"terminal":"(term_[a-zA-Z0-9_-]+)"/.exec(output)?.[1]
    return terminal ? {terminal} : undefined
  }
}

export function prettyInput(input: string, shell: boolean) {
  try {
    const value = JSON.parse(input)
    if (typeof value?.code === 'string') return value.code
    if (shell && typeof value?.command === 'string') return '$ ' + value.command
    if (shell && typeof value?.cmd === 'string') {
      const workdir = value.workdir ? t('chat.tool.cwd', { path: value.workdir }) : ''
      return workdir + '$ ' + value.cmd
    }
    return JSON.stringify(value, null, 2)
  } catch {
    return input
  }
}

export function actionName(name: string) {
  const key = 'chat.actionName.' + name
  return Object.hasOwn(chat, key) ? t(key as PlainTag) : undefined
}
