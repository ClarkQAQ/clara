import { Bell } from 'lucide-react'
import { lazy, useState } from 'react'
import type { ModulePageProps, WorkspaceDestination } from '../../../web/src/app/shell/module-pages'
import { t } from '../../../web/src/shared/i18n'
import type { CalendarView } from './calendar-date'
import { loadCalendarPage } from './modules.gen'

const CalendarPage = lazy(loadCalendarPage)

function Reminders({section, navigate}: ModulePageProps) {
  const [date, select] = useState<string>()
  const [view, setView] = useState<CalendarView>('month')
  if (section !== 'calendar' && section !== 'reminders') return null
  return <CalendarPage date={date} select={select} view={view} setView={setView} section={section} choose={navigate} />
}

export const reminders: WorkspaceDestination = {
  routes: ['reminders', 'calendar'],
  label: () => t('app.reminders'),
  icon: Bell,
  Page: Reminders,
}
