import assert from 'node:assert/strict'
import { chromium, firefox } from 'playwright'

const workspaceWatch = '/WatchConversationWorkspace'
const interruptKey = 'verify-workspace-interrupt'

export function watchedConversation(request) {
  if (!request.url().endsWith(workspaceWatch)) return
  const body = request.postDataBuffer()
  if (body) return JSON.parse(body.subarray(5).toString()).conversationId
}

function waitForRead(page, id) {
  return page.waitForResponse(response => response.ok() && response.url().endsWith('/MarkConversationRead') &&
    response.request().postDataJSON().id === id)
}

export async function verifyConversationActivity(page, { mobile, drawer, token, rpc }) {
  const backgroundTitle = '后台回复验证'
  const foregroundTitle = '当前聊天验证'
  const { conversation: background } = await rpc('CreateConversation', { title: backgroundTitle }, token)
  await rpc('CreateConversation', { title: foregroundTitle }, token)
  const button = name => page.getByRole('button', { name, exact: true })
  const row = page.locator('.recent-row').filter({ has: button(backgroundTitle) })
  const badge = label => row.locator('[aria-label="' + label + '"]')
  const notices = page.getByRole('region', { name: '回复提醒' })
  const openNotice = notices.getByRole('button', { name: '打开回复 ' + backgroundTitle })
  const input = page.getByRole('textbox', { name: '发送消息', exact: true })
  const activate = locator => mobile ? locator.tap() : locator.click()
  const watchWorkspace = () => page.waitForResponse(response => response.ok() && response.url().endsWith(workspaceWatch))

  const destination = new URL('/?verify=activity#chat=' + encodeURIComponent(background.id), page.url()).href
  const loaded = watchWorkspace()
  await page.goto(destination)
  await loaded
  await page.locator('.topbar-title').getByText(backgroundTitle, { exact: true }).waitFor()
  await input.waitFor()

  async function send(text) {
    await input.fill(text)
    await activate(button('发送消息'))
    await page.locator('.message.mine').getByText(text, { exact: true }).waitFor()
  }
  async function switchToForeground() {
    await drawer()
    await activate(button(foregroundTitle))
    await page.locator('.topbar-title').getByText(foregroundTitle, { exact: true }).waitFor()
  }
  async function assertRead(response) {
    const { readSequence } = await (await response).json()
    assert(BigInt(readSequence) > 0n)
    await drawer()
    await badge('有未读回复').waitFor({ state: 'hidden' })
    if (mobile) await button('关闭导航').click()
  }

  const firstReply = '后台第一轮 TIMELINE_LIVE_TEST'
  await send(firstReply)
  await switchToForeground()
  await drawer()
  await row.locator('[aria-label="正在生成"],[aria-label="已排队"]').waitFor()
  if (mobile) await button('关闭导航').click()
  await openNotice.waitFor()
  assert.equal(await openNotice.count(), 1)
  await activate(notices.getByRole('button', { name: '关闭提醒 ' + backgroundTitle }))
  await drawer()
  await badge('有未读回复').waitFor()
  const reloaded = watchWorkspace()
  await page.reload()
  await reloaded
  await drawer()
  await badge('有未读回复').waitFor()
  assert.equal(await openNotice.count(), 0)
  const readFirst = waitForRead(page, background.id)
  await activate(button(backgroundTitle))
  await page.getByText('Clara 演示回复：' + firstReply, { exact: true }).waitFor()
  await assertRead(readFirst)

  const secondReply = '后台第二轮 TIMELINE_LIVE_TEST'
  await send(secondReply)
  await switchToForeground()
  const readSecond = waitForRead(page, background.id)
  await activate(openNotice)
  await page.getByText('Clara 演示回复：' + secondReply, { exact: true }).waitFor()
  await assertRead(readSecond)
  assert.equal(await openNotice.count(), 0)

  await input.fill('锁定前的草稿')
  await activate(button('聊天选项'))
  await activate(button('锁定聊天'))
  await page.getByText('聊天已锁定', { exact: true }).waitFor()
  assert.equal(await input.count(), 0)
  assert(await page.getByText('Clara 演示回复：' + secondReply, { exact: true }).isVisible())
  await activate(button('解锁聊天'))
  await input.waitFor()
  assert.equal(await input.inputValue(), '锁定前的草稿')

  const activeReply = '查看中的回复 SLOW_TEST'
  const readActive = waitForRead(page, background.id)
  await send(activeReply)
  await page.getByText('Clara 演示回复：' + activeReply, { exact: true }).waitFor()
  await assertRead(readActive)
  assert.equal(await openNotice.count(), 0)
}

