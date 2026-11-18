import assert from 'node:assert/strict'
import { join } from 'node:path'

async function installFaceStream(page, conversations) {
  await page.addInitScript(conversations => {
    const originalFetch = window.fetch.bind(window)
    const encoder = new TextEncoder()
    const decoder = new TextDecoder()
    const streams = new Map()
    const snapshots = new Map(conversations.map(conversation => [conversation.id, {
      cursor: '100', messages: [], turns: [], process: [], contextOperations: [],
    }]))
    const workspace = { entries: conversations.map(conversation => ({ conversation, activity: { id: conversation.id } })) }
    const reads = new Map()
    const subscriptions = new Map()
    const envelope = (value, flags = 0) => {
      const payload = encoder.encode(JSON.stringify(value))
      const frame = new Uint8Array(payload.length + 5)
      frame[0] = flags
      new DataView(frame.buffer).setUint32(1, payload.length)
      frame.set(payload, 5)
      return frame
    }
    window.__faceFixture = {
      snapshots, reads, subscriptions,
      emit(id, event) {
        const controller = streams.get(id)
        if (!controller) throw new Error('Face fixture has no active stream for ' + id)
        controller.enqueue(envelope({timelineEvent: event}))
      },
      heartbeat(id) {
        streams.get(id).enqueue(envelope({}))
      },
      disconnect(id) {
        streams.get(id)?.error(new TypeError('Face fixture connection reset'))
        streams.delete(id)
      },
      endConnect(id, code) {
        const controller = streams.get(id)
        if (!controller) throw new Error('Face fixture has no active stream for ' + id)
        if (code === 'failed_precondition') {
          controller.enqueue(envelope({timelineError: {code: 'TIMELINE_SUBSCRIPTION_CODE_CURSOR_EXPIRED'}}))
          return
        }
        controller.enqueue(envelope({}, 2))
        controller.close()
        streams.delete(id)
      },
      visibility(hidden) {
        Object.defineProperty(document, 'hidden', {configurable: true, value: hidden})
        Object.defineProperty(document, 'visibilityState', {configurable: true, value: hidden ? 'hidden' : 'visible'})
        document.dispatchEvent(new Event('visibilitychange'))
      },
    }
    window.fetch = async (input, options) => {
      const url = typeof input === 'string' ? input : input.url
      const method = url?.split('/').at(-1)
      const watching = method === 'WatchConversationWorkspace'
      if (!watching && method !== 'GetTimeline' && method !== 'GetClaraTimeline') return originalFetch(input, options)
      const body = typeof options.body === 'string' ? encoder.encode(options.body) : options.body
      const payload = JSON.parse(decoder.decode(watching ? body.subarray(5) : body))
      const id = watching ? payload.conversationId : payload.id
      if (!snapshots.has(id)) return originalFetch(input, options)
      if (!watching) {
        reads.set(id, (reads.get(id) ?? 0) + 1)
        return new Response(JSON.stringify(snapshots.get(id)), {headers: {'content-type': 'application/json'}})
      }
      subscriptions.set(id, (subscriptions.get(id) ?? 0) + 1)
      const stream = new ReadableStream({
        start(controller) {
          streams.set(id, controller)
          controller.enqueue(envelope({snapshot: workspace}))
          options.signal?.addEventListener('abort', () => {
            if (streams.get(id) === controller) streams.delete(id)
            try { controller.error(new DOMException('Aborted', 'AbortError')) } catch {}
          }, {once: true})
        },
      })
      return new Response(stream, {headers: {'content-type': 'application/connect+json'}})
    }
  }, conversations)
}

