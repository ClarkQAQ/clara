import { expect, test } from 'bun:test'
import { backupFilename, backupImportForm, backupSectionLabels, readBackupReport } from './src/admin-backup-request'
import { errorMessage } from './src/errors'

test('previews every category only when the multipart selection is omitted', async () => {
  const file = new File(['{}'], 'backup.json', {type: 'application/json'})
  const initial = backupImportForm(file, undefined, false)
  const attached = initial.get('file') as File
  expect(attached.name).toBe(file.name)
  expect(await attached.text()).toBe('{}')
  expect(initial.has('sections')).toBe(false)
  expect(initial.has('fingerprint')).toBe(false)
  expect(initial.get('overwrite')).toBe('false')

  const selected = backupImportForm(file, ['models', 'model_channels'], true, 'updated')
  expect(JSON.parse(String(selected.get('sections')))).toEqual(['models', 'model_channels'])
  expect(selected.get('fingerprint')).toBe('updated')
  expect(selected.get('overwrite')).toBe('true')
})

test('a changed import returns a fresh report and other failures remain errors', async () => {
  const report = {available: ['models'], sections: [], issues: [], fingerprint: 'latest'}
  expect(await readBackupReport(Response.json(report))).toEqual({changed: false, report})
  expect(await readBackupReport(Response.json(report, {
    status: 409, headers: {'Clara-Error-Code': 'backup_changed'},
  }))).toEqual({changed: true, report})
  try {
    await readBackupReport(new Response('Import is blocked', {status: 409, headers: {'Clara-Error-Code': 'backup_blocked'}}))
    throw new Error('Expected blocked import to fail')
  } catch (error) {
    expect(errorMessage(error)).toBe('请先解决预览中的导入问题')
  }
})

test('billing catalog selection is independent of runtime settings', () => {
  expect(backupSectionLabels.billing_catalog).toBe('订阅与充值配置')
  const selected = backupImportForm(new File(['{}'], 'backup.json'), ['billing_catalog'], false)
  expect(JSON.parse(String(selected.get('sections')))).toEqual(['billing_catalog'])
})

test('backup downloads use the server timestamp with a safe fallback', () => {
  const filename = 'clara-cloud-backup-20261206-020304.json'
  expect(backupFilename(`attachment; filename="${filename}"`)).toBe(filename)
  expect(backupFilename(`attachment; filename=${filename}`)).toBe(filename)
  expect(backupFilename('attachment; filename="different.json"')).toBe('clara-cloud-backup.json')
})