function clientPage(page, mobile) {
  const sidebar = page.locator('#workspace-sidebar')
  const home = page.locator('.home-greeting h1')
  const input = page.getByRole('textbox', { name: '发送消息', exact: true })
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  const chat = name => button(name, sidebar.locator('.ungrouped-conversations'))
  const status = (name, label) => sidebar.locator('.ungrouped-conversations .recent-row').filter({ has: button(name) })
    .getByRole('img', { name: label, exact: true })
  const reply = text => page.locator('.timeline .message.theirs').getByText('Clara 演示回复：' + text, { exact: true })

  async function showSidebar() {
    if (mobile && !await button('关闭导航').count()) {
      await button('展开导航').click()
    }
  }
  async function openChat(target) {
    await showSidebar()
    await target.click()
    await input.waitFor()
  }
  async function goHome() {
    await showSidebar()
    await button('新聊天', sidebar.locator('.nav-shortcuts')).click()
    await home.waitFor()
  }
  async function send(text) {
    await input.fill(text)
    await button('发送消息').click()
  }

  return { sidebar, button, chat, status, reply, showSidebar, openChat, goHome, send }
}

export async function controlWorkspaceConnection(surface) {
  await surface.addInitScript(({ path, interruptKey }) => {
    const fetchUpstream = window.fetch.bind(window)
    let connection
    const state = {
      connected: 0,
      conversationId: '',
      offline: false,
      disconnect() {
        state.offline = true
        connection.abort()
        return state.connected
      },
    }
    window.workspaceConnection = state
    window.fetch = async (input, options) => {
      const url = input instanceof Request ? input.url : String(input)
      if (state.offline && (url.endsWith(path) || url.endsWith('/GetTimeline') || url.endsWith('/GetClaraTimeline'))) {
        throw new TypeError('会话同步连接已断开')
      }
      if (!url.endsWith(path)) return fetchUpstream(input, options)
      const { conversationId = '' } = JSON.parse(new TextDecoder().decode(options.body.subarray(5)))
      if (sessionStorage.getItem(interruptKey) === conversationId) {
        sessionStorage.removeItem(interruptKey)
        throw new TypeError('时间线连接已断开')
      }
      const controller = new AbortController()
      connection = controller
      const signals = options.signal ? [controller.signal, options.signal] : [controller.signal]
      const signal = AbortSignal.any(signals)
      const response = await fetchUpstream(input, { ...options, signal })
      if (response.ok && !signal.aborted) {
        state.connected++
        state.conversationId = conversationId
      }
      return response
    }
  }, { path: workspaceWatch, interruptKey })
}

export async function interruptTimelineOnReload(page) {
  const id = new URLSearchParams(new URL(page.url()).hash.slice(1)).get('chat')
  assert(id)
  await page.evaluate(({ id, key }) => sessionStorage.setItem(key, id), { id, key: interruptKey })
}

