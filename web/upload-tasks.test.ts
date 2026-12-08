import { expect, test } from 'bun:test'
import { DisplayError } from './src/errors'
import { createUploadTaskStore } from './src/upload-task-store'

const file = new File(['test'], '附件.txt')

test('failed uploads retain their file and identity while other uploads finish', async () => {
  const store = createUploadTaskStore(() => {})
  const attempts: string[] = []
  const response = Promise.withResolvers<void>()
  store.start({file, key:'page', run:async ({id, file: original, onProgress}) => {
    expect(original).toBe(file)
    attempts.push(id)
    if (attempts.length === 1) throw new DisplayError('容量不足')
    onProgress(42)
    await response.promise
    onProgress('processing')
  }})
  await Promise.resolve()

  const [failed] = store.getSnapshot()
  expect(failed).toMatchObject({status:'failed', error:'容量不足'})
  store.start({file:new File([], '其他文件.txt'), run:async () => {}})
  store.retry(failed.id)
  store.retry(failed.id)
  store.start({file, key:'page', run:async () => {throw new Error('overlapping upload')}})

  expect(attempts).toEqual([failed.id, failed.id])
  expect(store.busy('page')).toBe(true)
  expect(store.getSnapshot()[0]).toMatchObject({status:'uploading', progress:42})
  response.resolve()
  await response.promise
  expect(store.getSnapshot()[0].status).toBe('processing')
  await Promise.resolve()
  expect(store.getSnapshot().map(task => task.status)).toEqual(['succeeded', 'succeeded'])
  expect(store.busy('page')).toBe(false)

  store.start({file, run:async () => {}})
  expect(store.getSnapshot()).toHaveLength(1)
  await Promise.resolve()
  store.dismiss()
  expect(store.getSnapshot()).toEqual([])
})

test('refresh errors are reported after success without making uploads retryable', async () => {
  const reports: unknown[] = []
  const store = createUploadTaskStore(reason => reports.push(reason))
  const refreshError = new Error('refresh failed')
  store.start({file, run:async () => 'saved', onSuccess:async result => {
    expect(result).toBe('saved')
    throw refreshError
  }})
  await Promise.resolve()
  await Promise.resolve()
  const [task] = store.getSnapshot()
  store.retry(task.id)
  expect(task.status).toBe('succeeded')
  expect(reports).toEqual([refreshError])
})

test('reset aborts in-flight work and ignores its progress and completion', async () => {
  const store = createUploadTaskStore(() => {})
  const response = Promise.withResolvers<void>()
  let signal: AbortSignal | undefined
  let succeeded = false
  store.start({file, run:async attempt => {
    signal = attempt.signal
    await response.promise
    attempt.onProgress('processing')
  }, onSuccess:() => {succeeded = true}})
  store.dismiss()
  expect(store.getSnapshot()).toHaveLength(1)
  store.reset()
  expect(signal?.aborted).toBe(true)
  response.resolve()
  await response.promise
  await Promise.resolve()
  expect(store.getSnapshot()).toEqual([])
  expect(succeeded).toBe(false)
})
