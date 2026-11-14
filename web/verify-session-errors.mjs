import assert from 'node:assert/strict'

const tokenKey = 'clara-session'
const endpoint = method => '**/clara.v1.CloudService/' + method
const failure = (status, code, message = 'fixture failure') => ({
  status,
  contentType: 'application/json',
  body: JSON.stringify({code, message}),
})

export async function verifySessionErrors(browser, base, viewport, mobile, admin, screenshot, rpc) {
  async function open(tokens = {}) {
    const context = await browser.newContext({viewport, hasTouch: mobile, colorScheme: 'dark'})
    await context.addInitScript(({local, session}) => {
      if (local) localStorage.setItem('clara-session', local)
      if (session) sessionStorage.setItem('clara-session', session)
    }, tokens)
    const page = await context.newPage()
    page.setDefaultTimeout(8000)
    return {context, page}
  }
  async function saved(page) {
    return page.evaluate(key => ({local: localStorage.getItem(key), session: sessionStorage.getItem(key)}), tokenKey)
  }
  const recovery = page => page.getByRole('heading', {name: '暂时无法恢复会话', exact: true})
  const alerts = page => page.locator('.global-error')
  const login = page => page.getByRole('button', {name: '登录', exact: true})
  const adminPage = page => page.getByRole('heading', {name: '审计记录', exact: true})

  // A completed Clara reply clears the earlier failure notice without deleting its record.
  {
    async function request(method, data, token) {
      const response = await rpc(method, data, token)
      if (!response.ok) assert.fail(`${method}: ${response.status} ${await response.text()}`)
      return response.json()
    }
    const {token} = await request('Register', {
      email: `${browser.browserType().name()}-${viewport.width}@run-recovery.test`, password: 'run-recovery-test-password',
    })
    const {presentation: {id}} = await request('GetClara', {}, token)
    const {context, page} = await open({local: token})
    try {
      const input = page.getByRole('textbox', {name: '发送消息', exact: true})
      const send = async text => {
        await input.fill(text)
        await page.getByRole('button', {name: '发送消息', exact: true}).click()
      }
      const timeline = page.locator('.clara-chat .timeline')
      const notice = timeline.getByText('运行未完成。请检查模型或服务状态后重试。', {exact: true})
      await page.goto(`${base}/#chat=${encodeURIComponent(id)}`)
      await send('FAIL_RUN_TEST')
      await notice.waitFor()

      const prompt = '失败后成功的回复'
      const completed = page.waitForResponse(async response => {
        if (!response.ok() || !response.url().endsWith('/GetClaraTimeline')) return false
        const {messages, turns} = await response.json()
        const reply = messages?.find(message => message.role === 'assistant' && message.text === `Clara 演示回复：${prompt}`)
        return reply && turns?.some(turn => turn.id === reply.turnId && turn.state === 'completed')
      })
      await send(prompt)
      const {turns} = await (await completed).json()
      assert(turns.some(turn => turn.state === 'failed' && turn.error), '保留失败轮次的服务端记录')
      const reply = timeline.getByText(`Clara 演示回复：${prompt}`, {exact: true})
      await reply.waitFor()
      await notice.waitFor({state: 'detached'})

      await page.reload()
      await reply.waitFor()
      assert.equal(await notice.count(), 0, '刷新后不重新显示旧错误')
      await send('FAIL_RUN_TEST')
      await notice.waitFor()
      assert.equal(await notice.count(), 1, '再次失败时只显示当前错误')
    } finally {
      await context.close()
    }
  }

  for (const [name, response] of [
    ['offline', null],
    ['timeout', failure(504, 'deadline_exceeded')],
    ['internal', failure(500, 'internal')],
    ['unavailable', failure(503, 'unavailable')],
    ['forbidden', failure(403, 'permission_denied', '需要权限')],
    ['gateway', {status: 502, contentType: 'text/html', body: '<h1>Bad Gateway</h1>'}],
  ]) {
    const tokens = name === 'unavailable' ? {local: '1'.repeat(64), session: admin.token} : {local: admin.token}
    const expected = {local: tokens.local, session: tokens.session ?? null}
    const {context, page} = await open(tokens)
    try {
      let retry = false
      let release
      const held = new Promise(resolve => {release = resolve})
      let retryStarted
      const started = new Promise(resolve => {retryStarted = resolve})
      await page.route(endpoint('GetAccount'), async route => {
        if (!retry) {
          if (response) await route.fulfill(response)
          else await route.abort('failed')
          return
        }
        retryStarted()
        await held
        await route.continue()
      })
      await page.goto(base + '/admin/audit')
      await recovery(page).waitFor()
      await alerts(page).waitFor()
      assert.deepEqual(await saved(page), expected, name)
      assert.equal(await login(page).count(), 0, name)
      if (name === 'offline' && screenshot) await page.screenshot({path: screenshot})
      retry = true
      await page.getByRole('button', {name: '重试', exact: true}).click()
      await started
      assert(await page.getByRole('button', {name: '正在重试…', exact: true}).isDisabled())
      release()
      await adminPage(page).waitFor()
      assert.equal(new URL(page.url()).pathname, '/admin/audit')
      assert.deepEqual(await saved(page), expected)
    } finally {
      await context.close()
    }
  }

  for (const impersonation of [false, true]) {
    const invalid = '0'.repeat(64)
    const {context, page} = await open(impersonation ? {local: admin.token, session: invalid} : {local: invalid})
    try {
      await page.goto(base)
      await login(page).waitFor()
      assert.deepEqual(await saved(page), {local: impersonation ? admin.token : null, session: null})
      await page.getByText('登录信息无效或已过期', {exact: true}).waitFor()
    } finally {
      await context.close()
    }
  }

  for (const oldResult of ['failure', 'success']) {
    const {context, page} = await open({local: '0'.repeat(64)})
    try {
      let release
      const held = new Promise(resolve => {release = resolve})
      let received
      const requested = new Promise(resolve => {received = resolve})
      let calls = 0
      await page.route(endpoint('GetAccount'), async route => {
        if (++calls > 1) return route.continue()
        received()
        await held
        await route.fulfill(oldResult === 'failure' ? failure(401, 'unauthenticated') : {
          status: 200, contentType: 'application/json',
          body: JSON.stringify({account: {...admin.account, id: 'obsolete', admin: false}}),
        })
      })
      await page.goto(base + '/admin/audit')
      await requested
      await page.evaluate(value => localStorage.setItem('clara-session', value), admin.token)
      release()
      await adminPage(page).waitFor()
      assert.deepEqual(await saved(page), {local: admin.token, session: null})
      assert.equal(await alerts(page).count(), 0)
      assert.equal(calls, 2)
    } finally {
      await context.close()
    }
  }

  for (const valid of [true, false]) {
    const {context, page} = await open({local: admin.token})
    try {
      let calls = 0
      const grant = 'fixture-grant'
      await page.route(endpoint('RedeemLoginLink'), async route => {
        assert.equal(route.request().postDataJSON().grant, grant)
        calls++
        await route.fulfill(calls === 1 ? failure(503, 'unavailable') : valid ? {
          status: 200, contentType: 'application/json', body: JSON.stringify(admin),
        } : failure(401, 'unauthenticated'))
      })
      await page.goto(base + '/admin/audit#login-link=' + grant)
      await page.getByRole('heading', {name: '暂时无法完成链接登录', exact: true}).waitFor()
      assert.equal(calls, 1)
      assert.deepEqual(await saved(page), {local: admin.token, session: null})
      assert.equal(await page.getByText('登录链接已使用、已过期或无效', {exact: true}).count(), 0)
      await page.getByRole('button', {name: '重试', exact: true}).click()
      if (valid) {
        await adminPage(page).waitFor()
        assert.deepEqual(await saved(page), {local: admin.token, session: admin.token})
      } else {
        await login(page).waitFor()
        await page.getByText('登录链接已使用、已过期或无效', {exact: true}).waitFor()
        assert.deepEqual(await saved(page), {local: admin.token, session: null})
      }
      assert.equal(calls, 2)
    } finally {
      await context.close()
    }
  }

  // Login errors share the global queue; invalid credentials stay next to the form.
  {
    const {context, page} = await open()
    try {
      await page.route(endpoint('GetAuthMethods'), route => route.fulfill(failure(503, 'unavailable')))
      let response = failure(503, 'unavailable')
      let calls = 0
      await page.route(endpoint('Login'), route => {
        calls++
        return route.fulfill(response)
      })
      await page.goto(base)
      await alerts(page).waitFor()
      await page.getByLabel('邮箱', {exact: true}).fill('admin@example.test')
      await page.getByLabel('密码', {exact: true}).fill('invalid-password')
      async function submit(next) {
        response = next
        const finished = page.waitForResponse('**/clara.v1.CloudService/Login')
        await login(page).click()
        await finished
        await page.waitForFunction(() => !document.querySelector('button.primary').disabled)
      }
      await submit(failure(503, 'unavailable'))
      assert.equal(await alerts(page).count(), 1)
      await submit(failure(504, 'deadline_exceeded'))
      await page.getByText('请求超时，请重试', {exact: true}).waitFor()
      await submit(failure(500, 'internal'))
      await page.getByText('服务暂时异常，请稍后重试', {exact: true}).waitFor()
      assert.equal(await alerts(page).count(), 3)
      await submit(failure(403, 'permission_denied', '操作权限不足'))
      await page.getByText('操作权限不足', {exact: true}).waitFor()
      assert.equal(await alerts(page).count(), 3)
      assert.equal(await page.getByText('暂时无法连接服务，请检查网络后重试', {exact: true}).count(), 0)
      for (const theme of ['light', 'dark']) {
        await page.evaluate(value => {document.documentElement.dataset.theme = value}, theme)
        assert(await alerts(page).first().isVisible())
        assert((await page.evaluate(() => document.documentElement.scrollWidth)) <= viewport.width)
      }
      while (await alerts(page).count()) await page.getByRole('button', {name: '关闭错误', exact: true}).first().click()
      await submit(failure(408, 'canceled'))
      assert.equal(await alerts(page).count(), 0)
      await submit(failure(401, 'unauthenticated'))
      await page.locator('.login-card [role="alert"]').getByText('登录信息无效或已过期').waitFor()
      assert.equal(await alerts(page).count(), 0)
      assert.equal(calls, 6)
    } finally {
      await context.close()
    }
  }

  // Navigating away cancels a pending panel request without a global error.
  {
    const {context, page} = await open({local: admin.token})
    try {
      let release
      const held = new Promise(resolve => {release = resolve})
      let received
      const requested = new Promise(resolve => {received = resolve})
      let completed
      const finished = new Promise(resolve => {completed = resolve})
      await page.route(endpoint('ListAccounts'), async route => {
        received()
        await held
        await route.fulfill(failure(503, 'unavailable')).catch(() => {})
        completed()
      })
      await page.goto(base + '/admin/accounts')
      await requested
      if (mobile) await page.getByRole('button', {name: '展开导航', exact: true}).click()
      await page.getByRole('navigation', {name: '后台管理'}).getByRole('button', {name: '审计记录', exact: true}).click()
      await adminPage(page).waitFor()
      release()
      await finished
      assert.equal(await alerts(page).count(), 0)
      assert.deepEqual(await saved(page), {local: admin.token, session: null})
    } finally {
      await context.close()
    }
  }

  // Workspace failures and failed logout preserve the active session.
  {
    const {context, page} = await open({local: admin.token})
    try {
      await page.route(endpoint('ListModels'), route => route.fulfill(failure(503, 'unavailable')))
      await page.goto(base)
      await page.locator('.home-greeting h1').waitFor()
      await alerts(page).waitFor()
      assert.deepEqual(await saved(page), {local: admin.token, session: null})
      await page.getByRole('button', {name: '关闭错误', exact: true}).click()
      if (mobile) await page.getByRole('button', {name: '展开导航', exact: true}).click()
      await page.getByRole('button', {name: '账号菜单', exact: true}).click()
      await page.route(endpoint('Logout'), route => route.fulfill(failure(503, 'unavailable')))
      await page.getByRole('button', {name: '退出登录', exact: true}).click()
      await alerts(page).waitFor()
      assert.deepEqual(await saved(page), {local: admin.token, session: null})
      assert.equal(await login(page).count(), 0)
    } finally {
      await context.close()
    }
  }

  // A request failure in an open dialog remains visible above the dialog.
  {
    const {context, page} = await open({local: admin.token})
    try {
      await page.goto(base + '/admin/accounts')
      await page.getByRole('button', {name: '新建账号', exact: true}).click()
      const dialog = page.getByRole('dialog', {name: '新建账号', exact: true})
      await dialog.getByLabel('账号邮箱', {exact: true}).fill('fixture@example.test')
      await dialog.getByLabel('初始密码', {exact: true}).fill('fixture-password')
      await page.route(endpoint('CreateAccount'), route => route.fulfill(failure(500, 'internal')))
      await dialog.getByRole('button', {name: '保存', exact: true}).click()
      await alerts(page).waitFor()
      assert.equal(await dialog.locator('.panel-edit [role="alert"]').count(), 0)
      assert(await dialog.isVisible())
      assert(await page.locator('.global-errors').evaluate(element => element.matches(':popover-open')))
      const box = await alerts(page).boundingBox()
      assert(box && box.x >= 0 && box.x + box.width <= viewport.width)
      await page.getByRole('button', {name: '关闭错误', exact: true}).click()
      assert.equal(await alerts(page).count(), 0)
      assert(await dialog.isVisible())
      await page.unroute(endpoint('CreateAccount'))
      await page.route(endpoint('CreateAccount'), route => route.fulfill(failure(400, 'invalid_argument', '邮箱不可用')))
      await dialog.getByRole('button', {name: '保存', exact: true}).click()
      await dialog.locator('.panel-edit [role="alert"]').getByText('邮箱不可用').waitFor()
      assert.equal(await alerts(page).count(), 0)
    } finally {
      await context.close()
    }
  }
}
