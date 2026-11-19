import assert from 'node:assert/strict'
import { join } from 'node:path'

const wikiRPC = '/api/rpc/clara.v1.KnowledgeSpacesService/'

export async function verifyKnowledgeSpaces(browser,{base,name,mobile,viewport,results,rpc}) {
  const password = 'wiki-browser-password'
  const ownerEmail = name + '-owner@wiki.test'
  const editorEmail = name + '-editor@wiki.test'
  async function account(email) {
    const response = await rpc('Register',{email,password})
    assert(response.ok,await response.clone().text())
    return await response.json()
  }
  const [owner,member] = await Promise.all([account(ownerEmail),account(editorEmail)])
  const contexts = []
  async function open(token,url=base) {
    const context = await browser.newContext({viewport,hasTouch:mobile,colorScheme:'dark'})
    contexts.push(context)
    await context.addInitScript(token => localStorage.setItem('clara-session',token),token)
    const page = await context.newPage()
    page.setDefaultTimeout(12_000)
    await page.goto(url)
    return page
  }
  const button = (scope,label) => scope.getByRole('button',{name:label,exact:true})
  const heading = (scope,label) => scope.getByRole('heading',{name:label,exact:true})
  const dialog = (scope,label) => scope.getByRole('dialog',{name:label,exact:true})
  const editor = page => page.getByRole('textbox',{name:'页面正文',exact:true})
  const toolbar = page => page.getByRole('toolbar',{name:'页面排版',exact:true})
  const pane = (page,label) => page.getByRole('complementary',{name:label,exact:true})
  const spacesSidebar = page => pane(page,'资料空间导航')
  const bodyText = (page,text) => editor(page).getByText(text,{exact:false}).waitFor()
  async function drawer(page) {
    if (mobile && !await button(page,'关闭导航').isVisible()) await button(page,'展开导航').click()
  }
  async function nav(page,label) {
    await drawer(page)
    await button(page.getByRole('navigation',{name:'主导航',exact:true}),label).click()
  }
  async function chooseCreate(page,label,capture=false) {
    await drawer(page)
    const trigger = button(spacesSidebar(page),'创建')
    await trigger.click()
    const menu = page.getByRole('menu').filter({has:page.getByRole('menuitem',{name:'资料空间',exact:true})})
    await menu.waitFor()
    assert.equal(await trigger.getAttribute('aria-expanded'),'true')
    const actions = ['页面','文件夹','资料空间','上传文件']
    const labels = (await menu.getByRole('menuitem').allTextContents()).map(label => label.trim())
    assert.deepEqual(labels.filter(label => actions.includes(label)),actions)
    if (capture) await page.screenshot({path:join(results,name + '-knowledge-create-menu.png')})
    await menu.getByRole('menuitem',{name:label,exact:true}).click()
    await menu.waitFor({state:'hidden'})
  }
  async function sync(page) {
    await page.getByText('已同步',{exact:true}).waitFor()
  }
  async function selectAction(page,menuLabel,itemLabel,triggerLabel=menuLabel) {
    await button(page,triggerLabel).click()
    const menu = page.getByRole('menu',{name:menuLabel,exact:true})
    await menu.getByRole('menuitem',{name:itemLabel,exact:true}).click()
    await menu.waitFor({state:'hidden'})
  }
  const pageAction = (page,label) => selectAction(page,'页面菜单',label)
  const format = (page,label) => selectAction(page,'文字样式',label)
  async function savePage(page,title,formTitle) {
    const form = dialog(page,formTitle)
    await form.getByLabel('页面名称').fill(title)
    await button(form,'创建页面').click()
    await heading(page,title).waitFor()
    await editor(page).waitFor()
    await sync(page)
  }
  async function createSpace(page,title,description='',capture=false) {
    await chooseCreate(page,'资料空间',capture)
    const form = dialog(page,'创建资料空间')
    await form.getByLabel('空间名称').fill(title)
    if (description) await form.getByLabel('空间说明').fill(description)
    await button(form,'创建空间').click()
    await heading(page,title).waitFor()
    return page.url()
  }

  try {
    const ownerPage = await open(owner.token)
    await nav(ownerPage,'资料空间')
    await heading(ownerPage,'全部').waitFor()
    const spaceURL = await createSpace(ownerPage,'研发团队资料','团队维护的部署流程与手册',true)
    assert.match(spaceURL,/\/spaces\/[^/]+$/)
    const overview = ownerPage.getByRole('tab',{name:'概览',exact:true}).or(button(ownerPage,'概览'))
    await overview.waitFor()
    assert.equal(await overview.getAttribute('aria-selected') ?? await overview.getAttribute('aria-pressed'),'true')
    await drawer(ownerPage)
    const spaceList = spacesSidebar(ownerPage)
    const spaceLink = spaceList.getByRole('link',{name:/^研发团队资料/})
    await spaceList.getByText('全部',{exact:true}).waitFor()
    assert.equal(await spaceList.getByRole('link',{name:'全部',exact:true}).count(),0)
    assert.equal(await button(spaceList,'全部').count(),0)
    assert.equal(await button(spaceList,'回收站').count(),1)
    for (const label of ['你的条目','与你共享']) {
      assert.equal(await spaceList.getByText(label,{exact:true}).count(),0)
    }
    assert.equal(await spaceLink.getAttribute('aria-current'),'page')
    await button(spaceList,'文件').click()
    await heading(ownerPage,'全部').waitFor()
    await ownerPage.screenshot({path:join(results,name + '-knowledge-home.png')})
    await drawer(ownerPage)
    await spaceLink.click()
    await ownerPage.waitForURL(spaceURL)

    await drawer(ownerPage)
    await selectAction(ownerPage,'空间操作 研发团队资料','共享空间')
    const share = dialog(ownerPage,'共享资料空间')
    await share.getByLabel('账号邮箱').fill(editorEmail)
    await share.getByLabel('邀请权限').selectOption('editor')
    await button(share,'发送邀请').click()
    await share.getByText('等待接受',{exact:false}).waitFor()
    await button(share,'关闭').click()

    await drawer(ownerPage)
    await button(spaceList,'文件').click()
    await chooseCreate(ownerPage,'页面')
    const destination = dialog(ownerPage,'选择页面所在的资料空间')
    await button(destination,'研发团队资料').click()
    await dialog(ownerPage,'新建页面').waitFor()
    await button(dialog(ownerPage,'新建页面'),'取消').click()
    await drawer(ownerPage)
    await spaceLink.click()
    await ownerPage.waitForURL(spaceURL)

    await selectAction(ownerPage,'新建空间内容','页面','新建')
    await savePage(ownerPage,'星舰部署规范','新建页面')
    const pageURL = ownerPage.url()
    assert.match(pageURL,/\/spaces\/[^/]+\/pages\/[^/]+$/)
    await editor(ownerPage).click()
    await format(ownerPage,'小标题')
    await ownerPage.keyboard.insertText('发布顺序')
    await editor(ownerPage).getByRole('heading',{level:2,name:'发布顺序'}).waitFor()
    await editor(ownerPage).press('End')
    await editor(ownerPage).press('Enter')
    await ownerPage.keyboard.insertText('先确认飞行计划。')
    await sync(ownerPage)

    await drawer(ownerPage)
    await button(spacesSidebar(ownerPage),'搜索空间页面').click()
    await ownerPage.getByRole('textbox',{name:'搜索 Wiki 页面',exact:true}).fill('星舰部署规范')
    await ownerPage.getByRole('region',{name:'页面搜索结果',exact:true}).getByRole('link',{name:/星舰部署规范/}).click()
    await ownerPage.waitForURL(pageURL)
    await sync(ownerPage)

    const peer = await open(member.token,base + '/spaces')
    await drawer(peer)
    const peerSidebar = spacesSidebar(peer)
    await peerSidebar.getByRole('button',{name:/^研发团队资料\s*邀请$/}).click()
    const invitations = dialog(peer,'空间邀请')
    await button(invitations,'接受邀请').click()
    await invitations.waitFor({state:'hidden'})
    await drawer(peer)
    await peerSidebar.getByRole('link',{name:/^研发团队资料\s*共享$/}).click()
    await peer.waitForURL(spaceURL)
    await peer.goto(pageURL)
    await heading(peer,'星舰部署规范').waitFor()
    await bodyText(peer,'先确认飞行计划。')
    await sync(peer)
    await ownerPage.evaluate(() => window.dispatchEvent(new Event('focus')))
    await drawer(ownerPage)
    await spaceList.getByRole('link',{name:/^研发团队资料\s*共享$/}).waitFor()
    if (mobile) await button(ownerPage,'关闭导航').click()

    let bothResolve
    const sentBoth = new Promise(resolve => {bothResolve=resolve})
    let release
    const gate = new Promise(resolve => {release=resolve})
    const arrivals = []
    const pattern = '**' + wikiRPC + 'ApplyPageSteps'
    const hold = async route => {
      arrivals.push(route.request().postDataJSON().baseRevision)
      if (arrivals.length === 2) bothResolve()
      await gate
      await route.continue()
    }
    await Promise.all([ownerPage.route(pattern,hold,{times:1}),peer.route(pattern,hold,{times:1})])
    try {
      async function type(page,text) {
        await editor(page).getByText('先确认飞行计划。',{exact:true}).click()
        await editor(page).press('End')
        await page.keyboard.insertText(text)
      }
      await Promise.all([type(ownerPage,'所有者并发测试'),type(peer,'编辑者并发测试')])
      let timeout
      try {
        await Promise.race([sentBoth,new Promise((_,reject) => {timeout=setTimeout(() => reject(new Error('Both editors did not submit')),6000)})])
      } finally {clearTimeout(timeout)}
      assert.deepEqual(arrivals.slice(0,2),[arrivals[0],arrivals[0]])
    } finally {release()}
    for (const page of [ownerPage,peer]) {
      await bodyText(page,'所有者并发测试')
      await bodyText(page,'编辑者并发测试')
      await sync(page)
    }

    await editor(ownerPage).getByText('所有者并发测试',{exact:false}).click()
    await editor(ownerPage).press('End')
    await editor(ownerPage).press('Enter')
    await format(ownerPage,'任务清单')
    await ownerPage.keyboard.insertText('检查告警')
    const task = editor(ownerPage).getByRole('checkbox',{name:'完成任务',exact:true})
    await task.check()
    await editor(peer).getByRole('checkbox',{name:'完成任务',exact:true}).waitFor()
    await peer.waitForFunction(() => document.querySelector('.wiki-prose [data-task] input')?.checked)
    await sync(ownerPage)

    await pageAction(ownerPage,'Markdown')
    const source = dialog(ownerPage,'页面 Markdown')
    assert.match(await source.getByLabel('Markdown 正文').inputValue(),/^## 发布顺序/m)
    assert.match(await source.getByLabel('Markdown 正文').inputValue(),/\[x\] 检查告警/)
    await button(source,'关闭').click()
    await button(ownerPage,'讨论').click()
    const discussion = pane(ownerPage,'讨论')
    await discussion.getByLabel('撰写评论').fill('请补充回滚步骤')
    await button(discussion,'发表评论').click()
    await discussion.getByText('请补充回滚步骤',{exact:true}).waitFor()
    await button(discussion,'关闭讨论').click()

    await pageAction(ownerPage,'附件')
    const attachments = pane(ownerPage,'附件')
    await ownerPage.getByLabel('页面附件文件',{exact:true}).setInputFiles({
      name:'检查清单.txt',mimeType:'text/plain',buffer:Buffer.from('安全部署检查'),
    })
    await attachments.getByText('检查清单.txt',{exact:true}).waitFor()
    await button(attachments,'关闭附件').click()

    if (!mobile) {
      await button(ownerPage,'历史版本').click()
      const history = pane(ownerPage,'历史版本')
      await history.getByRole('button',{name:/^预览版本 /}).first().waitFor()
      await button(history,'关闭历史版本').click()
    }
    await ownerPage.screenshot({path:join(results,name + '-knowledge-page.png')})

    const agent = pane(ownerPage,'页面 Agent')
    const draft = agent.getByRole('textbox',{name:'给页面 Agent 发消息',exact:true})
    const move = button(agent,'移动页面 Agent')
    const agentSize = expanded => agent.and(ownerPage.locator(`[data-expanded="${expanded}"]`))
    const agentAnchor = value => agent.and(ownerPage.locator(`[data-anchor="${value}"]`))
    const captureAgent = suffix => ownerPage.screenshot({path:join(results,name + '-knowledge-agent-' + suffix + '.png')})
    const editorBounds = await editor(ownerPage).boundingBox()
    if (!mobile) assert((await toolbar(ownerPage).boundingBox()).height <= 48,'页面排版工具栏应保持轻量单行')
    await agentSize(false).waitFor()
    await agentAnchor(mobile ? 'bottom-center' : 'bottom-right').waitFor()
    await captureAgent('collapsed')

    const question = '请总结这篇部署规范'
    const documentHeading = editor(ownerPage).getByRole('heading',{level:2,name:'发布顺序',exact:true})
    await draft.focus()
    await draft.fill(question)
    assert.equal(await agent.getAttribute('data-expanded'),'false')
    await button(agent,'展开页面 Agent').click()
    await agentSize(true).waitFor()
    assert.equal(await draft.inputValue(),question)
    assert.equal((await editor(ownerPage).boundingBox()).width,editorBounds.width)
    await documentHeading.click()
    await agentSize(false).waitFor()
    assert.equal(await draft.inputValue(),question)
    assert(await editor(ownerPage).evaluate(node => node.contains(document.activeElement)))

    const pageSend = ownerPage.waitForRequest(request => request.url().endsWith('/SendMessage') && request.method() === 'POST')
    const send = button(agent,'发送页面消息')
    await send.click()
    const [,,spaceId,,pageId] = new URL(pageURL).pathname.split('/')
    const sent = (await pageSend).postDataJSON()
    assert.deepEqual(sent.knowledgeReferences,[{spaceId,pageId}])
    assert(!sent.knowledgeEdit)
    await agentSize(true).waitFor()
    await agent.getByText(question,{exact:true}).waitFor()
    await agent.locator('article[data-role="assistant"]').first().waitFor()
    await send.waitFor()
    await captureAgent('expanded')
    await button(agent,'折叠页面 Agent').click()
    await agentSize(false).waitFor()

    assert(!await editor(ownerPage).evaluate(node => node.contains(document.activeElement)))
    // Simulate another tab sending a new turn to the same page conversation.
    // The demo model's timeline fixture keeps this turn active while we focus the editor.
    const passive = await rpc('SendMessage',{
      id:sent.id,text:'请核对部署顺序 TIMELINE_LIVE_TEST',requestId:'wiki-agent-passive-turn',
      knowledgeReferences:[{spaceId,pageId}],
    },owner.token)
    assert(passive.ok,await passive.clone().text())
    await agentSize(true).waitFor()
    await button(agent,'停止回复').waitFor()
    await editor(ownerPage).focus()
    await ownerPage.keyboard.press('End')
    assert(await editor(ownerPage).evaluate(node => node.contains(document.activeElement)))
    await agentSize(false).waitFor()
    const reopened = await agent.evaluateHandle(element => {
      let expanded = false
      const observer = new MutationObserver(records => {
        expanded ||= element.getAttribute('data-expanded') === 'true' || records.some(record => record.oldValue === 'true')
      })
      observer.observe(element,{attributes:true,attributeFilter:['data-expanded'],attributeOldValue:true})
      return () => {
        observer.disconnect()
        return expanded
      }
    })
    await ownerPage.keyboard.insertText('补充校对记录')
    await bodyText(ownerPage,'补充校对记录')
    await send.waitFor()
    await ownerPage.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    assert.equal(await reopened.evaluate(finish => finish()),false)
    await reopened.dispose()
    assert.equal(await agent.getAttribute('data-expanded'),'false')

    async function anchorAgent(label, anchor) {
      if (mobile) await move.tap()
      else await move.press('Enter')
      const dockMenu = ownerPage.getByRole('menu',{name:'页面 Agent 停靠位置',exact:true})
      await dockMenu.getByRole('menuitemradio',{name:label,exact:true}).click()
      await agentAnchor(anchor).waitFor()
    }
    if (!mobile) {
      const [workspace,handle,dock] = await Promise.all([
        ownerPage.getByRole('main').boundingBox(),move.boundingBox(),agent.boundingBox(),
      ])
      const x = handle.x + handle.width / 2
      const y = handle.y + handle.height / 2
      await ownerPage.mouse.move(x,y)
      await ownerPage.mouse.down()
      try {
        await ownerPage.mouse.move(workspace.x + x - dock.x + 8,workspace.y + y - dock.y + 8,{steps:12})
      } finally {
        await ownerPage.mouse.up()
      }
      await agentAnchor('top-left').waitFor()
    }
    const preferredAnchor = mobile ? 'top-center' : 'bottom-center'
    await anchorAgent(mobile ? '顶部居中' : '底部居中',preferredAnchor)
    await sync(ownerPage)
    await ownerPage.reload()
    await agentSize(false).waitFor()
    await agentAnchor(preferredAnchor).waitFor()
    await editor(ownerPage).waitFor()
    await sync(ownerPage)
    if (mobile) await anchorAgent('底部居中','bottom-center')
    const [dock,workspace] = await Promise.all([agent.boundingBox(),ownerPage.getByRole('main').boundingBox()])
    assert(dock.x >= -1 && dock.y >= -1 && dock.x + dock.width <= viewport.width + 1 && dock.y + dock.height <= viewport.height + 1,
      '页面 Agent should stay inside the viewport')
    assert(Math.abs((dock.x + dock.width / 2) - (workspace.x + workspace.width / 2)) <= 12,
      '页面 Agent should be centered in the workspace')
    await captureAgent('center')
    const restoredConversation = ownerPage.waitForResponse(response => response.ok() && response.url().endsWith('/GetTimeline'))
    await draft.focus()
    await restoredConversation
    await ownerPage.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    assert.equal(await agent.getAttribute('data-expanded'),'false')

    await ownerPage.goto(spaceURL)
    await ownerPage.getByRole('textbox',{name:'搜索此空间',exact:true}).fill('发布顺序')
    await ownerPage.getByRole('region',{name:'页面搜索结果',exact:true}).getByText('星舰部署规范',{exact:true}).waitFor()
    await button(ownerPage,'共享空间').click()
    const sharing = dialog(ownerPage,'共享资料空间')
    await sharing.getByLabel(editorEmail + ' 的权限').selectOption('viewer')
    await peer.getByText('只读',{exact:true}).waitFor()
    assert.equal(await editor(peer).getAttribute('contenteditable'),'false')
    await button(sharing,'移除成员 ' + editorEmail).click()
    await button(dialog(ownerPage,'移除成员'),'移除成员').click()
    await heading(peer,'无法访问此页面').waitFor()
    assert.equal(await editor(peer).count(),0)
    await button(sharing,'关闭').click()

    await nav(ownerPage,'主页')
    if (mobile) await button(ownerPage,'展开导航').click()
    if (!mobile) await ownerPage.getByRole('region',{name:'项目',exact:true}).locator('.sidebar-section-heading').hover()
    await button(ownerPage,'创建项目').click()
    const project = dialog(ownerPage,'创建项目')
    await project.getByLabel('项目名称').fill('发布项目')
    await button(project,'创建项目').click()
    await project.waitFor({state:'hidden'})
    if (!mobile) await button(ownerPage,'发布项目').hover()
    await button(ownerPage,'项目选项 发布项目').click()
    await ownerPage.getByRole('menuitem',{name:'项目设置',exact:true}).click()
    const projectSettings = dialog(ownerPage,'项目设置')
    await projectSettings.getByRole('checkbox',{name:'研发团队资料',exact:true}).check()
    await button(projectSettings,'保存设置').click()
    await projectSettings.waitFor({state:'hidden'})
    const sidebar = await rpc('GetSidebar',{},owner.token)
    assert(sidebar.ok,await sidebar.clone().text())
    assert.deepEqual((await sidebar.json()).sidebar.groups.find(item => item.title === '发布项目').knowledgeSources.spaceIds,[spaceId])
    if (mobile) await button(ownerPage,'关闭导航').click()
    const chat = ownerPage.getByRole('textbox',{name:'交给 Clara',exact:true})
    await chat.press('@')
    await ownerPage.keyboard.insertText('星舰部署规范')
    await ownerPage.getByRole('option',{name:'星舰部署规范',exact:true}).click()
    await button(ownerPage,'移除 Wiki 引用 星舰部署规范').waitFor()
    await chat.fill('请查阅这一页')
    const ordinaryMessage = ownerPage.waitForRequest(request => request.url().endsWith('/SendMessage') && request.method() === 'POST')
    await button(ownerPage,'发送消息').click()
    assert.deepEqual((await ordinaryMessage).postDataJSON().knowledgeReferences,[{spaceId,pageId}])

    await ownerPage.goto(pageURL)
    await editor(ownerPage).waitFor()
    await sync(ownerPage)
    await pageAction(ownerPage,'新建子页面')
    await savePage(ownerPage,'回滚子页','新建子页面')
    const childURL = ownerPage.url()
    const childID = new URL(childURL).pathname.split('/').at(-1)
    await pageAction(ownerPage,'将页面移到回收站')
    await button(dialog(ownerPage,'将页面移到回收站'),'移到回收站').click()
    await ownerPage.waitForURL(pageURL)
    await ownerPage.goto(spaceURL)
    await selectAction(ownerPage,'空间操作','空间回收站')
    const spaceTrash = ownerPage.getByRole('region',{name:'空间回收站',exact:true})
    await spaceTrash.getByText('回滚子页',{exact:true}).waitFor()

    const deletedSpace = '待恢复资料空间'
    const deletedSpaceURL = await createSpace(ownerPage,deletedSpace)
    await selectAction(ownerPage,'空间操作','移到回收站')
    const confirmDeleteSpace = dialog(ownerPage,'将空间移到回收站')
    await button(confirmDeleteSpace,'移到回收站').click()
    await confirmDeleteSpace.waitFor({state:'hidden'})

    const deletedFile = '回收核对清单.txt'
    const fileChooser = ownerPage.waitForEvent('filechooser')
    await chooseCreate(ownerPage,'上传文件')
    await (await fileChooser).setFiles({
      name:deletedFile,mimeType:'text/plain',buffer:Buffer.from('资料空间统一回收站'),
    })
    await button(ownerPage,'文件选项 '+deletedFile).click()
    await button(ownerPage,'移到回收站').click()
    await button(ownerPage,deletedFile).waitFor({state:'hidden'})

    await drawer(ownerPage)
    await button(spacesSidebar(ownerPage),'回收站').click()
    const trash = ownerPage.getByRole('main')
    await heading(trash,'回收站').waitFor()
    const trashRow = title => trash.getByRole('listitem').filter({has:ownerPage.getByText(title,{exact:true})})
    const deletedItems = [deletedFile,'回滚子页',deletedSpace]
    for (const title of deletedItems) await trashRow(title).waitFor()
    await ownerPage.screenshot({path:join(results,name + '-knowledge-global-trash.png')})
    for (const title of deletedItems) {
      await trashRow(title).getByRole('button',{name:/^恢复/}).click()
      await trashRow(title).waitFor({state:'hidden'})
    }
    await drawer(ownerPage)
    await button(spacesSidebar(ownerPage),'文件').click()
    await button(ownerPage,deletedFile).waitFor()
    await ownerPage.goto(childURL)
    await heading(ownerPage,'回滚子页').waitFor()
    await ownerPage.goto(deletedSpaceURL)
    await heading(ownerPage,deletedSpace).waitFor()

    const deletedAgain = await Promise.all([
      rpc('DeleteFile',{path:'/' + deletedFile},owner.token),
      fetch(base + wikiRPC + 'DeletePage',{
        method:'POST',
        headers:{authorization:'Bearer ' + owner.token,'content-type':'application/json','connect-protocol-version':'1'},
        body:JSON.stringify({spaceId,pageId:childID}),
      }),
    ])
    for (const response of deletedAgain) assert(response.ok,await response.clone().text())
    await drawer(ownerPage)
    await button(spacesSidebar(ownerPage),'回收站').click()
    await trashRow(deletedFile).waitFor()
    await trashRow('回滚子页').waitFor()
    await button(trash,'清空回收站').click()
    const clear = dialog(ownerPage,'清空回收站')
    await button(clear,'清空回收站').click()
    await clear.waitFor({state:'hidden'})
    await heading(trash,'回收站为空').waitFor()
  } finally {
    await Promise.all(contexts.map(context => context.close()))
  }
}
