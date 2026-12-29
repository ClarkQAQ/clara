import type { useLocalePreference } from './locale-preference'
import { createContext, useContext } from 'react'
import { create } from '@bufbuild/protobuf'
import { defaultAccountTimezone } from '../lib/timezone-options'
import { ComposerSettingsSchema, type ComposerSettings, SidebarSettingsSchema, type AppearanceSettings, type Preferences as AccountPreferences, type SidebarSettings } from '../../rpc/cloud/v1/preferences_pb'
import { defaultAppearance } from './appearance'

export const defaultComposer = () => create(ComposerSettingsSchema, {followupMode: "steer"})
export const defaultSidebar = () =>
  create(SidebarSettingsSchema, {
    sort: 'updated',
    showPinned: true,
    showGroups: true,
    showEmptyGroups: true,
  })

export type ComposerChanges = Partial<Pick<ComposerSettings,
  'followupMode' | 'promptSuggestions' | 'showContextUsage' | 'defaultPlanMode' | 'disablePlanModeOnApproval' | 'showSwarmMode' | 'showPersistentMode'>>

export type TimezonePreference = Pick<AccountPreferences, 'timezone' | 'timezoneVersion'>
type Preferences = {
  language?: ReturnType<typeof useLocalePreference>
  timezone: string
  savedTimezone: string
  timezoneReady: boolean
  timezoneSaving: boolean
  applyTimezone: (value: TimezonePreference) => void
  setTimezone: (timezone: string) => Promise<void>
  composer: ComposerSettings
  setComposer: (changes: ComposerChanges) => Promise<void>
  composerSaving: boolean
  deleteConversationFiles: boolean
  setDeleteConversationFiles: (checked: boolean) => void
  appearance: AppearanceSettings
  sidebar: SidebarSettings
  reducedMotion: boolean
  mode: 'light' | 'dark'
  ready: boolean
  setAppearance: (a: AppearanceSettings) => void
  setSidebar: (s: SidebarSettings) => Promise<void>
}

export const PreferencesContext = createContext<Preferences>({
  timezone: defaultAccountTimezone,
  savedTimezone: defaultAccountTimezone,
  timezoneReady: false,
  timezoneSaving: false,
  applyTimezone: () => {},
  setTimezone: async () => {},
  composer: defaultComposer(),
  setComposer: async () => {},
  composerSaving: false,
  deleteConversationFiles: false,
  setDeleteConversationFiles: () => {},
  appearance: defaultAppearance(),
  sidebar: defaultSidebar(),
  reducedMotion: false,
  mode: 'dark',
  ready: false,
  setAppearance: () => {},
  setSidebar: async () => {},
})

export const usePreferences = () => useContext(PreferencesContext)
