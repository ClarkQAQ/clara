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
  const pane = (page,label) => page.getByRole('complementary',{name:label,exact:true})
  const bodyText = (page,text) => editor(page).getByText(text,{exact:false}).waitFor()
  async function nav(page,label) {
    if (mobile) await button(page,'展开导航').click()
    await button(page.getByRole('navigation',{name:'主导航',exact:true}),label).click()
  }
  async function sync(page) {
    await page.getByText('已同步',{exact:true}).waitFor()
  }
  async function createPage(page,title,child=false) {
    await button(page,child ? '新建子页面' : '新建页面').click()
    const form = dialog(page,child ? '新建子页面' : '新建页面')
    await form.getByLabel('页面名称').fill(title)
    await button(form,'创建页面').click()
    await heading(page,title).waitFor()
    await editor(page).waitFor()
    await sync(page)
  }

  try {
    const ownerPage = await open(owner.token)
    await nav(ownerPage,'资料空间')
    const home = ownerPage.getByRole('region',{name:'资料空间',exact:true})
    await button(home,'创建空间').click()
    const create = dialog(ownerPage,'创建资料空间')
    await create.getByLabel('空间名称').fill('研发团队资料')
    await create.getByLabel('空间说明').fill('团队维护的部署流程与手册')
    await button(create,'创建空间').click()
    await heading(ownerPage,'研发团队资料').waitFor()
    const spaceURL = ownerPage.url()
    assert.match(spaceURL,/\/spaces\/[^/]+$/)

    await button(ownerPage,'共享空间').click()
    const share = dialog(ownerPage,'共享资料空间')
    await share.getByLabel('账号邮箱').fill(editorEmail)
    await share.getByLabel('邀请权限').selectOption('editor')
    await button(share,'发送邀请').click()
    await share.getByText('等待接受',{exact:false}).waitFor()
    await button(share,'关闭').click()

    await createPage(ownerPage,'星舰部署规范')
    const pageURL = ownerPage.url()
    assert.match(pageURL,/\/spaces\/[^/]+\/pages\/[^/]+$/)
    await editor(ownerPage).click()
    await button(ownerPage.getByRole('toolbar',{name:'页面排版'}),'小标题').click()
    await ownerPage.keyboard.insertText('发布顺序')
    await editor(ownerPage).getByRole('heading',{level:2,name:'发布顺序'}).waitFor()
    await editor(ownerPage).press('End')
    await editor(ownerPage).press('Enter')
    await ownerPage.keyboard.insertText('先确认飞行计划。')
    await sync(ownerPage)

    const peer = await open(member.token,base + '/spaces')
    const invitations = peer.getByRole('region',{name:'空间邀请',exact:true})
    await button(invitations,'接受邀请').click()
    await invitations.waitFor({state:'hidden'})
    await peer.goto(pageURL)
    await heading(peer,'星舰部署规范').waitFor()
    await bodyText(peer,'先确认飞行计划。')
    await sync(peer)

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
    await button(ownerPage.getByRole('toolbar',{name:'页面排版'}),'任务清单').click()
    await ownerPage.keyboard.insertText('检查告警')
    const task = editor(ownerPage).getByRole('checkbox',{name:'完成任务',exact:true})
    await task.check()
    await editor(peer).getByRole('checkbox',{name:'完成任务',exact:true}).waitFor()
    await peer.waitForFunction(() => document.querySelector('.wiki-prose [data-task] input')?.checked)
    await sync(ownerPage)

    await button(ownerPage,'Markdown').click()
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

    await button(ownerPage,'附件').click()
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

    await button(ownerPage,'页面 Agent').click()
    const agent = pane(ownerPage,'页面 Agent')
    await agent.getByRole('textbox',{name:'给页面 Agent 发消息',exact:true}).fill('请总结这篇部署规范')
    const pageSend = ownerPage.waitForRequest(request => request.url().endsWith('/SendMessage') && request.method() === 'POST')
    await button(agent,'发送页面消息').click()
    const [,,spaceId,,pageId] = new URL(pageURL).pathname.split('/')
    assert.deepEqual((await pageSend).postDataJSON().knowledgeReferences,[{spaceId,pageId}])
    await agent.getByText('请总结这篇部署规范',{exact:true}).waitFor()
    await button(agent,'关闭页面 Agent').click()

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
    await createPage(ownerPage,'回滚子页',true)
    await button(ownerPage,'将页面移到回收站').click()
    await button(dialog(ownerPage,'将页面移到回收站'),'移到回收站').click()
    await ownerPage.waitForURL(pageURL)
    await ownerPage.goto(spaceURL)
    await button(ownerPage,'回收站').click()
    const trash = ownerPage.getByRole('region',{name:'空间回收站',exact:true})
    await trash.getByText('回滚子页',{exact:true}).waitFor()
    await button(trash,'恢复页面').click()
    await trash.getByText('回滚子页',{exact:true}).waitFor({state:'hidden'})
  } finally {
    await Promise.all(contexts.map(context => context.close()))
  }
}
