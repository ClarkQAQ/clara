import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, mkdir, rm, readFile } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'
import { verifyConversationActivity } from './verify-conversation-activity.mjs'

const root = fileURLToPath(new URL('..', import.meta.url))
const dir = await mkdtemp(join(tmpdir(), 'clara-personalization-'))
const results = resolve(root, 'test-results/personalization')
await mkdir(results, { recursive: true })
const port = await new Promise((resolve) => {
  const s = createServer().listen(0, '127.0.0.1', () => {
    const p = s.address().port
    s.close(() => resolve(p))
  })
})
const base = 'http://127.0.0.1:' + port
const binary = process.env.CLARA_TEST_BINARY
const server = spawn(binary || 'go', binary ? ['server'] : ['run', '.', 'server'], {
  cwd: root,
  detached: true,
  stdio: ['ignore', 'ignore', 'inherit'],
  env: {
    ...process.env,
    LISTEN: '127.0.0.1:' + port,
    DATA_ROOT: dir,
    DATABASE_URL: '',
    WEB_ROOT: join(root, 'web/dist'),
    ACCOUNT_REGISTRATION: 'true',
    MODEL_DEMO: 'true',
    SECRETS_CONFIG_KEY: Buffer.alloc(32).toString('base64'),
  },
})
async function rpc(method, payload, token) {
  const response = await fetch(base + '/api/rpc/clara.v1.CloudService/' + method, {
    method: 'POST',
    headers: {
      'content-type': 'application/json',
      'connect-protocol-version': '1',
      ...(token ? { authorization: 'Bearer ' + token } : {}),
    },
    body: JSON.stringify(payload),
  })
  assert(response.ok, await response.clone().text())
  const body = await response.json()
  return body.preferences ?? body.sidebar ?? body
}
async function until(check) {
  for (let i = 0; i < 100; i++) {
    if (await check()) return
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error('condition timed out')
}
function waitForBottomSpace(page) {
  return page.waitForFunction(() => {
    const timeline = document.querySelector('.timeline')
    const body = timeline.querySelector('.timeline-body')
    const style = getComputedStyle(timeline)
    const top = parseFloat(style.getPropertyValue('--timeline-top-overlap'))
    const bottom = parseFloat(style.getPropertyValue('--timeline-bottom-overlap'))
    const available = timeline.clientHeight - top - bottom
    const expected = Math.max(64, Math.min(available * 0.22, 180))
    const actual = timeline.getBoundingClientRect().bottom - bottom - body.getBoundingClientRect().bottom
    return Math.abs(actual - expected) < 3
  })
}
try {
  await until(async () => {
    try {
      return (await fetch(base)).ok
    } catch {
      return false
    }
  })
  for (const [engine, runtime] of [
    ['chromium', chromium],
    ['firefox', firefox],
  ]) {
    const browser = await runtime.launch()
    try {
      for (const mobile of [false, true]) {
        const name = engine + (mobile ? '-mobile' : '-desktop')
        const viewport = mobile ? { width: 390, height: 844 } : { width: 1440, height: 1000 }
        const context = await browser.newContext({
          viewport,
          hasTouch: mobile,
          colorScheme: 'dark',
          reducedMotion: 'no-preference',
          acceptDownloads: true,
        })
        const page = await context.newPage()
        page.setDefaultTimeout(8000)
        const failures = []
        page.on('pageerror', (error) => failures.push(error.message))
        page.on('dialog', (popup) => {
          failures.push('意外的浏览器弹窗：' + popup.message())
          void popup.dismiss()
        })
        const button = (label) => page.getByRole('button', { name: label, exact: true })
        const menuitem = (label) =>
          page
            .getByRole('menuitem', { name: label, exact: true })
            .or(page.getByRole('menuitemradio', { name: label, exact: true }))
            .or(page.getByRole('menuitemcheckbox', { name: label, exact: true }))
        const drawer = async () => {
          if (
            mobile &&
            !(await page.locator('.shell').evaluate((el) => el.classList.contains('drawer-open')))
          )
            await button('展开导航').click()
        }
        const navigate = async (label) => {
          await drawer()
          await page
            .getByRole('navigation', { name: '主导航' })
            .getByRole('button', { name: label, exact: true })
            .click()
        }
        const appearancePage = async () => {
          await drawer()
          await button('账号菜单').click()
          await page
            .getByRole('group', { name: '账号菜单', exact: true })
            .getByRole('button', { name: '设置', exact: true })
            .click()
          await drawer()
          await page
            .getByRole('complementary', { name: '设置导航' })
            .getByRole('button', { name: '外观', exact: true })
            .click()
          await page.locator('.appearance-settings:enabled').waitFor()
        }
        const recent = page.getByRole('region', { name: '最近会话' })
        const project = page.getByRole('region', { name: '项目 工作', exact: true })
        const pinned = page.getByRole('region', { name: '置顶会话' })
        const chat = (section, title) => section.getByRole('button', { name: title, exact: true })
        const activate = async (target) => mobile ? target.tap() : target.click()
        const organizer = async () => {
          await drawer()
          if (!mobile) await recent.locator('.sidebar-section-heading').hover()
          await activate(button('整理侧边栏'))
        }
        const sub = async (label) => {
          if (mobile) await menuitem(label).tap()
          else await menuitem(label).hover()
          await page.getByRole('menu', { name: label, exact: true }).waitFor()
        }
        const rowMenu = async (section, title) => {
          await drawer()
          const trigger = section.getByRole('button', { name: '会话选项 ' + title, exact: true })
          if (!mobile) await chat(section, title).hover()
          await activate(trigger)
        }
        const projectMenu = async () => {
          await drawer()
          if (!mobile) await chat(project, '工作').hover()
          await activate(button('项目选项 工作'))
        }
        const { token, account } = await rpc('Register', {
          email: name + '@personalization.test',
          password: 'personalization-password',
        })
        const chats = []
        for (const title of ['第一段聊天', '第二段聊天', '第三段聊天'])
          chats.push((await rpc('CreateConversation', { title }, token)).conversation)
        await context.addInitScript((token) => localStorage.setItem('clara-session', token), token)
        await page.goto(base)
        await page.locator('.home-greeting h1').waitFor()
        await until(async () => !!(await rpc('GetPreferences', {}, token)).appearance)
        await drawer()
        if (!mobile) {
          await page.mouse.move(1000, 500)
          assert.equal(
            await page
              .locator('.heading-actions')
              .first()
              .evaluate((node) => getComputedStyle(node).opacity),
            '0',
          )
        }
        assert.equal(await pinned.count(), 0)
        await page.getByText('没有项目', { exact: true }).waitFor()
        if (!mobile) await page.getByRole('region', { name: '项目', exact: true }).locator('.sidebar-section-heading').hover()
        await activate(button('创建项目'))
        let dialog = page.getByRole('dialog', { name: '创建项目' })
        await dialog.getByLabel('项目名称').fill('工作')
        await dialog.getByRole('button', { name: '选择项目图标和颜色' }).click()
        await dialog.getByLabel('搜索图标').fill('终端')
        await dialog.getByRole('button', { name: '蓝色', exact: true }).click()
        await dialog.getByRole('button', { name: '终端', exact: true }).click()
        await dialog.getByRole('button', { name: '创建项目', exact: true }).click()
        await dialog.waitFor({ state: 'hidden' })
        await project.waitFor()
        await project.getByText('暂无聊天').waitFor()
        await projectMenu()
        await menuitem('项目设置').click()
        dialog = page.getByRole('dialog', { name: '项目设置' })
        const projectRules = dialog.getByRole('region', { name: '项目 AGENTS.md', exact: true })
        await projectRules.getByRole('textbox').fill('在项目内验证说明。')
        await projectRules.getByRole('button', { name: '保存项目规则', exact: true }).click()
        await projectRules.getByText('已保存', { exact: true }).waitFor()
        await dialog.getByLabel('资料库访问权限').selectOption('disabled')
        await dialog.getByRole('button', { name: '保存设置', exact: true }).click()
        await dialog.waitFor({ state: 'hidden' })
        const getProject = async () => (await rpc('GetSidebar', {}, token)).groups.find(item => item.title === '工作')
        const saved = await getProject()
        assert.equal(saved.workspaceAccess, false)
        assert.equal(saved.icon, 'terminal')
        assert.equal(saved.color, '#4e99f6')
        const savedRules = await fetch(base + '/api/library/project-instructions?' + new URLSearchParams({project:saved.id}), {
          headers:{authorization:'Bearer ' + token},
        })
        assert(savedRules.ok)
        assert.equal(await savedRules.text(), '在项目内验证说明。')

        await rowMenu(recent, '第二段聊天')
        await sub('移至项目')
        await activate(menuitem('工作'))
        await chat(project, '第二段聊天').waitFor()
        await chat(recent, '第二段聊天').waitFor()
        const indent = (node) => {
          const text = document.createRange()
          text.selectNodeContents(node)
          return text.getBoundingClientRect().left - node.getBoundingClientRect().left
        }
        assert.equal(await chat(project, '第二段聊天').evaluate(indent), 33)
        assert.equal(await chat(recent, '第二段聊天').evaluate(indent), 6)
        await activate(chat(project, '第二段聊天'))
        await drawer()
        assert.equal(await chat(project, '第二段聊天').getAttribute('aria-current'), 'page')
        assert.equal(await chat(recent, '第二段聊天').getAttribute('aria-current'), null)
        await activate(chat(project, '工作'))
        await chat(project, '第二段聊天').waitFor({ state: 'hidden' })
        assert.equal(await chat(recent, '第二段聊天').getAttribute('aria-current'), 'page')
        await activate(chat(project, '工作'))
        await chat(project, '第二段聊天').waitFor()
        if (!mobile) {
          await chat(recent, '第三段聊天').dragTo(chat(project, '工作'))
          await chat(project, '第三段聊天').waitFor()
          await chat(project, '第三段聊天').dragTo(chat(recent, '第一段聊天'))
          await chat(project, '第三段聊天').waitFor({ state: 'hidden' })
        }

        await projectMenu()
        await menuitem('置顶项目').click()
        await pinned.getByRole('region', { name: '项目 工作', exact: true }).waitFor()
        await projectMenu()
        await menuitem('取消置顶项目').click()
        await pinned.waitFor({ state: 'hidden' })

        await rowMenu(recent, '第二段聊天')
        await menuitem('置顶').click()
        await chat(pinned, '第二段聊天').waitFor()
        assert.equal(await button('第二段聊天').count(), 1)
        await rowMenu(pinned, '第二段聊天')
        await menuitem('取消置顶').click()
        await chat(project, '第二段聊天').waitFor()
        await pinned.waitFor({ state: 'hidden' })

        await organizer()
        await sub('整理侧边栏')
        if (!mobile) {
          const root = page.getByRole('menu', { name: '侧栏选项', exact: true })
          const child = page.getByRole('menu', { name: '整理侧边栏', exact: true })
          const left = await root.boundingBox()
          const right = await child.boundingBox()
          assert(right.x >= left.x + left.width)
          const trigger = await menuitem('整理侧边栏').boundingBox()
          await page.mouse.move(trigger.x + trigger.width / 2, trigger.y + trigger.height / 2)
          await page.mouse.move(right.x + 25, right.y + 24, { steps: 12 })
          await child.waitFor()
          await sub('排序方式')
          await child.waitFor({ state: 'hidden' })
          await page.getByRole('menu', { name: '排序方式' }).waitFor()
          await menuitem('排序方式').press('ArrowRight')
          assert(await menuitem('最近更新').evaluate(node => node === document.activeElement))
          await page.keyboard.press('ArrowLeft')
          assert(await menuitem('排序方式').evaluate(node => node === document.activeElement))
          await page.keyboard.press('Escape')
          assert(await button('整理侧边栏').evaluate(node => node === document.activeElement))
          await organizer()
          await sub('整理侧边栏')
        }
        await activate(menuitem('合并显示'))
        await project.waitFor({ state: 'hidden' })
        await chat(recent, '第二段聊天').waitFor()
        await organizer()
        await sub('整理侧边栏')
        await activate(menuitem('分项目显示'))
        await project.waitFor()

        await organizer()
        await sub('显示')
        await activate(menuitem('项目中的聊天'))
        await chat(recent, '第二段聊天').waitFor({ state: 'hidden' })
        await chat(project, '第二段聊天').waitFor()
        await organizer()
        await sub('排序方式')
        await activate(menuitem('手动排序'))
        await until(async () => (await rpc('GetPreferences', {}, token)).sidebar?.sort === 'manual')
        const first = await recent.locator('.conversation-link').nth(0).textContent()
        const second = await recent.locator('.conversation-link').nth(1).textContent()
        assert(first && second)
        await rowMenu(recent, second)
        await menuitem('上移会话').click()
        await page.waitForFunction(title => document.querySelector('.ungrouped-conversations .conversation-link')?.textContent === title, second)
        await page.screenshot({ path: join(results, name + '-sidebar.png') })
        await organizer()
        await sub('排序方式')
        await page.screenshot({ path: join(results, name + '-menu.png') })
        await page.reload()
        await drawer()
        await chat(recent, second).waitFor()
        assert.equal(await recent.locator('.conversation-link').first().textContent(), second)
        await chat(project, '第二段聊天').waitFor()

        await chat(project, '工作').click()
        await chat(project, '第二段聊天').waitFor({ state: 'hidden' })
        if (!mobile) await chat(project, '工作').hover()
        await activate(button('在项目中开始聊天 工作'))
        const projectComposer = page.getByRole('textbox', { name: '在「工作」中新建聊天' })
        await activate(button('添加内容'))
        const addContent = page.getByRole('listbox', { name: '添加内容' })
        await addContent.waitFor()
        assert.equal(await addContent.getByRole('option', { name: /从资料库添加/ }).count(), 0)
        const chooserPromise = page.waitForEvent('filechooser')
        await activate(addContent.getByRole('option', { name: /添加照片和文件/ }))
        const chooser = await chooserPromise
        const upload = page.waitForRequest(request => request.method() === 'PUT' && new URL(request.url()).pathname === '/api/files')
        await chooser.setFiles({ name: 'project-note.txt', mimeType: 'text/plain', buffer: Buffer.from('项目聊天附件') })
        const attachmentPath = new URL((await upload).url()).searchParams.get('path')
        assert(attachmentPath?.startsWith('/.agents/projects/' + saved.id + '/uploads/'))
        assert(attachmentPath.endsWith('/project-note.txt'))
        await button('移除 project-note.txt').waitFor()
        await projectComposer.fill('项目新聊天')
        await button('发送消息').click()
        await page.locator('.ordinary-message.theirs').last().waitFor()
        await page.locator('.message.mine').getByRole('button', { name: 'project-note.txt', exact: true }).waitFor()
        const createdId = new URLSearchParams(new URL(page.url()).hash.slice(1)).get('chat')
        assert(createdId)
        const created = (await rpc('ListConversations', {}, token)).conversations.find(item => item.id === createdId)
        assert.equal(created.groupId, saved.id)
        const timeline = await rpc('GetTimeline', { id: createdId }, token)
        assert(timeline.messages.some(message => message.attachments?.some(file => file.path === attachmentPath)))
        await drawer()
        await chat(project, '第二段聊天').waitFor()

        const deletedProjects = []
        const deletedChats = []
        page.on('request', request => {
          if (request.url().endsWith('/DeleteSidebarGroup')) deletedProjects.push(request.postDataJSON().id)
          if (request.url().endsWith('/DeleteConversation')) deletedChats.push(request.postDataJSON().id)
        })
        await projectMenu()
        await menuitem('项目设置').click()
        const projectSettings = page.getByRole('dialog', { name: '项目设置', exact: true })
        if (mobile) {
          const saveRules = projectSettings.getByRole('button', { name: '保存项目规则', exact: true })
          await saveRules.waitFor()
          await page.setViewportSize({ ...viewport, height: 300 })
          await saveRules.scrollIntoViewIfNeeded()
          assert(await saveRules.evaluate(button => {
            const dialog = button.closest('dialog')
            const content = dialog.querySelector('.dialog-content')
            const frame = dialog.getBoundingClientRect()
            return frame.top >= 0 && frame.bottom <= window.innerHeight &&
              dialog.scrollTop === 0 && content.scrollTop > 0 &&
              button.getBoundingClientRect().bottom <= content.getBoundingClientRect().bottom
          }), '短视口下应能在弹窗内滚动到保存项目规则')
          await page.setViewportSize(viewport)
        }
        const projectTitle = projectSettings.getByLabel('项目名称')
        await projectTitle.fill('未保存的项目名称')
        const settingsRemove = projectSettings.getByRole('button', { name: '删除项目', exact: true })
        const deleteProject = page.getByRole('dialog', { name: '删除项目', exact: true })
        await settingsRemove.click()
        await deleteProject.getByRole('button', { name: '取消', exact: true }).click()
        await deleteProject.waitFor({ state: 'hidden' })
        await projectSettings.waitFor()
        assert.equal(await projectTitle.inputValue(), '未保存的项目名称')
        assert(await settingsRemove.evaluate(element => element === document.activeElement))
        assert.deepEqual(deletedProjects, [])
        await projectSettings.getByRole('button', { name: '关闭', exact: true }).click()
        await projectMenu()
        await menuitem('删除项目').click()
        await deleteProject.getByRole('button', { name: '删除项目', exact: true }).click()
        await deleteProject.waitFor({ state: 'hidden' })
        await project.waitFor({ state: 'hidden' })
        await chat(recent, '第二段聊天').waitFor()
        assert.deepEqual(deletedProjects, [saved.id])
        assert.equal(await pinned.count(), 0)

        const deleteChat = page.getByRole('dialog', { name: '永久删除聊天', exact: true })
        const removeChat = deleteChat.getByRole('button', { name: '永久删除', exact: true })
        const cancelDelete = deleteChat.getByRole('button', { name: '取消', exact: true })
        const openDeleteChat = async () => {
          await rowMenu(recent, '第三段聊天')
          await menuitem('删除').click()
          assert(await cancelDelete.evaluate(button => button === document.activeElement))
        }
        await openDeleteChat()
        await deleteChat.getByText('这段聊天及其记录将被永久删除。').click()
        await deleteChat.waitFor()
        await page.keyboard.press('Escape')
        await deleteChat.waitFor({ state: 'hidden' })
        await openDeleteChat()
        await page.mouse.click(4, 4)
        await deleteChat.waitFor({ state: 'hidden' })
        await openDeleteChat()
        await cancelDelete.click()
        await deleteChat.waitFor({ state: 'hidden' })
        await chat(recent, '第三段聊天').waitFor()
        assert.deepEqual(deletedChats, [])
        await openDeleteChat()
        await removeChat.click()
        await deleteChat.waitFor({ state: 'hidden' })
        await chat(recent, '第三段聊天').waitFor({ state: 'hidden' })
        assert.deepEqual(deletedChats, [chats[2].id])

        await activate(chat(recent, '第一段聊天'))
        await button('聊天选项').click()
        await button('永久删除').click()
        await removeChat.click()
        await deleteChat.waitFor({ state: 'hidden' })
        await page.locator('.home-greeting h1').waitFor()
        assert.deepEqual(deletedChats, [chats[2].id, chats[0].id])

        if (account.admin) {
          await page.goto(base + '/admin/diagnostics')
          const diagnostics = page.getByRole('heading', { name: '部署诊断', exact: true })
          await diagnostics.waitFor()
          await navigate('主页')
          await rowMenu(recent, '第二段聊天')
          await menuitem('删除').click()
          await deleteChat.waitFor()
          await page.goBack()
          await diagnostics.waitFor()
          await page.locator('dialog.confirmation-dialog').waitFor({ state: 'detached' })
          await page.goForward()
          await chat(recent, '第二段聊天').waitFor()
          assert.deepEqual(deletedChats, [chats[2].id, chats[0].id])
        }

        await appearancePage()
        assert.equal(await page.getByRole('spinbutton', { name: '界面字号', exact: true }).inputValue(), '14')
        await page.screenshot({ path: join(results, name + '-appearance-dark.png') })
        await button('系统').first().click()
        await page.emulateMedia({colorScheme:'light',reducedMotion:'reduce'})
        await page.waitForFunction(()=>document.documentElement.dataset.resolvedTheme==='light'&&document.documentElement.dataset.reducedMotion==='true')
        await page.emulateMedia({colorScheme:'dark',reducedMotion:'no-preference'})
        await page.waitForFunction(()=>document.documentElement.dataset.resolvedTheme==='dark'&&document.documentElement.dataset.reducedMotion==='false')
        await page.getByLabel('界面字号',{exact:true}).fill('20')
        assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth),viewport.width)
        await page.getByLabel('界面字号',{exact:true}).fill('14')

        await page.getByLabel('内容字体大小', { exact: true }).fill('18')
        await page.getByLabel('代码字体大小', { exact: true }).fill('14')
        await page.getByLabel('智能标点', { exact: true }).check()
        await page.getByLabel('页面全宽显示', { exact: true }).check()
        await page
          .getByRole('group', { name: '减少动态效果', exact: true })
          .getByRole('button', { name: '开启', exact: true })
          .click()
        await page
          .getByRole('group', { name: '差异标记', exact: true })
          .getByRole('button', { name: '+/−', exact: true })
          .click()
        await button('浅色').click()
        await page.reload()
        await page.waitForFunction(() => document.documentElement.dataset.resolvedTheme === 'light')
        await appearancePage()
        assert.equal(await page.getByLabel('内容字体大小', { exact: true }).inputValue(), '18')
        assert(await page.getByLabel('智能标点', { exact: true }).isChecked())
        await page.getByLabel('分别设置浅色和深色模式', { exact: true }).check()
        await page
          .getByRole('group', { name: '编辑配色', exact: true })
          .getByRole('button', { name: '深色', exact: true })
          .click()
        await page.getByLabel('内容字体大小', { exact: true }).fill('20')
        await page.getByLabel('背景十六进制', { exact: true }).fill('#18151a')
        await page.getByRole('button', { name: '深色', exact: true }).first().click()
        await page.waitForFunction(
          () =>
            getComputedStyle(document.documentElement).getPropertyValue('--content-size').trim() === '20px',
        )
        await page.getByRole('button', { name: '浅色', exact: true }).first().click()
        await page.waitForFunction(
          () =>
            getComputedStyle(document.documentElement).getPropertyValue('--content-size').trim() === '18px',
        )
        const downloadEvent = page.waitForEvent('download')
        await button('导出外观').click()
        const file = await downloadEvent
        const exported = JSON.parse(await readFile(await file.path(), 'utf8'))
        assert.equal(exported.version, 1)
        await page.getByLabel('外观配置文件').setInputFiles({
          name: 'invalid.json',
          mimeType: 'application/json',
          buffer: Buffer.from('{"version":8,"appearance":{}}'),
        })
        await page.getByRole('alert').filter({ hasText: '不支持的外观配置' }).waitFor()
        await button('恢复默认外观').click()
        await page.getByLabel('外观配置文件').setInputFiles({
          name: 'theme.json',
          mimeType: 'application/json',
          buffer: Buffer.from(JSON.stringify(exported)),
        })
        await page.waitForFunction(() => document.documentElement.dataset.diffStyle === 'sign')
        await page.locator('.settings-content').evaluate((node) => {
          node.scrollTop = 0
        })
        await page.screenshot({ path: join(results, name + '-appearance-light.png') })
        await page.locator('.settings-content').evaluate((node) => {
          node.scrollTop = node.scrollHeight
        })
        await page.screenshot({ path: join(results, name + '-appearance-advanced.png') })
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), viewport.width)
        await until(
          async () => (await rpc('GetPreferences', {}, token)).appearance?.smartPunctuation === true,
        )

        const other = await browser.newContext({ viewport, colorScheme: 'dark' })
        await other.addInitScript((token) => localStorage.setItem('clara-session', token), token)
        const otherPage = await other.newPage()
        await otherPage.goto(base)
        await otherPage.waitForFunction(
          () =>
            document.documentElement.dataset.resolvedTheme === 'light' &&
            document.documentElement.dataset.diffStyle === 'sign',
        )
        await other.close()
        if (!mobile) {
          await page.route('**/UpdateAppearance', (route) => route.abort('connectionfailed'))
          await page.getByLabel('内容字体大小', { exact: true }).fill('17')
          await page.getByRole('alert').filter({ hasText: '外观尚未同步' }).waitFor()
          await page.unroute('**/UpdateAppearance')
          await page.getByRole('alert').getByRole('button', { name: '重试', exact: true }).click()
          await until(async () => (await rpc('GetPreferences', {}, token)).appearance.dark.contentSize === 17)
          const remote = await rpc('GetPreferences', {}, token)
          remote.appearance.dark.contentSize = 19
          await rpc(
            'UpdateAppearance',
            { appearance: remote.appearance, version: remote.appearanceVersion },
            token,
          )
          await page.getByLabel('内容字体大小', { exact: true }).fill('16')
          await page.getByRole('alert').filter({ hasText: '外观已在其他设备更新' }).waitFor()
          assert.equal(await page.getByLabel('内容字体大小', { exact: true }).inputValue(), '19')
          await page
            .getByLabel('外观配置文件')
            .setInputFiles({
              name: 'theme.json',
              mimeType: 'application/json',
              buffer: Buffer.from(JSON.stringify(exported)),
            })
          await until(async () => (await rpc('GetPreferences', {}, token)).appearance.dark.contentSize === 20)
        }

        await navigate('主页')
        const home = page.getByRole('textbox', { name: '交给 Clara', exact: true })
        const beforeNew=(await rpc('ListConversations',{},token)).conversations.length
        await home.fill('未发送的草稿')
        await drawer()
        await page.locator('.nav-shortcuts').getByRole('button',{name:'新聊天',exact:true}).click()
        assert.equal(await home.inputValue(),'')
        await home.fill('另一份草稿')
        await drawer()
        await recent.locator('.sidebar-section-heading').hover()
        await page.locator('.new-conversation').click()
        assert.equal(await home.inputValue(),'')
        assert(await home.evaluate(node=>document.activeElement===node))
        assert.equal((await rpc('ListConversations',{},token)).conversations.length,beforeNew)

        await home.fill('')
        await home.pressSequentially('hello...')
        assert.equal(await home.inputValue(), 'hello…')
        await home.press('Backspace')
        assert.equal(await home.inputValue(), 'hello...')
        await home.fill('')
        await home.pressSequentially('`x!=y` https://example.test/a->')
        assert.equal(await home.inputValue(), '`x!=y` https://example.test/a->')
        await home.fill('"pasted"...')
        assert.equal(await home.inputValue(), '"pasted"...')
        await home.fill('')
        await home.pressSequentially('a <-> b <= c')
        assert.equal(await home.inputValue(), 'a ↔ b ≤ c')
        await home.fill('')
        await home.dispatchEvent('compositionstart')
        await home.pressSequentially('"')
        await home.dispatchEvent('compositionend')
        assert.equal(await home.inputValue(), '"')
        await home.fill('before after')
        await home.evaluate((node) => node.setSelectionRange(6, 6))
        await home.pressSequentially('...')
        assert.equal(await home.inputValue(), 'before… after')
        assert.equal(await home.evaluate((node) => node.selectionStart), 7)
        await home.fill('请简单问候')
        await button('发送消息').click()
        await page.locator('.ordinary-message.theirs').last().waitFor()
        await until(async () => (await button('停止回复').count()) === 0)
        await waitForBottomSpace(page)
        await page.screenshot({ path: join(results, name + '-chat.png') })
        const width = await page.locator('.chat-content').evaluate((node) => node.clientWidth)
        assert(width > viewport.width - (mobile ? 50 : 350))
        await page.getByRole('textbox', { name: '发送消息', exact: true }).fill('多行\n'.repeat(5))
        await waitForBottomSpace(page)
        await page.getByRole('textbox', { name: '发送消息', exact: true }).fill('')
        // A real protocol snapshot verifies Markdown and delayed media reflow without changing the model.
        const chatId = new URL(page.url()).hash.slice(1).split('=')[1]
        const snapshot = await rpc('GetTimeline', { id: decodeURIComponent(chatId) }, token)
        const answer = snapshot.messages.findLast((message) => message.role === 'assistant')
        answer.text =
          '```diff\n--- a/example\n+++ b/example\n@@ -1 +1 @@\n-old\n+new\n```\n\n' +
          '一段用于验证滚动的内容。\n\n'.repeat(45)
        await page.route('**/GetTimeline', (route) => route.fulfill({ json: snapshot }))
        await page.reload()
        await page.locator('.diff-added').waitFor()
        assert.equal(await page.locator('.diff-added').textContent(), '+new\n')
        assert.notEqual(await page.locator('pre').last().evaluate(node=>getComputedStyle(node).backgroundColor),'rgb(23, 23, 23)')
        assert.equal(
          await page.locator('.diff-added').evaluate((node) => getComputedStyle(node).backgroundColor),
          'rgba(0, 0, 0, 0)',
        )
        await page.locator('.timeline').evaluate((node) => {
          node.scrollTop = 0
        })
        await button('返回最新消息').waitFor()
        await page.screenshot({ path: join(results, name + '-diff.png') })
        await page.setViewportSize({ ...viewport, height: viewport.height - 80 })
        assert.equal(await page.locator('.timeline').evaluate((node) => node.scrollTop), 0)
        await button('返回最新消息').click()
        await waitForBottomSpace(page)
        await page.unroute('**/GetTimeline')
        await page.setViewportSize(viewport)
        await verifyConversationActivity(page, { mobile, drawer, token, rpc })
        assert.deepEqual(failures, [])
        await context.close()
        console.log(name + ': personalization passed')
      }
    } finally {
      await browser.close()
    }
  }
} finally {
  try {
    process.kill(-server.pid, 'SIGTERM')
  } catch {}
  await rm(dir, { recursive: true, force: true })
}