export async function verifyConversationSync({ base, rpc }) {
  async function request(method, payload, token) {
    const response = await rpc(method, payload, token)
    if (!response.ok) assert.fail(`${method} ${response.status}: ${await response.text()}`)
    return response.json()
  }
  const credentials = { email: 'conversation-sync@example.test', password: 'browser-conversation-sync' }
  const { token: desktopToken } = await request('Register', credentials)
  const { token: mobileToken } = await request('Login', credentials)
  assert.notEqual(desktopToken, mobileToken)
  const profile = { preset: 'clara', accent: 'pink', interfaceSize: 14, contentSize: 15, codeSize: 12, contrast: 60 }
  await request('UpdateAppearance', {
    appearance: { mode: 'dark', shared: profile, light: profile, dark: profile, reducedMotion: 'system', diffStyle: 'color' },
  }, desktopToken)
  const { presentation: clara } = await request('GetClara', {}, desktopToken)

  const desktop = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE })
  try {
    const mobile = await firefox.launch({ executablePath: process.env.FIREFOX_EXECUTABLE })
    try {
      const desktopContext = await desktop.newContext({ viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' })
      const mobileContext = await mobile.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, reducedMotion: 'reduce' })
      await desktopContext.addInitScript(token => localStorage.setItem('clara-session', token), desktopToken)
      await mobileContext.addInitScript(token => localStorage.setItem('clara-session', token), mobileToken)
      await controlWorkspaceConnection(mobileContext)
      const [desktopPage, mobilePage] = await Promise.all([desktopContext.newPage(), mobileContext.newPage()])
      const desktopUI = clientPage(desktopPage, false)
      const mobileUI = clientPage(mobilePage, true)
      const legacyRequests = []
      await Promise.all([desktopPage, mobilePage].map(async page => {
        page.setDefaultTimeout(8000)
        page.on('request', req => {
          if (/\/(ListConversationActivity|WatchConversation|WatchClara)$/.test(req.url())) legacyRequests.push(req.url())
        })
        const connected = page.waitForResponse(response => response.ok() && response.url().endsWith(workspaceWatch))
        await page.goto(base)
        await connected
        await page.locator('.home-greeting h1').waitFor()
      }))

      await mobileUI.showSidebar()
      const originalTitle = '两个浏览器同步的会话'
      const title = '在移动端更改的会话名称'
      const { conversation } = await request('CreateConversation', { title: originalTitle }, desktopToken)
      await Promise.all([desktopUI.chat(originalTitle).waitFor(), mobileUI.chat(originalTitle).waitFor()])
      await request('UpdateConversation', { id: conversation.id, title }, mobileToken)
      await Promise.all([desktopUI.openChat(desktopUI.chat(title)), mobileUI.openChat(mobileUI.chat(title))])

      const ordinaryPrompt = '从桌面发送的普通会话消息 SLOW_TEST'
      await desktopUI.send(ordinaryPrompt)
      await mobilePage.locator('.timeline .message.mine').getByText(ordinaryPrompt, { exact: true }).waitFor()
      await Promise.all([desktopUI.reply(ordinaryPrompt).waitFor(), mobileUI.reply(ordinaryPrompt).waitFor()])

      await mobilePage.waitForFunction(id => window.workspaceConnection.conversationId === id, conversation.id)
      const timelineConnections = await mobilePage.evaluate(() => window.workspaceConnection.disconnect())
      const offlineTimelinePrompt = '打开会话时断流的消息 SLOW_TEST'
      await desktopUI.send(offlineTimelinePrompt)
      await desktopUI.reply(offlineTimelinePrompt).waitFor()
      assert.equal(await mobileUI.reply(offlineTimelinePrompt).count(), 0)
      await mobilePage.evaluate(() => { window.workspaceConnection.offline = false })
      await mobilePage.waitForFunction(({ id, previous }) => window.workspaceConnection.connected > previous &&
        window.workspaceConnection.conversationId === id, { id: conversation.id, previous: timelineConnections })
      await mobileUI.reply(offlineTimelinePrompt).waitFor()

      await request('SetConversationLocked', { id: conversation.id, locked: true }, desktopToken)
      await mobilePage.getByText('聊天已锁定', { exact: true }).waitFor()
      await request('SetConversationLocked', { id: conversation.id, locked: false }, mobileToken)
      await desktopPage.getByRole('textbox', { name: '发送消息', exact: true }).waitFor()

      await Promise.all([desktopUI.goHome(), mobileUI.goHome()])
      await mobileUI.showSidebar()
      await mobilePage.waitForFunction(() => window.workspaceConnection.conversationId === '')
      const connections = await mobilePage.evaluate(() => window.workspaceConnection.disconnect())
      const backgroundPrompt = '后台标题与断线恢复验证 TIMELINE_LIVE_TEST'
      const { conversation: background } = await request('CreateConversation', {}, desktopToken)
      await request('SendMessage', { id: background.id, text: backgroundPrompt }, desktopToken)
      const backgroundTitle = '演示 · ' + backgroundPrompt
      const desktopNotice = desktopPage.getByRole('button', { name: '打开回复 ' + backgroundTitle, exact: true })
      await desktopNotice.waitFor()
      await desktopUI.status(backgroundTitle, '有未读回复').waitFor()
      assert.equal(await mobileUI.chat(backgroundTitle).count(), 0)

      await mobilePage.evaluate(() => { window.workspaceConnection.offline = false })
      await mobilePage.waitForFunction(previous => window.workspaceConnection.connected > previous, connections)
      await mobileUI.status(backgroundTitle, '有未读回复').waitFor()
      const read = mobilePage.waitForRequest(req => req.url().endsWith('/MarkConversationRead') &&
        req.postDataJSON().id === background.id)
      await mobileUI.openChat(mobileUI.chat(backgroundTitle))
      await mobileUI.reply(backgroundPrompt).waitFor()
      assert(BigInt((await read).postDataJSON().throughMessageSequence) > 0n)
      await desktopUI.status(backgroundTitle, '有未读回复').waitFor({ state: 'hidden' })
      await desktopNotice.waitFor({ state: 'hidden' })

      const claraTitle = '同步的常驻 Clara'
      await request('SetConversationPresentation', { id: clara.id, title: claraTitle }, mobileToken)
      const openClara = ui => ui.openChat(ui.button(claraTitle, ui.sidebar.locator('.nav-shortcuts')))
      await Promise.all([openClara(desktopUI), openClara(mobileUI)])
      const claraPrompt = '从移动端发送的常驻消息 SLOW_TEST'
      await mobileUI.send(claraPrompt)
      await desktopPage.locator('.clara-chat .message.mine').getByText(claraPrompt, { exact: true }).waitFor()
      await Promise.all([desktopUI.reply(claraPrompt).waitFor(), mobileUI.reply(claraPrompt).waitFor()])

      await mobileUI.showSidebar()
      const projectTitle = '跨设备的项目'
      const { sidebar } = await request('PutSidebarGroup', { group: { title: projectTitle } }, desktopToken)
      const group = sidebar.groups.find(item => item.title === projectTitle)
      const project = mobilePage.getByRole('region', { name: '项目 ' + projectTitle, exact: true })
      await project.waitFor()
      await request('MoveSidebarConversation', { id: conversation.id, groupId: group.id, version: sidebar.version }, desktopToken)
      await project.getByRole('button', { name: title, exact: true }).waitFor()
      await desktopUI.chat(title).waitFor()
      const sidebarSettings = { sort: 'updated', showPinned: true, showEmptyGroups: true }
      const { preferences } = await request('UpdateSidebarSettings', { sidebar: sidebarSettings }, desktopToken)
      await project.waitFor({ state: 'hidden' })
      await request('UpdateSidebarSettings', {
        sidebar: { ...sidebarSettings, showGroups: true }, version: preferences.sidebarVersion,
      }, desktopToken)
      await project.getByRole('button', { name: title, exact: true }).waitFor()
      await request('UpdateConversation', { id: conversation.id, archived: true }, mobileToken)
      await desktopUI.chat(title).waitFor({ state: 'hidden' })
      await project.getByRole('button', { name: title, exact: true }).waitFor({ state: 'hidden' })
      assert.deepEqual(legacyRequests, [])
    } finally {
      await mobile.close()
    }
  } finally {
    await desktop.close()
  }
}
