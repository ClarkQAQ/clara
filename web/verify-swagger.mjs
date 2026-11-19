import assert from 'node:assert/strict'

export async function verifySwagger(browser, {base, account, token}) {
  const page = await browser.newPage()
  const errors = []
  const externalRequests = []
  page.on('pageerror', error => errors.push(error.message))
  page.on('console', message => {
    if (message.type() === 'error') errors.push(message.text())
  })
  page.on('request', request => {
    if (new URL(request.url()).origin !== base) externalRequests.push(request.url())
  })

  try {
    const specResponse = page.waitForResponse(`${base}/api/rpc/swagger/api.json`)
    await page.goto(`${base}/api/rpc/swagger`)
    assert.equal(page.url(), `${base}/api/rpc/swagger/`)
    assert.equal(await page.title(), 'Clara Cloud API 文档')
    const spec = await (await specResponse).json()
    const operation = method => page.locator(`api-request[path$="/${method}"]`)
    const tryButton = method => operation(method).getByRole('button', {name: 'TRY', exact: true})
    const auth = page.locator('section#auth')

    await auth.locator('input').fill(`Bearer ${token}`)
    await auth.getByRole('button', {name: 'SET', exact: true}).click()

    const tryRPC = async (method, authorization, service = 'CloudService') => {
      await operation(method).locator('textarea.request-body-param-user-input').fill('{}')
      const url = `${base}/api/rpc/clara.v1.${service}/${method}`
      const response = page.waitForResponse(url)
      await tryButton(method).click()
      const result = await response
      const headers = await result.request().allHeaders()
      assert.equal(headers.authorization, authorization)
      assert.equal(headers['connect-protocol-version'], '1')
      assert.equal(result.status(), 200, await result.text())
      return result.json()
    }

    assert.equal((await tryRPC('GetAuthMethods')).registration, true)
    assert.equal((await tryRPC('GetAccount', `Bearer ${token}`)).account.id, account.id)
    assert.deepEqual((await tryRPC('ListSpaces', `Bearer ${token}`, 'KnowledgeSpacesService')).spaces ?? [], [])

    const timeline = operation('GetTimeline')
    const cursor = spec.definitions.v1GetTimelineRequest.properties.before
    const cursorDocumentation = cursor.title || cursor.description
    assert.ok(cursorDocumentation)
    await timeline.getByRole('button', {name: 'SCHEMA', exact: true}).click()
    await timeline.locator('schema-tree').getByText(cursorDocumentation).waitFor()

    const streams = Object.entries(spec.paths).filter(([, {post}]) =>
      post.produces?.some(type => type.startsWith('application/connect+')),
    )
    assert.deepEqual(streams.map(([path]) => path.split('/').at(-1)).sort(), [
      'ExportAudit', 'ExportRequestLogs', 'ListSkills', 'WatchClara',
      'WatchConversation', 'WatchConversationWorkspace', 'WatchPage', 'WatchRequestLogs',
    ])
    for (const [path] of streams) {
      const method = path.split('/').at(-1)
      await operation(method).waitFor({state: 'attached'})
      assert.equal(await tryButton(method).count(), 0, method)
    }

    const persisted = await page.evaluate(token =>
      [localStorage, sessionStorage].some(storage =>
        Object.values(storage).some(value => value.includes(token)),
      ), token,
    )
    assert.equal(persisted, false)
    await page.reload()
    assert.equal(await auth.locator('input').inputValue(), '')
    assert.deepEqual(externalRequests, [])
    assert.deepEqual(errors, [])
  } finally {
    await page.close()
  }
}