export async function verifyFace(browser, {base, name, mobile, viewport, results, rpc}) {
  async function request(method, payload, token) {
    const response = await rpc(method, payload, token)
    if (!response.ok) assert.fail(`${method}: ${response.status} ${await response.text()}`)
    return response.json()
  }
  const {token} = await request('Register', {email: `${name}@face.test`, password: 'face-test-password'})
  const {presentation: clara} = await request('GetClara', {}, token)
  assert.equal(clara.avatarPath, 'preset:clara/face', '新建 Clara 默认使用动态 Face')
  const {conversation: ordinary} = await request('CreateConversation', {title: 'Face 会话隔离与长标题布局验证'}, token)
  const {conversation: other} = await request('CreateConversation', {title: '另一个 Face 会话'}, token)
  const context = await browser.newContext({viewport, hasTouch: mobile, colorScheme: 'dark'})
  await context.addInitScript(token => localStorage.setItem('clara-session', token), token)
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  let navigation = 0
  const chatURL = id => `${base}/?face-check=${++navigation}#chat=${encodeURIComponent(id)}`
  const button = label => page.getByRole('button', {name: label, exact: true})
  const ordinaryFace = page.locator('.topbar .clara-face')
  const residentFace = page.locator('.clara-identity .clara-face')
  const expression = async (face, value) => {
    await face.locator(`:scope[data-expression="${value}"]`).waitFor()
  }
  async function theme(mode) {
    const {preferences} = await request('GetPreferences', {}, token)
    await request('UpdateAppearance', {appearance: {...preferences.appearance, mode}, version: preferences.appearanceVersion}, token)
  }
  async function inputResponse(face, input) {
    await input.fill('输入回应')
    await expression(face, 'input')
    await expression(face, 'gentle')
    await input.evaluate(node => {
      node.dispatchEvent(new CompositionEvent('compositionstart', {bubbles: true, data: ''}))
      node.dispatchEvent(new InputEvent('input', {bubbles: true, inputType: 'insertCompositionText', data: '你', isComposing: true}))
    })
    await expression(face, 'input')
    await input.evaluate(node => node.dispatchEvent(new CompositionEvent('compositionend', {bubbles: true, data: '你'})))
    await input.blur()
    await expression(face, 'gentle')
    await input.focus()
    await input.evaluate(node => {
      node.setRangeText('粘贴内容', node.value.length, node.value.length, 'end')
      node.dispatchEvent(new InputEvent('input', {bubbles: true, inputType: 'insertFromPaste', data: '粘贴内容'}))
    })
    await expression(face, 'input')
    await button('添加内容').click()
    await face.locator(':scope[data-expression="gentle"][data-motion="paused"][data-animation="idle"]').waitFor({state: 'attached'})
    const hiddenChanges = await face.locator('svg').evaluate(svg => new Promise(resolve => {
      let changes = 0
      const observer = new MutationObserver(records => {changes += records.length})
      observer.observe(svg, {subtree: true, attributes: true})
      setTimeout(() => {
        observer.disconnect()
        resolve(changes)
      }, 250)
    }))
    assert.equal(hiddenChanges, 0, '操作菜单打开期间首页头像停止动画并清除输入回应')
    await page.keyboard.press('Escape')
    await expression(face, 'gentle')
    await face.locator(':scope[data-motion="full"][data-animation="running"]').waitFor()
    await input.fill('')
    await input.blur()
    await expression(face, 'gentle')
  }

  try {
    await page.goto(base)
    const homeFace = page.locator('.home-greeting .clara-face')
    await homeFace.waitFor()
    await inputResponse(homeFace, page.locator('.home textarea'))
    await homeFace.click()
    await expression(homeFace, 'happy')
    await homeFace.press('Enter')
    await expression(homeFace, 'happy')
    await page.emulateMedia({reducedMotion: 'reduce'})
    await homeFace.locator(':scope[data-motion="reduced"]').waitFor()
    await homeFace.press('Space')
    await expression(homeFace, 'happy')
    await page.screenshot({path: join(results, name + '-face-home-dark.png')})
    await page.emulateMedia({reducedMotion: 'no-preference'})
    await theme('light')
    await page.reload()
    await homeFace.waitFor()
    await page.waitForFunction(() => document.documentElement.dataset.resolvedTheme === 'light')
    const background = await page.evaluate(() => getComputedStyle(document.documentElement).backgroundColor)
    assert(background.match(/[\d.]+/g).slice(0, 3).every(channel => Number(channel) > 200), '浅色截图必须具有浅色背景：' + background)
    await page.screenshot({path: join(results, name + '-face-home-light.png')})
    await theme('dark')

    await page.goto(chatURL(clara.id))
    await residentFace.waitFor()
    const claraInput = page.getByRole('textbox', {name: '发送消息', exact: true})
    await claraInput.fill('Clara 正在听')
    await expression(residentFace, 'input')
    await claraInput.blur()
    await expression(residentFace, 'gentle')
    await claraInput.fill('')
    await claraInput.blur()
    assert.equal(await page.locator('button button').count(), 0, '互动头像不能嵌入其他按钮')
    const ids = await page.locator('.clara-face [id]').evaluateAll(items => items.map(item => item.id))
    assert.equal(new Set(ids).size, ids.length, '页面上各 Face 的 SVG 定义 ID 必须独立')
    await page.locator('.clara-identity').getByRole('button', {name: '定制 Clara', exact: true}).click()
    const dialog = page.getByRole('dialog', {name: '定制 Clara'})
    assert.equal(await dialog.locator('.avatar-options button').count(), 7)
    await dialog.getByRole('button', {name: 'Clara · 害羞', exact: true}).click()
    await dialog.getByRole('button', {name: '保存', exact: true}).click()
    await dialog.waitFor({state: 'hidden'})
    assert.equal((await request('GetClara', {}, token)).presentation.avatarPath, 'preset:clara/shy')
    await page.reload()
    await page.locator('.clara-identity img').waitFor()
    assert.equal(await residentFace.count(), 0, '既有静态头像保持原选择')
    await page.locator('.clara-identity').getByRole('button', {name: '定制 Clara', exact: true}).click()
    await dialog.locator('.avatar-options button').filter({has: page.locator('.clara-face')}).click()
    await dialog.getByRole('button', {name: '保存', exact: true}).click()
    await dialog.waitFor({state: 'hidden'})
    await residentFace.waitFor()
    await residentFace.click()
    await expression(residentFace, 'happy')
    assert.equal(await dialog.count(), 0, '点脸互动不打开定制面板')
    await page.screenshot({path: join(results, name + '-face-clara.png')})

    await page.goto(`${base}/?face-check=${++navigation}`)
    await button('临时聊天').click()
    await page.getByRole('heading', {name: '临时聊天', exact: true}).waitFor()
    const temporaryPrompt = '临时 Face 活跃状态 TIMELINE_LIVE_TEST'
    await page.getByRole('textbox', {name: '发送消息', exact: true}).fill(temporaryPrompt)
    await button('发送消息').click()
    await page.locator('.temporary-label').waitFor()
    await ordinaryFace.waitFor()
    await ordinaryFace.locator(':scope[data-motion="full"]').waitFor()
    await ordinaryFace.locator(':scope:is([data-state="thinking"], [data-state="working"])').waitFor()
    await ordinaryFace.click()
    await expression(ordinaryFace, 'happy')
    assert.equal(new URL(page.url()).hash, '', '临时会话通过真实首页流程创建且不设置会话 hash')
    await page.getByText('Clara 演示回复：' + temporaryPrompt, {exact: true}).waitFor()
    await page.screenshot({path: join(results, name + '-face-temporary.png')})

    await page.goto(chatURL(ordinary.id))
    await ordinaryFace.waitFor()
    await ordinaryFace.click()
    await expression(ordinaryFace, 'happy')
    const layout = await ordinaryFace.evaluate(face => {
      const bounds = face.getBoundingClientRect()
      const title = document.querySelector('.topbar-title').getBoundingClientRect()
      return {width: bounds.width, left: bounds.left, right: bounds.right, titleLeft: title.left,
        overflow: document.documentElement.scrollWidth > innerWidth}
    })
    assert.equal(layout.width, 32, JSON.stringify(layout))
    assert(layout.right <= layout.titleLeft + 1 && layout.left >= 0, JSON.stringify(layout))
    assert.equal(layout.overflow, false)
    await page.screenshot({path: join(results, name + '-face-ordinary.png')})

    await installFaceStream(page, [ordinary, other, clara])
    await page.goto(chatURL(ordinary.id))
    await ordinaryFace.waitFor()
    await page.waitForFunction(id => window.__faceFixture.subscriptions.get(id) === 1, ordinary.id)
    await page.clock.install()
    async function emit(id, sequence, expression, duration = 4000) {
      await page.evaluate(({id, sequence, expression, duration}) => {
        window.__faceFixture.emit(id, {sequence: String(sequence), kind: 'face.expression',
          text: JSON.stringify({expression, expires_at: Date.now() + duration})})
      }, {id, sequence, expression, duration})
    }
    async function snapshot(id, value, sequence) {
      const reads = await page.evaluate(({id, value, sequence}) => {
        const fixture = window.__faceFixture
        const reads = fixture.reads.get(id)
        fixture.snapshots.set(id, {...fixture.snapshots.get(id), ...value})
        fixture.emit(id, {sequence: String(sequence), kind: 'message'})
        return reads
      }, {id, value, sequence})
      await page.waitForFunction(({id, reads}) => window.__faceFixture.reads.get(id) > reads, {id, reads})
    }
    async function advanceIdleTime() {
      for (let interval = 0; interval < 4; interval++) {
        await page.clock.fastForward(16000)
        await page.evaluate(id => window.__faceFixture.heartbeat(id), ordinary.id)
      }
    }

    await snapshot(ordinary.id, {cursor: '103'}, 101)
    await emit(ordinary.id, 102, 'shy')
    await expression(ordinaryFace, 'shy')
    await emit(ordinary.id, 102, 'wink')
    await page.clock.runFor(50)
    assert.equal(await ordinaryFace.getAttribute('data-expression'), 'shy', '同一序列的表情只消费一次')
    await emit(ordinary.id, 104, 'surprised', -1)
    await page.clock.runFor(50)
    assert.equal(await ordinaryFace.getAttribute('data-expression'), 'shy', '过期事件不覆盖当前表情')
    await page.evaluate(id => window.__faceFixture.emit(id, {sequence: '105', kind: 'face.expression', text: '{broken'}), ordinary.id)
    await page.clock.runFor(50)
    assert.equal(await ordinaryFace.getAttribute('data-expression'), 'shy', '损坏事件不打断订阅')
    await page.clock.fastForward(4100)
    await expression(ordinaryFace, 'gentle')

    await emit(ordinary.id, 106, 'wink')
    await expression(ordinaryFace, 'wink')
    await page.evaluate(id => {
      window.__faceFixture.snapshots.get(id).cursor = '106'
      window.__faceFixture.disconnect(id)
    }, ordinary.id)
    await page.clock.runFor(750)
    await page.waitForFunction(id => window.__faceFixture.subscriptions.get(id) >= 2, ordinary.id)
    await expression(ordinaryFace, 'gentle')
    await emit(ordinary.id, 106, 'wink')
    await page.clock.runFor(50)
    assert.equal(await ordinaryFace.getAttribute('data-expression'), 'gentle', '重连不补播已有表情')
    await emit(ordinary.id, 107, 'surprised')
    await expression(ordinaryFace, 'surprised')

    await page.evaluate(() => window.__faceFixture.visibility(true))
    await emit(ordinary.id, 108, 'shy')
    await page.clock.runFor(50)
    await page.evaluate(() => window.__faceFixture.visibility(false))
    await page.clock.runFor(50)
    await expression(ordinaryFace, 'gentle')
    await emit(ordinary.id, 108, 'shy')
    await page.clock.runFor(50)
    assert.equal(await ordinaryFace.getAttribute('data-expression'), 'gentle', '隐藏期间消费的表情不延后播放')

    const turn = {id: 'face-stream-turn', state: 'running', startedAt: String(Date.now())}
    await snapshot(ordinary.id, {cursor: '110', turns: [turn], messages: [{id: 'face-stream-message', turnId: turn.id,
      sequence: '109', role: 'user', text: 'Face 流式验证', createdAt: String(Date.now())}]}, 109)
    await ordinaryFace.locator(':scope[data-state="thinking"]').waitFor()
    await page.evaluate(({id, turnId}) => {
      const emit = event => window.__faceFixture.emit(id, {turnId, ...event})
      emit({sequence: '111', kind: 'text.delta', text: '表情之间的'})
      emit({sequence: '112', kind: 'face.expression', text: JSON.stringify({expression: 'happy', expires_at: Date.now() + 4000})})
      emit({sequence: '113', kind: 'text.delta', text: '流式正文完整保留。'})
    }, {id: ordinary.id, turnId: turn.id})
    await page.clock.runFor(1000)
    await expression(ordinaryFace, 'happy')
    await page.locator('.timeline').getByText('表情之间的流式正文完整保留', {exact: false}).waitFor()
    await advanceIdleTime()
    assert.equal(await ordinaryFace.getAttribute('data-sleeping'), 'false', '运行中的 Agent 不打瞌睡')

    await snapshot(ordinary.id, {cursor: '115', turns: [{...turn, state: 'completed', finishedAt: String(Date.now())}]}, 114)
    await expression(ordinaryFace, 'happy')
    await page.evaluate(id => window.__faceFixture.disconnect(id), ordinary.id)
    await page.clock.runFor(750)
    await page.waitForFunction(id => window.__faceFixture.subscriptions.get(id) >= 3, ordinary.id)
    await expression(ordinaryFace, 'gentle')
    await snapshot(ordinary.id, {cursor: '117', turns: [{...turn, state: 'failed', error: '验证失败状态'}]}, 116)
    await ordinaryFace.locator(':scope[data-state="error"]').waitFor()
    await emit(ordinary.id, 118, 'happy')
    await page.clock.runFor(50)
    await expression(ordinaryFace, 'error')
    await page.clock.fastForward(4100)
    await snapshot(ordinary.id, {cursor: '120', turns: [], messages: []}, 119)
    await ordinaryFace.locator(':scope[data-state="idle"]').waitFor()
    await advanceIdleTime()
    await ordinaryFace.locator(':scope[data-sleeping="true"]').waitFor()
    await page.getByRole('textbox', {name: '发送消息', exact: true}).fill('唤醒')
    await ordinaryFace.locator(':scope[data-sleeping="false"]').waitFor()
    await emit(ordinary.id, 121, 'shy')
    await expression(ordinaryFace, 'shy')

    await page.clock.fastForward(4100)
    for (const [index, code] of [undefined, 'failed_precondition'].entries()) {
      const sequence = 200 + index * 10
      const reconnectTurn = {...turn, id: 'reconnect-turn-' + index}
      await snapshot(ordinary.id, {cursor: String(sequence + 1), turns: [reconnectTurn], messages: []}, sequence)
      await ordinaryFace.locator(':scope[data-state="thinking"]').waitFor()
      const subscriptions = await page.evaluate(({id, turn, sequence, code}) => {
        const fixture = window.__faceFixture
        fixture.reconnectExpressions = []
        fixture.reconnectObserver = new MutationObserver(() => {
          fixture.reconnectExpressions.push(document.querySelector('.topbar .clara-face')?.dataset.expression)
        })
        fixture.reconnectObserver.observe(document.querySelector('.topbar .clara-face'), {attributes: true, attributeFilter: ['data-expression']})
        fixture.snapshots.set(id, {...fixture.snapshots.get(id), cursor: String(sequence + 2),
          turns: [{...turn, state: 'completed', finishedAt: String(Date.now())}]})
        const subscriptions = fixture.subscriptions.get(id)
        fixture.endConnect(id, code)
        return subscriptions
      }, {id: ordinary.id, turn: reconnectTurn, sequence, code})
      await page.clock.runFor(750)
      await page.waitForFunction(({id, subscriptions}) => window.__faceFixture.subscriptions.get(id) > subscriptions, {id: ordinary.id, subscriptions})
      await ordinaryFace.locator(':scope[data-state="idle"]').waitFor()
      await page.clock.runFor(50)
      await expression(ordinaryFace, 'gentle')
      const expressions = await page.evaluate(() => {
        window.__faceFixture.reconnectObserver.disconnect()
        return window.__faceFixture.reconnectExpressions
      })
      assert(!expressions.includes('happy'), `${code ?? '正常结束'} 后从快照得知已完成不能庆祝：${expressions}`)
    }

    await page.goto(chatURL(other.id))
    await ordinaryFace.waitFor()
    await expression(ordinaryFace, 'gentle')
    for (const [index, value] of ['love', 'affirm', 'curious', 'refuse'].entries()) {
      await emit(other.id, 101 + index, value)
      await expression(ordinaryFace, value)
    }
    await page.clock.fastForward(4100)
    await expression(ordinaryFace, 'gentle')
    await page.getByRole('textbox', {name: '发送消息', exact: true}).fill('留在上一会话的输入')
    await expression(ordinaryFace, 'input')
    await page.goto(chatURL(ordinary.id))
    await ordinaryFace.waitFor()
    await expression(ordinaryFace, 'gentle')

    await page.goto(chatURL(clara.id))
    await residentFace.waitFor()
    await page.waitForFunction(id => window.__faceFixture.subscriptions.get(id) === 1, clara.id)
    await emit(clara.id, 101, 'wink')
    await expression(residentFace, 'wink')
    await page.reload()
    await residentFace.waitFor()
    await expression(residentFace, 'gentle')
    assert.deepEqual(errors, [], 'Face 验证不产生浏览器异常')
  } finally {
    await context.close()
  }
}
