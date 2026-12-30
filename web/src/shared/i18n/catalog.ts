import admin from './messages/admin'
import app from './messages/app'
import auth from './messages/auth'
import automations from './messages/automations'
import billing from './messages/billing'
import calendar from './messages/calendar'
import chat from './messages/chat'
import common from './messages/common'
import connections from './messages/connections'
import containers from './messages/containers'
import documents from './messages/documents'
import errors from './messages/errors'
import face from './messages/face'
import knowledge from './messages/knowledge'
import library from './messages/library'
import personalAgent from './messages/personal-agent'
import settings from './messages/settings'
import shared from './messages/shared'
import sharing from './messages/sharing'
import table from './messages/table'

export const catalogs = {
  admin,
  app,
  auth,
  automations,
  billing,
  calendar,
  chat,
  common,
  connections,
  containers,
  documents,
  errors,
  face,
  knowledge,
  library,
  personalAgent,
  settings,
  shared,
  sharing,
  table,
}

export const messages = {
  ...admin,
  ...app,
  ...auth,
  ...automations,
  ...billing,
  ...calendar,
  ...chat,
  ...common,
  ...connections,
  ...containers,
  ...documents,
  ...errors,
  ...face,
  ...knowledge,
  ...library,
  ...personalAgent,
  ...settings,
  ...shared,
  ...sharing,
  ...table,
}
