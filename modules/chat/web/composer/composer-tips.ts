import type { ContextType } from 'react'
import type { PlainTag } from '../../../../web/src/shared/i18n'
import type { ComposerEnvironment } from './composer-environment'
import type { ComposerProps } from './composer-props'

export function pickComposerTip(
  {commands = [], compact, conversationId, personal, plan}: ComposerProps,
  {asr, mobile, temporary}: ContextType<typeof ComposerEnvironment>,
  showUsage: boolean,
  smartPunctuation: boolean,
) {
  const touch = window.matchMedia('(pointer: coarse)').matches
  const narrow = compact && (mobile || touch)
  const tips: PlainTag[] = [
    'chat.composer.tip.commands', 'chat.composer.tip.skills', 'chat.composer.tip.pages', 'chat.composer.tip.files',
    'chat.composer.tip.devices', 'chat.composer.tip.preview', 'chat.composer.tip.multiFile', 'chat.composer.tip.library',
  ]
  if (!temporary) tips.push('chat.composer.tip.chats')
  if (showUsage) tips.push('chat.composer.tip.usage')
  if (touch) tips.push('chat.composer.tip.touchNewline')
  if (conversationId) {
    tips.push('chat.composer.tip.new', 'chat.composer.tip.quote', 'chat.composer.tip.withdraw')
    if (temporary) tips.push('chat.composer.tip.save')
    else tips.push('chat.composer.tip.time')
  }
  if (personal) tips.push('chat.composer.tip.avatar', 'chat.composer.tip.activity', 'chat.composer.tip.react')

  if (narrow) {
    tips.push('chat.composer.tip.shortModel', 'chat.composer.tip.shortAttach')
  } else {
    tips.push('chat.composer.tip.model', 'chat.composer.tip.resume', 'chat.composer.tip.attach')
    if (asr) tips.push('chat.composer.tip.replace')
    if (plan && !plan.disabled) tips.push('chat.composer.tip.planMode')
    if (smartPunctuation) tips.push('chat.composer.tip.arrow', 'chat.composer.tip.undoPunctuation')
    const available = (id: string) => commands.some(command => command.id === id && !command.disabled)
    if (available('inspect-context')) tips.push('chat.composer.tip.context')
    if (available('compact')) tips.push('chat.composer.tip.compact')
    if (available('fold')) tips.push('chat.composer.tip.fold')
    if (available('fork')) tips.push('chat.composer.tip.fork', 'chat.composer.tip.branch')
    if (available('terminal')) tips.push('chat.composer.tip.terminal')
    if (!touch) {
      tips.push('chat.composer.tip.newline', 'chat.composer.tip.drop', 'chat.composer.tip.paste',
        'chat.composer.tip.navigate', 'chat.composer.tip.dismiss',
        /Mac|iPhone|iPad/.test(navigator.platform) ? 'chat.composer.tip.searchMac' : 'chat.composer.tip.search')
      if (asr) tips.push('chat.composer.tip.dictate')
      if (conversationId) tips.push('chat.composer.tip.stop')
    }
  }
  return tips[Math.floor(Math.random() * tips.length)]
}
