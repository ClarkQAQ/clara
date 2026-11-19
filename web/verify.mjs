import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, mkdir, readFile, rm } from 'node:fs/promises'
import { createServer as createHTTPServer } from 'node:http'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'
import { verifySessionErrors } from './verify-session-errors.mjs'
import { verifyTemporaryChat } from './verify-temporary-chat.mjs'
import { verifyContextOperations } from './verify-context-operations.mjs'
import { verifyAgentTurnNavigation } from './verify-agent-turn-navigation.mjs'
import { verifyTurnReplies } from './verify-turn-replies.mjs'
import { verifyFace } from './verify-face.mjs'
import { verifyLibrary } from './verify-library.mjs'
import { verifyKnowledgeSpaces } from './verify-knowledge-spaces.mjs'
import { verifyClaraReactions } from './verify-clara-reactions.mjs'
import { verifyConversationSync } from './verify-conversation-activity.mjs'
import { verifySwagger } from './verify-swagger.mjs'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const dir = await mkdtemp(join(tmpdir(), 'clara-e2e-'))
const results = process.env.CLARA_TEST_RESULTS || join(root,'test-results')
const port = await new Promise((resolve, reject) => {
  const server = createServer().listen(0, '127.0.0.1', () => {
    const port = server.address().port
    server.close(error => error ? reject(error) : resolve(port))
  })
})
const base = `http://127.0.0.1:${port}`
const upstream = createHTTPServer(async (request, response) => {
  if(request.url?.startsWith('/bot')){
    const parts=[]
    for await (const part of request) parts.push(part)
    const input=JSON.parse(Buffer.concat(parts))
    response.writeHead(200,{'content-type':'application/json'})
    if(request.url.endsWith('/getUpdates')){
      const bot=Number(request.url.match(/^\/bot(\d+):/)[1])
      response.end(JSON.stringify({ok:true,result:input.offset>1?[]:[{update_id:1,message:{message_id:1,chat:{id:bot},text:'来自 Telegram 的渠道验证'}}]}))
    }else{
      response.end(JSON.stringify({ok:true,result:{message_id:2}}))
    }
    return
  }
  if(request.url==='/v1/models'){
    response.writeHead(200,{'content-type':'application/json'})
    response.end(JSON.stringify({data:[{id:'native-test'},{id:'unused-test'},...Array.from({length:65},(_,i)=>({id:'fixture-model-'+String(i).padStart(2,'0')}))]}))
    return
  }
  const chunks = []
  for await (const chunk of request) chunks.push(chunk)
  const {model,reasoning} = JSON.parse(Buffer.concat(chunks))
  const usedSecondary=request.headers.authorization==='Bearer fixture-secondary'
  response.writeHead(200, {'content-type':'application/json'})
  response.end(JSON.stringify({id:'resp_fixture',model,status:'completed',reasoning,usedSecondary,output:[],usage:{input_tokens:2,output_tokens:3,total_tokens:5}}))
})
await new Promise(resolve => upstream.listen(0, '127.0.0.1', resolve))
const upstreamURL = `http://127.0.0.1:${upstream.address().port}`
const adminCredentials = {email:'admin@example.test',password:'browser-admin-password'}
const adminReads = ['ListAccounts','RevealModelChannelValue','ListRoutingOptions','ListModelChannels','ListManagedModels','ListRequestLogs','WatchRequestLogs','ListAudit','GetDiagnostics','ListAdminMessageFeedback','GetAdminMessageFeedback']
function rpc(method, payload, token) {
  return fetch(`${base}/api/rpc/clara.v1.CloudService/${method}`,{
    method:'POST',
    headers:{'content-type':'application/json','connect-protocol-version':'1',...(token ? {authorization:'Bearer '+token} : {})},
    body:JSON.stringify(payload),
  })
}

function captureClipboard() {
  Object.defineProperty(navigator,'clipboard',{value:{
    writeText:async text=>{window.copiedMessage=text},
  }})
}

async function verifyAdmin(browser, viewport, mobile, name, gatewayToken) {
  const context = await browser.newContext({viewport,hasTouch:mobile,colorScheme:'dark',acceptDownloads:true})
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  try {
    const button = label => page.getByRole('button',{name:label,exact:true}).or(page.getByRole('menuitem',{name:label,exact:true})).or(page.getByRole('menuitemradio',{name:label,exact:true}))
    const heading = label => page.getByRole('heading',{name:label,exact:true})
    const rail = page.getByRole('navigation',{name:'主导航'})
    const admin = page.getByRole('navigation',{name:'后台管理'})
    const profileButton = rail.getByRole('button',{name:'账号菜单',exact:true})
    const profile = page.getByRole('group',{name:'账号菜单',exact:true})
    const settingsSidebar = page.getByRole('complementary',{name:'设置导航'})
    const adminSidebar = page.getByRole('complementary',{name:'管理导航'})
    const openDrawer = async () => {
      if (mobile && !(await rail.isVisible())) await button('展开导航').tap()
    }
    const clickSection = async label => {
      await openDrawer()
      await admin.getByRole('button',{name:label,exact:true}).click()
      await heading(label).waitFor()
    }
    const reads=[]
    page.on('request',request=>{
      const method=new URL(request.url()).pathname.split('/').at(-1)
      if(adminReads.includes(method))reads.push(method)
    })

    await page.goto(base+'/admin/audit')
    await button('登录').waitFor()
    assert.deepEqual(reads,[])
    await page.getByLabel('邮箱').fill(adminCredentials.email)
    await page.getByLabel('密码').fill(adminCredentials.password)
    await button('登录').click()
    await heading('审计记录').waitFor()
    assert.equal(new URL(page.url()).pathname,'/admin/audit')
    await openDrawer()
    assert.equal(await rail.count(),1)
    await rail.getByRole('button',{name:'主页',exact:true}).click()
    await page.locator('.home-greeting h1').waitFor()

    const splitter=page.getByRole('separator',{name:'调整侧栏宽度'})
    const sidebar=page.locator('#workspace-sidebar')
    const conversations=sidebar.locator('.conversation-navigation')
    const scrollbar=sidebar.locator('.conversation-scrollbar')
    const scrollThumb=scrollbar.locator('.conversation-scrollbar-thumb')
    const waitForScrollbar=visible=>page.waitForFunction(visible=>{
      const track=document.querySelector('#workspace-sidebar .conversation-scrollbar')
      if(!track || track.hidden) return false
      const opacity=Number(getComputedStyle(track).opacity)
      return visible ? opacity>=0.99 : opacity<=0.01
    },visible)
    const width=async()=>Math.round((await sidebar.boundingBox()).width)
    await openDrawer()
    assert.equal(await width(),224)
    const scrollLayout=await sidebar.evaluate(async panel=>{
      const frame=()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))
      const shortcuts=panel.querySelector('.nav-shortcuts')
      const [first,second]=[...shortcuts.children].map(row=>row.getBoundingClientRect())
      const list=panel.querySelector('.conversation-navigation')
      const body=list.querySelector('.conversation-scroll-content')
      const track=panel.querySelector('.conversation-scrollbar')
      const thumb=track.firstElementChild
      const row=body.querySelector('.ungrouped-conversations')
      const initial=row.getBoundingClientRect()
      const before=list.clientWidth
      const initiallyHidden=track.hidden
      const spacer=document.createElement('div')
      spacer.style.height='2000px'
      body.appendChild(spacer)
      await frame()
      const overflowing=list.scrollHeight>list.clientHeight
      const expanded=row.getBoundingClientRect()
      const {left,right,width}=track.getBoundingClientRect()
      const result={
        gap:second.top-first.bottom,before,after:list.clientWidth,overflowing,initiallyHidden,
        aligned:initial.left===first.left && initial.width===first.width,
        rowStable:initial.left===expanded.left && initial.width===expanded.width,
        trackClear:left>=expanded.right && right<=panel.getBoundingClientRect().right && width===8,
        thumbRadius:getComputedStyle(thumb).borderTopLeftRadius,
        firstShortcutUnmoved:shortcuts.firstElementChild.getBoundingClientRect().top===first.top,
      }
      return result
    })
    assert.equal(scrollLayout.gap,2)
    assert.equal(scrollLayout.before,scrollLayout.after)
    assert.equal(scrollLayout.thumbRadius,'8px')
    assert(scrollLayout.initiallyHidden && scrollLayout.overflowing)
    assert(scrollLayout.firstShortcutUnmoved && scrollLayout.aligned && scrollLayout.rowStable)
    assert(scrollLayout.trackClear)
    if(!mobile) {
      const list=await conversations.boundingBox()
      await page.mouse.move(list.x+list.width/2,list.y+40)
    }
    await waitForScrollbar(false)
    const thumbStart=await scrollThumb.boundingBox()
    await conversations.evaluate(list=>{list.scrollTop=200})
    await waitForScrollbar(true)
    assert((await scrollThumb.boundingBox()).y>thumbStart.y)
    await waitForScrollbar(false)
    if(!mobile) {
      assert(await conversations.evaluate(list=>list.matches(':hover')),'列表内停留时滚动条仍应自动隐藏')
      const thumb=await scrollThumb.boundingBox()
      const x=thumb.x+thumb.width/2
      const y=thumb.y+thumb.height/2
      await page.mouse.move(x,y)
      await waitForScrollbar(true)
      await page.mouse.down()
      await page.mouse.move(x-16,y+30,{steps:5})
      await page.mouse.up()
      assert(await conversations.evaluate(list=>list.scrollTop>200))
      await waitForScrollbar(false)
    }
    await sidebar.locator('.conversation-scroll-content').evaluate(body=>body.lastElementChild.remove())
    await scrollbar.waitFor({state:'hidden'})

    const bounds=await splitter.boundingBox()
    const startX=Math.round(bounds.x+bounds.width/2)
    const startY=160
    const offset=64
    if(mobile && name.startsWith('chromium')){
      const touch=await context.newCDPSession(page)
      const point=x=>[{x,y:startY}]
      await touch.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:point(startX)})
      await touch.send('Input.dispatchTouchEvent',{type:'touchMove',touchPoints:point(startX+offset)})
      await touch.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]})
      await touch.detach()
    }else{
      await page.mouse.move(startX,startY)
      await page.mouse.down()
      await page.mouse.move(startX+offset,startY,{steps:4})
      await page.mouse.up()
    }
    await page.waitForFunction(value=>document.getElementById('workspace-sidebar').getBoundingClientRect().width===value,288)
    await splitter.press('ArrowRight')
    assert.equal(await width(),300)
    assert.equal(await splitter.getAttribute('aria-valuenow'),'300')

    assert.equal(await rail.getByRole('button',{name:'资料库',exact:true}).count(),0)
    for(const label of ['资料空间','自动化','主页']){
      await rail.getByRole('button',{name:label,exact:true}).click()
      await openDrawer()
      assert.equal(await width(),300)
    }
    if(mobile) await button('关闭导航').click()
    else {
      const openNavigation=button('展开导航')
      const pinSidebar=button('固定侧栏')
      const main=page.locator('main.main')
      const homeRail=rail.getByRole('button',{name:'主页',exact:true})
      await button('收起侧栏').click()
      await splitter.waitFor({state:'hidden'})
      await sidebar.waitFor({state:'hidden'})
      assert.equal(await openNavigation.isVisible(),false)
      const collapsedBounds=await main.boundingBox()
      await homeRail.hover()
      await page.waitForFunction(()=>{
        const opacity=Number(getComputedStyle(document.getElementById('workspace-sidebar')).opacity)
        return opacity>0 && opacity<1
      })
      await pinSidebar.waitFor()
      assert.deepEqual(await main.boundingBox(),collapsedBounds)
      assert.equal(await width(),300)
      await page.waitForFunction(()=>getComputedStyle(document.getElementById('workspace-sidebar')).opacity==='1')
      await page.screenshot({path:join(results,name+'-sidebar-preview.png')})

      const hoverArea=async (label,title=label)=>{
        await rail.getByRole('button',{name:label,exact:true}).hover()
        await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))))
        assert.equal(await sidebar.locator('.sidebar-heading strong').textContent(),title)
        assert.equal(await sidebar.evaluate(node=>getComputedStyle(node).opacity),'1')
        assert.deepEqual(await main.boundingBox(),collapsedBounds)
      }
      for(const label of ['资料空间','自动化']) {
        await hoverArea(label)
        assert.equal(await homeRail.getAttribute('aria-current'),'page')
        assert(await page.locator('.home-greeting h1').isVisible())
      }
      const railBounds=await rail.boundingBox()
      await page.mouse.move(railBounds.x+railBounds.width/2,railBounds.y+railBounds.height/2)
      await page.waitForTimeout(220)
      assert(await pinSidebar.isVisible())
      for(const [label,title,headingLabel] of [
        ['资料空间','资料空间','全部'],
        ['自动化','自动化','安排任务'],
        ['主页','Clara'],
      ]) {
        await hoverArea(label,title)
        const target=rail.getByRole('button',{name:label,exact:true})
        await target.click()
        if(headingLabel) await main.getByRole('heading',{name:headingLabel,exact:true}).waitFor()
        else await page.locator('.home-greeting h1').waitFor()
        assert.equal(await target.getAttribute('aria-current'),'page')
        assert.equal(await target.getAttribute('aria-expanded'),'true')
        assert.equal(await sidebar.evaluate(node=>getComputedStyle(node).opacity),'1')
      }
      await page.mouse.move(viewport.width-50,viewport.height/2)
      await sidebar.waitFor({state:'hidden'})
      assert.deepEqual(await main.boundingBox(),collapsedBounds)

      await homeRail.hover()
      await pinSidebar.waitFor()
      const recent=sidebar.getByRole('region',{name:'最近会话'})
      await recent.locator('.sidebar-section-heading').hover()
      await recent.getByRole('button',{name:'整理侧边栏',exact:true}).click()
      await page.getByRole('menu',{name:'侧栏选项',exact:true}).getByRole('menuitem',{name:'整理侧边栏',exact:true}).hover()
      await page.getByRole('menu',{name:'整理侧边栏',exact:true}).getByRole('menuitemradio',{name:'分项目显示',exact:true}).hover()
      assert(await pinSidebar.isVisible())
      await page.keyboard.press('Escape')
      await page.keyboard.press('Escape')
      await sidebar.waitFor({state:'hidden'})
      assert(await homeRail.evaluate(node=>document.activeElement===node))

      await page.emulateMedia({reducedMotion:'reduce'})
      await page.waitForFunction(()=>document.documentElement.dataset.reducedMotion==='true')
      await homeRail.hover()
      await pinSidebar.waitFor()
      assert.equal(await sidebar.evaluate(node=>getComputedStyle(node).transitionDuration),'0s')
      const composer=page.getByRole('textbox',{name:'交给 Clara',exact:true})
      await composer.click()
      await sidebar.waitFor({state:'hidden'})
      assert(await composer.evaluate(node=>document.activeElement===node))
      await page.emulateMedia({reducedMotion:'no-preference'})

      await homeRail.hover()
      await pinSidebar.waitFor()
      await page.waitForFunction(()=>getComputedStyle(document.getElementById('workspace-sidebar')).opacity==='1')
      await hoverArea('资料空间')
      await sidebar.getByRole('button',{name:'创建',exact:true}).click()
      await page.getByRole('menuitem',{name:'文件夹',exact:true}).click()
      const createFolder=page.getByRole('dialog',{name:'新建文件夹',exact:true})
      await createFolder.waitFor()
      await createFolder.getByRole('button',{name:'取消',exact:true}).click()
      assert.equal(await main.locator('.topbar').evaluate(node=>node.getBoundingClientRect().height),52)
      assert.equal(await rail.getByRole('button',{name:'资料空间',exact:true}).getAttribute('aria-current'),'page')
      await sidebar.waitFor({state:'hidden'})

      await homeRail.hover()
      await pinSidebar.click()
      await splitter.waitFor()
      assert.equal(await width(),300)
      assert(await page.locator('.home-greeting h1').isVisible())
      await composer.fill('打开侧栏时保留的草稿')
      await button('收起侧栏').click()
      await homeRail.press('Enter')
      await pinSidebar.press('Enter')
      assert.equal(await width(),300)
      assert.equal(await composer.inputValue(),'打开侧栏时保留的草稿')
      await page.setViewportSize({width:320,height:viewport.height})
      await openNavigation.click()
      assert.equal(await width(),240)
      await page.setViewportSize(viewport)
      await page.waitForFunction(()=>!document.querySelector('main').inert)
      assert.equal(await width(),300)
    }
    await page.reload()
    await page.locator('.home-greeting h1').waitFor()
    await openDrawer()
    assert.equal(await width(),300)
    if(mobile) await button('关闭导航').click()

    await page.getByRole('textbox',{name:'交给 Clara'}).fill('后台返回验证')
    await button('发送消息').click()
    await page.getByText('Clara 演示回复：后台返回验证',{exact:true}).waitFor()
    const chatURL=page.url()
    const draft=page.getByRole('textbox',{name:'发送消息'})
    await draft.fill('未发送的草稿')

    if (!mobile) {
      await button('收起侧栏').click()
      await sidebar.waitFor({state:'hidden'})
    }
    await openDrawer()
    assert.equal(await rail.getByRole('button',{name:/^(设置|管理)$/}).count(),0)
    if (!mobile) {
      await profileButton.press('Enter')
      await profile.waitFor()
      await page.keyboard.press('Tab')
      assert(await profile.getByRole('button',{name:'设置',exact:true}).evaluate(node=>node===document.activeElement))
      await page.keyboard.press('Escape')
      await profile.waitFor({state:'hidden'})
      assert(await profileButton.evaluate(node=>node===document.activeElement))
    }
    await profileButton.click()
    await profile.waitFor()
    await page.screenshot({path:join(results,name+'-account-menu.png')})
    await profile.getByRole('button',{name:'设置',exact:true}).click()
    await profile.waitFor({state:'hidden'})
    await heading('常规').waitFor()
    assert.equal(page.url(),chatURL)
    if (mobile) await rail.waitFor({state:'hidden'})
    await openDrawer()
    await settingsSidebar.getByRole('navigation',{name:'个人',exact:true}).waitFor()
    await settingsSidebar.getByRole('navigation',{name:'集成',exact:true}).waitFor()
    assert.equal(await admin.count(),0)
    await settingsSidebar.getByRole('textbox',{name:'搜索设置'}).fill('外观')
    await settingsSidebar.getByRole('button',{name:'外观',exact:true}).waitFor()
    assert.equal(await settingsSidebar.getByRole('button',{name:'常规',exact:true}).count(),0)

    if (!mobile) {
      await button('收起侧栏').click()
      await sidebar.waitFor({state:'hidden'})
    }
    await profileButton.click()
    await profile.getByRole('button',{name:'管理',exact:true}).click()
    await profile.waitFor({state:'hidden'})
    await heading('审计记录').waitFor()
    assert.equal(new URL(page.url()).pathname,'/admin/audit')
    if (mobile) await rail.waitFor({state:'hidden'})
    await openDrawer()
    await adminSidebar.waitFor()
    assert.equal(await settingsSidebar.count(),0)
    const adminSearch = adminSidebar.getByRole('textbox',{name:'搜索管理'})
    assert.equal(await adminSearch.inputValue(),'')
    await adminSearch.fill('账号')
    assert.equal(await admin.getByRole('button',{name:'模型',exact:true}).count(),0)
    await clickSection('账号管理')
    await openDrawer()
    await adminSearch.clear()
    assert.equal(await width(),300)
    if(mobile) await button('关闭导航').click()
    await page.getByRole('row').filter({hasText:adminCredentials.email}).waitFor()
    await page.screenshot({path:join(results,name+'-admin-accounts.png')})
    await button('新建账号').click()
    const email=name+'-created@example.test'
    await page.getByLabel('账号邮箱').fill(email)
    await page.getByLabel('初始密码').fill('temporary-account-password')
    await button('保存').click()
    const account=page.getByRole('row').filter({hasText:email})
    await account.waitFor()
    await page.getByLabel('搜索账号').fill(email)
    await button('筛选').click()
    await account.waitFor()
    await account.getByRole('button',{name:'编辑',exact:true}).click()
    const displayName='显示名称 '+name
    await page.getByLabel('显示名称').fill(displayName)
    await page.getByLabel('管理员权限').check()
    await button('保存').click()
    await account.getByText('管理员',{exact:true}).waitFor()
    await account.getByText(displayName,{exact:true}).waitFor()
    await account.getByRole('button',{name:'登录链接',exact:true}).click()
    const grant=await page.getByRole('textbox',{name:'登录链接'}).inputValue()
    const delegated=await context.newPage()
    await delegated.goto(grant)
    await delegated.locator('.home-greeting h1').waitFor()
    assert.equal(new URL(delegated.url()).hash,'')
    await delegated.goto(base+'/admin/diagnostics')
    await delegated.getByRole('heading',{name:'部署诊断'}).waitFor()
    await delegated.goto(grant)
    await delegated.getByRole('alert').getByText('登录链接已使用、已过期或无效').waitFor()
    await delegated.close()
    await button('关闭').click()

    await clickSection('模型渠道')
    await button('新建模型渠道').click()
    const channelName=name+'-upstream'
    await page.getByLabel('渠道名称').fill(channelName)
    await page.getByLabel('上游 API 地址').fill(upstreamURL)
    await button('添加密钥').click()
    await page.getByLabel('密钥名称',{exact:true}).fill('Primary')
    await page.getByLabel('密钥值',{exact:true}).fill('fixture-primary')
    await button('完成编辑密钥 Primary').click()
    await button('添加密钥').click()
    await page.getByLabel('密钥名称',{exact:true}).fill('Secondary')
    await page.getByLabel('密钥值',{exact:true}).fill('fixture-secondary')
    await button('完成编辑密钥 Secondary').click()
    await page.getByText('自定义 Header 与参数',{exact:true}).click()
    await button('添加 Header').click()
    await page.getByLabel('Header名称',{exact:true}).fill('X-Fixture')
    await page.getByLabel('Header值',{exact:true}).fill('fixture-header')
    await button('完成编辑Header X-Fixture').click()
    await button('拉取模型').click()
    const modelPicker=page.getByRole('combobox',{name:'可用上游模型',exact:true})
    await page.getByPlaceholder('剩余 67 个',{exact:true}).waitFor()
    await modelPicker.scrollIntoViewIfNeeded()
    const layout=()=>page.getByRole('dialog').evaluate(dialog=>{
      const box=dialog.getBoundingClientRect()
      return [box.y,box.height,dialog.querySelector('.panel-scroll').scrollTop]
    })
    const beforePicker=await layout()
    await modelPicker.click()
    const popover=page.locator('.dropdown-float:popover-open')
    await popover.getByRole('option',{name:'fixture-model-00',exact:true}).waitFor()
    assert.equal(await popover.getByRole('option').count(),30)
    assert.deepEqual(await layout(),beforePicker)
    await popover.locator('.dropdown-items').evaluate(list=>{list.scrollTop=list.scrollHeight})
    await popover.getByRole('option',{name:'fixture-model-59',exact:true}).waitFor()
    assert.equal(await popover.getByRole('option').count(),60)
    await modelPicker.fill('native')
    const upstreamModel=popover.getByRole('option',{name:'native-test',exact:true})
    if(mobile)await upstreamModel.tap()
    else await upstreamModel.click()
    await page.getByPlaceholder('剩余 66 个',{exact:true}).waitFor()
    await page.screenshot({path:join(results,name+'-channel-editor.png')})
    await button('保存').click()
    const channelRow=page.getByRole('row').filter({hasText:channelName})
    await channelRow.waitFor()
    await channelRow.getByRole('button',{name:'编辑',exact:true}).click()
    const geometry=()=>page.getByRole('dialog').evaluate(dialog=>{
      const boxes=[dialog,...dialog.querySelectorAll('.credential-line,.config-section')]
      const scroll=dialog.querySelector('.panel-scroll').scrollTop
      return [scroll,...boxes.map(element=>{
        const {y,height}=element.getBoundingClientRect()
        return [y,height]
      })]
    })
    for(const [label,kind,expected] of [
      ['密钥 Secondary','密钥','fixture-secondary'],
      ['Header X-Fixture','Header','fixture-header'],
    ]){
      const show=button('显示'+label)
      await show.scrollIntoViewIfNeeded()
      const before=await geometry()
      await show.click()
      const revealed=page.getByRole('textbox',{name:'已保存的'+kind+'值',exact:true})
      await revealed.waitFor()
      assert.equal(await revealed.inputValue(),expected)
      assert.deepEqual(await geometry(),before,kind+' 回显时布局移动')
      await button('隐藏'+label).click()
      await revealed.waitFor({state:'hidden'})
      assert.deepEqual(await geometry(),before,kind+' 隐藏时布局移动')
    }
    await button('取消').click()

    await clickSection('模型')
    await button('新建模型').click()
    const alias=name+'-relay'
    await page.getByLabel('模型 API ID').fill(alias)
    await page.getByLabel('显示名称').fill('测试模型')
    await page.getByLabel('上下文窗口（token）').fill('8192')
    await page.getByRole('switch',{name:'启用推理强度'}).check()
    await button('添加档位').click()
    await page.getByLabel('推理档位',{exact:true}).selectOption('high')
    await page.getByLabel('high 档位显示名称',{exact:true}).fill('高档')
    await page.getByRole('switch',{name:'配置单价'}).check()
    await page.getByLabel('输入',{exact:true}).fill('0.12')
    await page.getByLabel('输出',{exact:true}).fill('0.4')
    assert.equal(await page.getByLabel('币种',{exact:true}).count(),0)
    const checkScrollGutter=()=>page.locator('.model-editor .panel-scroll').evaluate(scroll=>{
      const field=scroll.querySelector('.config-section')
      const fieldset=scroll.querySelector('fieldset')
      const previousHeight=scroll.style.height
      const previousFlex=scroll.style.flex
      scroll.style.flex='none'
      scroll.style.height='120px'
      const sections=[...fieldset.children]
      sections.slice(1).forEach(section=>{section.hidden=true;section.style.display='none'})
      const box=()=>{const {x,width}=field.getBoundingClientRect();return [x,width,scroll.clientWidth]}
      const spacer=document.createElement('div')
      scroll.appendChild(spacer)
      const shortHeight=field.getBoundingClientRect().height+30
      scroll.style.height=shortHeight+'px'
      const short=box()
      const fits=scroll.scrollHeight===scroll.clientHeight
      spacer.style.height='200px'
      const long=box()
      const overflows=scroll.scrollHeight>scroll.clientHeight
      spacer.remove()
      const restored=box()
      sections.slice(1).forEach(section=>{section.hidden=false;section.style.removeProperty('display')})
      scroll.style.height=previousHeight
      scroll.style.flex=previousFlex
      return {short,long,restored,fits,overflows}
    })
    const gutter=await checkScrollGutter()
    assert(gutter.fits && gutter.overflows)
    assert.deepEqual(gutter.short,gutter.long,'scrollbar changed horizontal form layout')
    assert.deepEqual(gutter.short,gutter.restored,'scrollbar removal changed horizontal form layout')
    await button('添加候选').click()
    const chooseCandidate=async (label,query,option,checkPaging=false)=>{
      await button(label).click()
      const search=popover.getByRole('combobox',{name:'搜索'+label})
      const aligned=()=>popover.locator('.dropdown-search').evaluate(wrapper=>{
        const [icon,input]=[wrapper.querySelector('svg'),wrapper.querySelector('input')].map(item=>item.getBoundingClientRect())
        return Math.abs((icon.y+icon.height/2)-(input.y+input.height/2))<1 && icon.right<input.x
      })
      await search.waitFor()
      assert(await aligned(),label+' search input is misaligned')
      if(checkPaging){
        await popover.getByRole('option').nth(29).waitFor({state:'attached'})
        assert.equal(await popover.getByRole('option').count(),30)
        const items=popover.locator('.dropdown-items')
        await items.evaluate(list=>{list.scrollTop=list.scrollHeight})
        await popover.getByRole('option').nth(30).waitFor({state:'attached'})
        assert(await aligned(),label+' is misaligned after loading the next page')
      }
      await search.fill(query)
      assert(await aligned(),label+' loading state is misaligned')
      const row=popover.getByRole('option',{name:option,exact:true})
      await row.waitFor()
      assert(await aligned(),label+' search result is misaligned')
      await row.click()
    }
    await chooseCandidate('渠道 1','pagination-end','pagination-end',true)
    await chooseCandidate('上游模型 1','paging-model-32','paging-model-32',true)
    await chooseCandidate('密钥 1','paging-key-32','paging-key-32',true)
    await chooseCandidate('渠道 1',channelName,channelName)
    await chooseCandidate('上游模型 1','native','native-test')
    await chooseCandidate('密钥 1','全部','全部启用密钥')
    await page.screenshot({path:join(results,name+'-model-editor.png')})
    await button('保存').click()
    const modelRow=page.getByRole('row').filter({hasText:alias})
    await modelRow.waitFor()
    await modelRow.getByRole('button',{name:'编辑',exact:true}).click()
    assert.equal(await page.getByLabel('high 档位显示名称',{exact:true}).inputValue(),'高档')
    await button('取消').click()
    await modelRow.getByRole('button',{name:'切换 测试模型 的当前上游'}).click()
    await popover.getByRole('option',{name:channelName+' · native-test · Secondary',exact:true}).click()
    await modelRow.getByText(channelName+' · Secondary',{exact:true}).waitFor()
    await page.screenshot({path:join(results,name+'-admin-models.png')})

    await clickSection('请求日志')
    await page.getByRole('heading',{name:'用量热力图',exact:false}).waitFor()
    const relay=await fetch(base+'/api/v1/responses',{
      method:'POST',headers:{'content-type':'application/json',authorization:'Bearer '+gatewayToken},
      body:JSON.stringify({model:alias,input:'browser test',reasoning:{effort:'high'}}),
    })
    assert.equal(relay.status,200,await relay.clone().text())
    const result=await relay.json()
    assert.equal(result.model,alias)
    assert.equal(result.reasoning.effort,'high')
    assert.equal(result.usedSecondary,true)
    const logRow=page.getByRole('row').filter({hasText:alias})
    await logRow.waitFor()
    await logRow.getByText(/ TPS$/).waitFor()
    if (!mobile) await page.setViewportSize({...viewport,width:820})
    const logLayout=await logRow.evaluate(row=>{
      const scroll=row.closest('.panel-table-scroll')
      const lastCell=row.lastElementChild
      scroll.scrollLeft=scroll.scrollWidth
      const layout={
        horizontalScroll:getComputedStyle(scroll).overflowX==='auto' && scroll.scrollLeft>0,
        unwrapped:[...row.cells].every(cell=>getComputedStyle(cell).whiteSpace==='nowrap'),
        lastColumnVisible:lastCell.getBoundingClientRect().right<=scroll.getBoundingClientRect().right+1,
        pageFits:document.documentElement.scrollWidth===window.innerWidth,
      }
      scroll.scrollLeft=0
      return layout
    })
    assert.deepEqual(logLayout,{horizontalScroll:true,unwrapped:true,lastColumnVisible:true,pageFits:true})
    if (!mobile) await page.setViewportSize(viewport)
    await logRow.getByRole('button',{name:adminCredentials.email}).click()
    await page.getByRole('dialog',{name:'账号信息'}).getByText(adminCredentials.email).first().waitFor()
    await button('关闭').click()
    await logRow.getByRole('button',{name:'详情'}).click()
    await page.getByText(/"input":"browser test"/).waitFor()
    await button('输出正文').click()
    await page.getByText(/"usedSecondary":true/).waitFor()
    await button('关闭').click()
    assert.equal(await page.getByRole('region',{name:'按日统计'}).getByRole('button').count(),365)
    const lastDay=page.getByRole('region',{name:'按日统计'}).getByRole('button').last()
    await lastDay.click()
    await page.locator('.heat-description').getByText(/请求 · .* token/).waitFor()
    await button('上一年').click()
    await button('下一年').waitFor()
    await button('下一年').click()
    await page.goBack()
    await heading('模型').waitFor()
    await page.goForward()
    await heading('请求日志').waitFor()
    await page.screenshot({path:join(results,name+'-admin-requests.png')})
    const localDate=(offset)=>{
      const date=new Date(Date.now()+offset)
      return new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,16)
    }
    await page.getByLabel('开始时间',{exact:true}).fill(localDate(-300000))
    await page.getByLabel('结束时间（不含）',{exact:true}).fill(localDate(300000))
    await page.getByLabel('模型 ID',{exact:true}).fill(alias)
    await button('筛选').click()
    for(const includeBodies of [false,true]){
      const pending=page.waitForEvent('download')
      await button('导出 JSONL').click()
      if(includeBodies)await page.getByRole('switch',{name:'包含请求和响应正文'}).check()
      await button('下载').click()
      const download=await pending
      assert.equal(download.suggestedFilename(),'request-logs.jsonl')
      const lines=(await readFile(await download.path(),'utf8')).trim().split('\n').map(JSON.parse)
      assert.equal(lines.length,1)
      assert.equal(lines[0].model,alias)
      assert.equal('input_body' in lines[0],includeBodies)
      if(includeBodies){
        assert.equal(JSON.parse(lines[0].input_body.content).input,'browser test')
        assert.equal(JSON.parse(lines[0].output_body.content).usedSecondary,true)
      }
      await page.getByRole('dialog',{name:'导出请求日志'}).waitFor({state:'hidden'})
    }
    await button('清除时间段').click()
    await button('确认清除').click()
    await page.getByRole('row').filter({hasText:alias}).waitFor({state:'hidden'})

    await clickSection('审计记录')
    const auditRow=page.getByRole('row').filter({hasText:'account.update'}).first()
    await auditRow.getByRole('button',{name:displayName}).click()
    await page.getByRole('dialog',{name:'账号信息'}).getByText(displayName,{exact:true}).waitFor()
    await button('关闭').click()
    await auditRow.getByRole('button',{name:'详情'}).click()
    await page.getByRole('heading',{name:'字段差异'}).waitFor()
    await button('关闭').click()
    await clickSection('部署诊断')
    await page.getByText('SQLite 账号数',{exact:true}).waitFor()
    await page.screenshot({path:join(results,name+'-admin-diagnostics.png')})
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),viewport.width)
    await openDrawer()
    await rail.getByRole('button',{name:'主页',exact:true}).click()
    assert.equal(page.url(),chatURL)
    assert.equal(await draft.inputValue(),'未发送的草稿')

    await page.goto(base+'/admin')
    await heading('部署诊断').waitFor()
    assert.equal(new URL(page.url()).pathname,'/admin/diagnostics')
    assert.equal((await page.request.get(base+'/admin/unknown')).status(),404)

    await clickSection('回复评价')
    await page.reload()
    await heading('回复评价').waitFor()
    assert.equal(new URL(page.url()).pathname,'/admin/feedback')
    const withdrawn = page.getByRole('row').filter({hasText:name+'@example.test'}).filter({hasText:'已撤回'})
    await withdrawn.getByRole('button',{name:'查看快照',exact:true}).click()
    const snapshot = page.getByRole('dialog',{name:'对话快照'})
    await snapshot.getByText('被评回复',{exact:true}).waitFor()
    await snapshot.getByText('已实施演示计划。',{exact:true}).waitFor()
    const shellSnapshot = snapshot.locator('summary').filter({hasText:'exec_command'}).first()
    await shellSnapshot.click()
    await snapshot.getByText(/sandbox log line/).last().waitFor()
    await page.screenshot({path:join(results,name+'-admin-feedback.png')})
    await snapshot.getByRole('button',{name:'关闭',exact:true}).click()
  } finally {
    await context.close()
  }
}

async function verifyAutomations(page, {mobile, shot}) {
  const button = label => page.getByRole('button',{name:label,exact:true}).or(page.getByRole('menuitem',{name:label,exact:true}))
  const heading = label => page.getByRole('heading',{name:label,exact:true})
  const confirmation = label => page.getByRole('dialog',{name:label,exact:true})
  const drawer = async () => {
    if(mobile)await button('展开导航').tap()
  }
  const navigate = async label => {
    await drawer()
    await page.getByRole('navigation',{name:'主导航'}).getByRole('button',{name:label,exact:true}).click()
  }
  const deletions=[]
  let putRequests=0
  let viewerReadRequests=0
  const recordRequest=request=>{
    const method=new URL(request.url()).pathname.split('/').at(-1)
    if(method==='DeleteAutomation')deletions.push(request.postDataJSON())
    if(method==='PutAutomation')putRequests++
    if(method==='MarkAutomationMessageRead')viewerReadRequests++
  }
  page.on('request',recordRequest)
  try {
    await navigate('自动化')
    await heading('安排任务').waitFor()
    await shot('schedule')
    const taskNav=page.getByRole('complementary',{name:'自动化导航'})
    const taskMain=page.getByRole('main')
    const mainButton=label=>taskMain.getByRole('button',{name:label,exact:true})
    const taskRow=title=>taskNav.getByRole('button',{name:title,exact:true})
    const presets=taskMain.locator('.schedule-presets button')
    const preset=title=>presets.filter({has:page.getByText(title,{exact:true})})
    const newTask=confirmation('新建任务')
    const draftField=label=>newTask.getByLabel(label,{exact:true})
    const taskPrompt=newTask.getByRole('textbox',{name:'任务内容',exact:true})
    const trigger=draftField('触发方式')
    const cronExpression=draftField('Cron 表达式（默认 UTC）')
    const inboxTitle='处理系统告警'
    const imapPresetTitle='整理新邮件'
    assert.deepEqual(await presets.locator('strong').allTextContents(),[
      '每日简报','检查待办','整理文件','每周回顾','进度检查','准备下周',inboxTitle,imapPresetTitle,
    ])
    assert.equal(await presets.locator('.preset-arrow').count(),8)
    for(const content of await presets.allTextContents()) {
      assert.doesNotMatch(content,/\p{Extended_Pictographic}/u)
    }

    await preset(imapPresetTitle).click()
    assert.equal(await draftField('名称').inputValue(),imapPresetTitle)
    assert.equal(await taskPrompt.inputValue(),'收到新邮件后，概述邮件内容，列出需要回复或跟进的事项。')
    assert.equal(await trigger.inputValue(),'imap')
    assert.equal(await cronExpression.count(),0)
    for(const label of ['IMAP 主机','账号','应用密码']) {
      const field=draftField(label)
      assert.equal(await field.inputValue(),'')
      assert(await field.evaluate(input=>input.required))
    }
    await newTask.getByText('高级',{exact:true}).click()
    assert.equal(await draftField('端口').inputValue(),'993')
    assert.equal(await draftField('邮箱文件夹').inputValue(),'INBOX')
    await newTask.getByRole('button',{name:'关闭',exact:true}).click()
    await newTask.waitFor({state:'hidden'})
    assert.equal(putRequests,0)

    const openTaskNav=async()=>{
      if(mobile && !await button('关闭导航').isVisible())await drawer()
    }
    const selectTask=async title=>{
      await openTaskNav()
      await taskRow(title).click()
      await heading(title).waitFor()
    }
    const openTaskMenu=async title=>{
      await openTaskNav()
      if(!mobile)await taskRow(title).hover()
      const menu='任务选项 '+title
      await taskNav.getByRole('button',{name:menu,exact:true}).click()
      const popup=page.getByRole('menu',{name:menu,exact:true})
      await popup.waitFor()
      return popup
    }
    const taskCommand=async (title,action)=>{
      const menu=await openTaskMenu(title)
      await menu.getByRole('menuitem',{name:action,exact:true}).click()
    }
    const assertNoManualRun=async title=>{
      assert.equal(await mainButton('立即运行').count(),0)
      const menu=await openTaskMenu(title)
      assert.equal(await menu.getByRole('menuitem',{name:'立即运行',exact:true}).count(),0)
      await page.keyboard.press('Escape')
      await menu.waitFor({state:'hidden'})
      if(mobile)await button('关闭导航').tap()
    }
    const runTask=async run=>{
      const queued=page.waitForResponse('**/clara.v1.CloudService/RunAutomationNow')
      await run()
      assert((await queued).ok())
      await page.getByRole('status').filter({hasText:'已加入 Clara 的执行队列'}).waitFor()
    }
    const cronTitle='浏览器测试任务'
    await preset('每日简报').click()
    assert.equal(await draftField('名称').inputValue(),'每日简报')
    assert.equal(await taskPrompt.inputValue(),'每天汇总我关注的事项和待跟进的工作。')
    assert.equal(await trigger.inputValue(),'cron')
    assert.equal(await cronExpression.inputValue(),'0 9 * * *')
    await draftField('名称').fill(cronTitle)
    await button('保存任务').click()
    await heading(cronTitle).waitFor()
    await openTaskNav()
    await taskNav.getByRole('button',{name:'已启用',exact:true}).waitFor()
    await taskCommand(cronTitle,'暂停')
    await button('启用').waitFor()
    await runTask(()=>mainButton('立即运行').click())
    await runTask(()=>taskCommand(cronTitle,'立即运行'))
    await openTaskNav()
    const pausedGroup=taskNav.getByRole('button',{name:'已暂停',exact:true})
    await pausedGroup.click()
    await taskRow(cronTitle).waitFor({state:'hidden'})
    await pausedGroup.click()
    await taskRow(cronTitle).waitFor()
    const taskFilter=taskNav.getByRole('button',{name:'筛选任务',exact:true})
    await taskFilter.click()
    const pausedFilter=page.getByRole('menu',{name:'筛选任务',exact:true})
      .getByRole('menuitemcheckbox',{name:'已暂停',exact:true})
    await pausedFilter.click()
    await taskRow(cronTitle).waitFor({state:'hidden'})
    await pausedFilter.click()
    await taskRow(cronTitle).waitFor()
    await taskFilter.click()
    const searchTask=taskNav.getByRole('button',{name:'搜索任务',exact:true})
    await searchTask.click()
    const taskSearch=taskNav.getByRole('textbox',{name:'搜索任务',exact:true})
    await taskSearch.focus()
    const searchFocus=await taskSearch.evaluate(input=>{
      const wrapper=input.closest('.sidebar-search')
      const probe=document.createElement('span')
      probe.hidden=true
      probe.style.color='var(--muted)'
      wrapper.append(probe)
      const muted=getComputedStyle(probe).color
      probe.remove()
      const outer=getComputedStyle(wrapper)
      const inner=getComputedStyle(input)
      return {
        outer:outer.outlineColor===muted && outer.outlineStyle==='solid' && parseFloat(outer.outlineWidth)>0,
        inner:inner.outlineStyle!=='none' || inner.boxShadow!=='none',
      }
    })
    assert.deepEqual(searchFocus,{outer:true,inner:false})
    await taskSearch.fill('没有同名的规则')
    await taskRow(cronTitle).waitFor({state:'hidden'})
    await taskSearch.fill('测试任务')
    await taskRow(cronTitle).waitFor()
    await taskSearch.clear()
    await taskCommand(cronTitle,'编辑')
    const editTask=confirmation('编辑任务')
    assert.equal(await editTask.getByLabel('名称',{exact:true}).inputValue(),cronTitle)
    await editTask.getByRole('button',{name:'关闭',exact:true}).click()
    await editTask.waitFor({state:'hidden'})
    const deleteTask=confirmation('删除自动化')
    await taskCommand(cronTitle,'删除')
    await deleteTask.getByRole('button',{name:'取消',exact:true}).click()
    await deleteTask.waitFor({state:'hidden'})
    assert.deepEqual(deletions,[])
    await heading(cronTitle).waitFor()
    await page.route('**/clara.v1.CloudService/DeleteAutomation', route=>route.fulfill({
      status:503, json:{code:'unavailable',message:'定时任务服务暂时不可用'},
    }),{times:1})
    await mainButton('删除任务').click()
    const removeTask=deleteTask.getByRole('button',{name:'删除任务',exact:true})
    await removeTask.evaluate(button=>{
      button.click()
      button.click()
    })
    const error=page.getByRole('alert').filter({hasText:'暂时无法连接服务，请检查网络后重试'})
    await error.waitFor()
    assert.equal(deletions.length,1)
    await error.getByRole('button',{name:'关闭错误',exact:true}).click()
    await page.route('**/clara.v1.CloudService/ListAutomations', route=>route.fulfill({
      status:503, json:{code:'unavailable',message:'暂时无法刷新定时任务'},
    }),{times:1})
    await removeTask.click()
    await deleteTask.waitFor({state:'hidden'})
    await heading('安排任务').waitFor()
    await error.getByRole('button',{name:'关闭错误',exact:true}).click()
    assert.equal(deletions.length,2)
    assert(deletions[0].id)
    assert.deepEqual(deletions[1],deletions[0])

    const putsBeforeInbox=putRequests
    await preset(inboxTitle).click()
    assert.equal(await draftField('名称').inputValue(),inboxTitle)
    assert.equal(await taskPrompt.inputValue(),'收到系统告警后，汇总异常现象和已知影响，列出需要跟进的事项。')
    assert.equal(await trigger.inputValue(),'inbox')
    assert.equal(await cronExpression.count(),0)
    assert.equal(await draftField('IMAP 主机').count(),0)
    await newTask.getByText('保存后会生成收件地址和令牌，外部系统可通过 HTTP 发送消息。',{exact:true}).waitFor()
    assert.equal(putRequests,putsBeforeInbox)
    await button('保存任务').click()
    await heading(inboxTitle).waitFor()
    await heading('收件箱').waitFor()
    await assertNoManualRun(inboxTitle)
    const addressField=page.getByLabel('收件地址',{exact:true})
    const tokenField=page.getByLabel('收件令牌',{exact:true})
    const maskedToken=async()=>{
      await tokenField.and(page.locator('input[value]:not([value=""])')).waitFor()
      assert.equal(await tokenField.getAttribute('type'),'password')
      assert(await tokenField.evaluate(input=>input.readOnly))
      return tokenField.inputValue()
    }
    const inboxAddress=await addressField.inputValue()
    const inboxToken=await maskedToken()
    const addressBounds=await addressField.boundingBox()
    const tokenBounds=await tokenField.boundingBox()
    assert(tokenBounds.y>=addressBounds.y+addressBounds.height)
    assert.match(inboxAddress,/\/automations\/[^/]+\/inbox$/)
    await button('复制令牌').click()
    await page.waitForFunction(token=>window.copiedMessage===token,inboxToken)
    assert.equal(await tokenField.getAttribute('type'),'password')
    await button('显示令牌').click()
    assert.equal(await tokenField.getAttribute('type'),'text')
    assert.equal(await tokenField.inputValue(),inboxToken)
    await button('隐藏令牌').click()
    assert.equal(await maskedToken(),inboxToken)
    await button('显示令牌').click()
    await navigate('主页')
    await page.locator('.home-greeting h1').waitFor()
    await navigate('自动化')
    await selectTask(inboxTitle)
    assert.equal(await maskedToken(),inboxToken)
    const apiUsage=page.getByText('API 用法',{exact:true})
    await apiUsage.click()
    await page.getByText(/Idempotency-Key/).first().waitFor()
    await apiUsage.click()
    const message = {from:'监控服务',subject:'检查支付队列',topic:'支付监控',body:'有一条待处理的外部消息。'}
    const postInbox = (key,token=inboxToken,payload=message) => fetch(new URL(inboxAddress,base),{
      method:'POST',
      headers:{authorization:'Bearer '+token,'content-type':'application/json','idempotency-key':key},
      body:JSON.stringify(payload),
    })
    const session=await page.evaluate(()=>sessionStorage.getItem('clara-session') ?? localStorage.getItem('clara-session'))
    const clara=await rpc('GetClara',{},session)
    assert(clara.ok)
    const {presentation:{id:claraID}}=await clara.json()
    const controlClara=async action=>{
      const response=await rpc('ControlClara',{id:claraID,action:'CLARA_ACTION_'+action},session)
      assert(response.ok)
      const {conversation}=await response.json()
      assert.equal(Boolean(conversation.paused),action==='PAUSE')
    }
    const reloadInbox=async()=>{
      await page.reload()
      await navigate('自动化')
      await selectTask(inboxTitle)
    }
    await controlClara('PAUSE')
    const firstReceipt=await postInbox('browser-message')
    assert.equal(firstReceipt.status,202)
    const inboxReceipt=await firstReceipt.json()
    assert(inboxReceipt.id)
    const duplicateReceipt=await postInbox('browser-message')
    assert.equal(duplicateReceipt.status,202)
    assert.deepEqual(await duplicateReceipt.json(),inboxReceipt)
    await button('刷新收件箱').click()
    const inboxMessage=subject=>page.getByRole('button',{name:subject,exact:true})
    const inboxRow=subject=>page.getByRole('region',{name:'收件箱',exact:true}).getByRole('listitem')
      .filter({has:inboxMessage(subject)})
    const incoming=inboxMessage(message.subject)
    const incomingRow=inboxRow(message.subject)
    await incoming.waitFor()
    assert.equal(await incoming.count(),1)
    assert.equal(await incoming.locator('svg').count(),0)
    if(!mobile) {
      const columns=page.locator('.automation-message-columns')
      await columns.getByText('标题',{exact:true}).waitFor()
      await columns.getByText('主题',{exact:true}).waitFor()
    }
    await incomingRow.getByText(message.topic,{exact:true}).waitFor()
    await incomingRow.getByText('未读',{exact:true}).waitFor()
    const receivedTime=incomingRow.locator('time')
    assert.equal(await receivedTime.innerText(),await receivedTime.evaluate(element=>{
      const date=new Date(element.dateTime)
      const pad=value=>String(value).padStart(2,'0')
      return `${date.getFullYear()}/${pad(date.getMonth()+1)}/${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
    }))
    assert.equal(await incoming.getAttribute('aria-expanded'),'false')
    await incomingRow.getByRole('button',{name:'展开消息 '+message.subject,exact:true}).click()
    assert.equal(await incoming.getAttribute('aria-expanded'),'true')
    const openedBody=incomingRow.getByText(message.body,{exact:true})
    await openedBody.waitFor()
    await incomingRow.getByText('未读',{exact:true}).waitFor()
    await openedBody.scrollIntoViewIfNeeded()
    await shot('automation-inbox')
    await button('显示令牌').click()
    await reloadInbox()
    assert.equal(await maskedToken(),inboxToken)
    await incomingRow.getByText('未读',{exact:true}).waitFor()
    assert.equal(await incoming.getAttribute('aria-expanded'),'false')
    assert.equal(viewerReadRequests,0)
    await controlClara('RESTART')
    await incomingRow.getByText('已读',{exact:true}).waitFor({timeout:15000})
    await reloadInbox()
    await incomingRow.getByText('已读',{exact:true}).waitFor()

    const addInboxMessage=async message=>{
      await button('添加消息').click()
      const add=confirmation('添加消息')
      await add.getByLabel('标题',{exact:true}).fill(message.subject)
      await add.getByLabel('主题',{exact:true}).fill(message.topic)
      await add.getByLabel('正文',{exact:true}).fill(message.body)
      const created=page.waitForResponse('**/clara.v1.CloudService/AddAutomationMessage')
      await add.getByRole('button',{name:'添加',exact:true}).click()
      assert((await created).ok())
      await add.waitFor({state:'hidden'})
      await inboxRow(message.subject).getByText(message.topic,{exact:true}).waitFor()
    }
    await addInboxMessage({subject:'手动添加的消息',topic:'回归测试',body:'这条消息来自收件箱界面。'})
    if(!mobile)await incoming.hover()
    await button('删除消息 '+message.subject).click()
    const deleteMessage=confirmation('删除消息')
    await deleteMessage.getByRole('button',{name:'删除消息',exact:true}).click()
    await deleteMessage.waitFor({state:'hidden'})
    await incoming.waitFor({state:'hidden'})
    const replay=await postInbox('browser-message')
    assert.equal(replay.status,202)
    assert.deepEqual(await replay.json(),inboxReceipt)
    const refreshedInbox=page.waitForResponse('**/clara.v1.CloudService/ListAutomationMessages')
    await button('刷新收件箱').click()
    assert((await refreshedInbox).ok())
    await inboxMessage('手动添加的消息').waitFor()
    assert.equal(await incoming.count(),0)

    await taskCommand(inboxTitle,'暂停')
    await button('启用').waitFor()
    assert(!await button('添加消息').isEnabled())
    const pausedReceipt=await postInbox('paused-message')
    assert.equal(pausedReceipt.status,409)
    assert.equal((await pausedReceipt.json()).error,'paused')
    await taskCommand(inboxTitle,'继续')
    await button('暂停').waitFor()
    assert(await button('添加消息').isEnabled())
    await button('显示令牌').click()
    await button('重置令牌').click()
    const resetToken=confirmation('重置收件令牌')
    await resetToken.getByRole('button',{name:'重置令牌',exact:true}).click()
    await resetToken.waitFor({state:'hidden'})
    const newToken=await maskedToken()
    assert.notEqual(newToken,inboxToken)
    const retired=await postInbox('old-token-after-reset')
    assert.equal(retired.status,401)
    const afterReset={...message,subject:'重置令牌后的收件'}
    const current=await postInbox('new-token-after-reset',newToken,afterReset)
    assert.equal(current.status,202)
    await button('刷新收件箱').click()
    await inboxMessage(afterReset.subject).waitFor()

    await openTaskNav()
    await taskNav.getByRole('button',{name:'新建任务',exact:true}).click()
    assert.equal(await draftField('名称').inputValue(),'')
    assert.equal(await taskPrompt.inputValue(),'')
    assert.equal(await trigger.inputValue(),'cron')
    await trigger.selectOption('imap')
    const imapTitle='浏览器邮件规则'
    await page.getByLabel('名称',{exact:true}).fill(imapTitle)
    await taskPrompt.fill('检查邮箱里的测试事件')
    await page.getByLabel('IMAP 主机',{exact:true}).fill('imap.example.invalid')
    await page.getByLabel('账号',{exact:true}).fill('browser@example.invalid')
    await page.getByLabel('应用密码',{exact:true}).fill('fixture-mail-app-password')
    await button('保存任务').click()
    await heading(imapTitle).waitFor()
    await heading('收件箱').waitFor()
    await assertNoManualRun(imapTitle)
    assert.equal(await tokenField.count(),0)
    await addInboxMessage({subject:'邮箱规则手工测试',topic:'IMAP 测试',body:'无需真实邮箱即可测试规则。'})
    await taskCommand(imapTitle,'暂停')
    await button('启用').waitFor()
    assert(!await button('添加消息').isEnabled())
  } finally {
    page.off('request',recordRequest)
  }
}

const binary = process.env.CLARA_TEST_BINARY || 'go'
const args = process.env.CLARA_TEST_BINARY ? ['server'] : ['run', '.', 'server']
const server = spawn(binary, args, {
  cwd: root,
  env: {...process.env, LISTEN:`127.0.0.1:${port}`, DATA_ROOT:dir, DATABASE_URL: '', WEB_ROOT:join(root,'web','dist'), ACCOUNT_REGISTRATION:'true', MODEL_DEMO:'true',TELEGRAM_API_BASE:upstreamURL,BILLING_CURRENCY:'',TRASH_RETENTION:'168h',SECRETS_CONFIG_KEY:Buffer.alloc(32).toString('base64')},
  stdio: ['ignore','ignore','inherit'],
  detached: true,
})
try {
  let ready = false
  for (let i = 0; i < 80; i++) {
    try { ready = (await fetch(base)).ok } catch {}
    if (ready) break
    await new Promise(resolve => setTimeout(resolve, 250))
  }
  assert(ready, 'Clara Cloud did not start')
  const registration = await rpc('Register',adminCredentials)
  assert(registration.ok,await registration.clone().text())
  const admin = await registration.json()
  assert.equal(admin.account.admin,true)
  const rotation = await rpc('RotateAPIKey',{},admin.token)
  assert(rotation.ok,await rotation.clone().text())
  const {token:gatewayToken} = await rotation.json()
  assert(gatewayToken)
  for(let i=0;i<33;i++){
    const channel={name:'paging-channel-'+i,endpoint:upstreamURL,enabled:true,protocols:['responses'],models:['native-test']}
    const created=await rpc('PutModelChannel',{channel},admin.token)
    assert(created.ok,await created.text())
  }
  const numbered=(prefix,i)=>prefix+'-'+String(i).padStart(2,'0')
  const created=await rpc('PutModelChannel',{channel:{
    name:'pagination-end',endpoint:upstreamURL,enabled:true,protocols:['responses'],
    models:Array.from({length:33},(_,i)=>numbered('paging-model',i)),
    keys:Array.from({length:33},(_,i)=>({name:numbered('paging-key',i),enabled:true,secret:'fixture-paging-key'})),
  }},admin.token)
  assert(created.ok,await created.text())
  await mkdir(results, {recursive:true})
  const conversationSyncOnly = process.env.CLARA_TEST_CONVERSATION_SYNC_ONLY
  const swaggerOnly = process.env.CLARA_TEST_SWAGGER_ONLY
  const focusedRun = Object.entries(process.env).some(([key,value]) => value && /^CLARA_TEST_.*_ONLY$/.test(key))
  if (conversationSyncOnly || !focusedRun) {
    await verifyConversationSync({base,rpc})
    console.log('chromium-desktop + firefox-mobile: conversation sync passed')
  }
  for (const [engine, runtime, executablePath] of [
    ['chromium', chromium, process.env.CHROMIUM_EXECUTABLE],
    ['firefox', firefox, process.env.FIREFOX_EXECUTABLE],
  ]) {
    if (conversationSyncOnly) break
    const browser = await runtime.launch({executablePath})
    try {
      if (swaggerOnly || !focusedRun) {
        await verifySwagger(browser, {base, account: admin.account, token: admin.token})
        console.log(engine + ': Swagger docs passed')
      }
      if (swaggerOnly) continue
      for (const [size, viewport] of [
        ['desktop', {width:1440,height:900}],
        ['mobile', {width:390,height:844}],
      ]) {
        const name = engine + '-' + size
        const mobile = size === 'mobile'
        const knowledgeSpacesOnly = process.env.CLARA_TEST_KNOWLEDGE_SPACES_ONLY
        if (knowledgeSpacesOnly || !focusedRun) {
          await verifyKnowledgeSpaces(browser,{base,name,mobile,viewport,results,rpc})
          console.log(name + ': knowledge spaces passed')
        }
        if (knowledgeSpacesOnly) continue
        if(process.env.CLARA_TEST_AUTOMATIONS_ONLY) {
          const context=await browser.newContext({viewport,hasTouch:mobile,colorScheme:'dark',timezoneId:'Asia/Shanghai'})
          try {
            const response=await rpc('Register',{email:'automations-'+name+'@example.test',password:'automations-test-password'})
            assert(response.ok,await response.clone().text())
            const {token}=await response.json()
            await context.addInitScript(token=>{
              if(!localStorage.getItem('clara-session'))localStorage.setItem('clara-session',token)
            },token)
            await context.addInitScript(captureClipboard)
            const page=await context.newPage()
            page.setDefaultTimeout(8000)
            await page.goto(base)
            await page.locator('.home-greeting h1').waitFor()
            const shot=label=>page.screenshot({path:join(results,name+'-'+label+'.png')})
            await verifyAutomations(page,{mobile,shot})
            console.log(name+': Clara automations passed')
          } finally {
            await context.close()
          }
          continue
        }
        if (process.env.CLARA_TEST_REACTIONS_ONLY || !process.env.CLARA_TEST_TURN_REPLIES_ONLY && !process.env.CLARA_TEST_LIBRARY_ONLY && !process.env.CLARA_TEST_FACE_ONLY && !process.env.CLARA_TEST_SESSION_ONLY && !process.env.CLARA_TEST_CONTEXT_ONLY && !process.env.CLARA_TEST_TURN_NAVIGATION_ONLY) {
          await verifyClaraReactions(browser, {base, name, mobile, viewport, results, rpc})
          console.log(name+': Clara reactions passed')
        }
        if (process.env.CLARA_TEST_REACTIONS_ONLY) continue
        if (process.env.CLARA_TEST_TURN_REPLIES_ONLY || !process.env.CLARA_TEST_LIBRARY_ONLY && !process.env.CLARA_TEST_FACE_ONLY && !process.env.CLARA_TEST_SESSION_ONLY && !process.env.CLARA_TEST_CONTEXT_ONLY && !process.env.CLARA_TEST_TURN_NAVIGATION_ONLY) {
          await verifyTurnReplies(browser, {base, name, mobile, viewport, rpc})
          console.log(name+': turn replies passed')
        }
        if (process.env.CLARA_TEST_TURN_REPLIES_ONLY) continue
        if (process.env.CLARA_TEST_LIBRARY_ONLY || !process.env.CLARA_TEST_FACE_ONLY && !process.env.CLARA_TEST_SESSION_ONLY && !process.env.CLARA_TEST_CONTEXT_ONLY && !process.env.CLARA_TEST_TURN_NAVIGATION_ONLY) {
          await verifyLibrary(browser, {base, name, mobile, viewport, results, rpc})
          console.log(name+': library passed')
        }
        if (process.env.CLARA_TEST_LIBRARY_ONLY) continue
        if (!process.env.CLARA_TEST_SESSION_ONLY && !process.env.CLARA_TEST_CONTEXT_ONLY && !process.env.CLARA_TEST_TURN_NAVIGATION_ONLY) {
          await verifyFace(browser, {base, name, mobile, viewport, results, rpc})
          console.log(name+': Clara Face passed')
        }
        if (process.env.CLARA_TEST_FACE_ONLY) continue
        if (!process.env.CLARA_TEST_SESSION_ONLY && !process.env.CLARA_TEST_CONTEXT_ONLY) {
          await verifyAgentTurnNavigation(browser, {base, name, mobile, viewport, results, rpc})
          console.log(name+': agent turn navigation passed')
        }
        if (process.env.CLARA_TEST_TURN_NAVIGATION_ONLY) continue
        if (!process.env.CLARA_TEST_SESSION_ONLY) {
          await verifyContextOperations(browser, {base, name, mobile, viewport, results, rpc})
          console.log(name+': context operations passed')
        }
        if (process.env.CLARA_TEST_CONTEXT_ONLY) continue
        await verifySessionErrors(browser,base,viewport,mobile,admin,join(results,name+'-session-error.png'),rpc)
        console.log(name+': session errors passed')
        if (process.env.CLARA_TEST_SESSION_ONLY) continue
        const chatContext = await browser.newContext({viewport, hasTouch:mobile, colorScheme:'dark'})
        const page = await chatContext.newPage()
        page.setDefaultTimeout(8000)
        const nativeDialogs = []
        page.on('dialog', popup => {
          nativeDialogs.push(popup.message())
          void popup.dismiss()
        })
        const confirmationRequests = []
        const confirmationMethods = new Set(['ConfirmInterruptedTurn','RetryChannelDelivery','ControlClara','RotateAPIKey'])
        page.on('request', request => {
          const method = new URL(request.url()).pathname.split('/').at(-1)
          if (confirmationMethods.has(method)) confirmationRequests.push({method, payload:request.postDataJSON()})
        })
        const requestsFor = method => confirmationRequests.filter(request => request.method === method).map(request => request.payload)
        await page.addInitScript(captureClipboard)
        const button = label => page.getByRole('button',{name:label,exact:true}).or(page.getByRole('menuitem',{name:label,exact:true})).or(page.getByRole('menuitemradio',{name:label,exact:true}))
        const heading = label => page.getByRole('heading',{name:label,exact:true})
        const confirmation = label => page.getByRole('dialog',{name:label,exact:true})
        const shot = label => page.screenshot({path:join(results,name+'-'+label+'.png')})
        const nav = page.getByRole('navigation',{name:'主导航'})
        const profile = page.getByRole('group',{name:'账号菜单',exact:true})
        const drawer = async () => {
          if (mobile && !await button('关闭导航').isVisible()) await button('展开导航').tap()
        }
        const navigate = async label => {
          await drawer()
          await nav.getByRole('button',{name:label,exact:true}).click()
        }
        const openSettings = async () => {
          await drawer()
          await nav.getByRole('button',{name:'账号菜单',exact:true}).click()
          await profile.getByRole('button',{name:'设置',exact:true}).click()
        }
        const setting = async label => {
          await drawer()
          await page.getByRole('complementary',{name:'设置导航'}).getByRole('button',{name:label,exact:true}).click()
        }

        await page.goto(base)
        await button('没有账号？注册').click()
        await page.getByLabel('邮箱').fill(name+'@example.test')
        await page.getByLabel('密码').fill('browser-test-password')
        await button('注册').click()
        await page.locator('.home-greeting h1').waitFor()
        await shot('home')
        if (mobile) {
          await drawer()
          await nav.waitFor()
          await shot('drawer')
          await button('关闭导航').tap()
        }

        const modelTrigger=button('选择模型')
        const highestEffort=modelTrigger.locator('span[data-highest="true"]')
        const accentText='color-mix(in srgb,var(--accent) 60%,var(--foreground))'
        const hasColor=(locator,property,value)=>locator.evaluate((element,{property,value})=>{
          const probe=document.createElement('span')
          probe.hidden=true
          probe.style.setProperty(property,value)
          document.body.append(probe)
          const matches=getComputedStyle(element).getPropertyValue(property)===getComputedStyle(probe).getPropertyValue(property)
          probe.remove()
          return matches
        },{property,value})
        assert(await hasColor(modelTrigger,'background-color','transparent'))
        assert(await modelTrigger.evaluate(element=>parseFloat(getComputedStyle(element).borderTopLeftRadius)>=element.offsetHeight/2))
        if(!mobile){
          await modelTrigger.hover()
          assert(await hasColor(modelTrigger,'background-color','var(--control)'))
        }
        await modelTrigger.click()
        const effort = page.getByRole('group',{name:'推理强度'})
        const slider=effort.getByRole('slider',{name:'推理强度'})
        const effortTitle=effort.locator('.effort-title strong')
        const effortFill=effort.locator('.effort-fill')
        const bounds=await slider.boundingBox()
        const end={position:{x:Math.floor(bounds.width)-7,y:15}}
        if(mobile)await slider.tap(end)
        else await slider.click(end)
        assert.equal(await slider.getAttribute('aria-valuetext'),'高')
        assert(await hasColor(modelTrigger,'background-color','var(--control)'))
        assert(await hasColor(highestEffort,'color',accentText))
        assert(await hasColor(effortTitle,'color',accentText))
        assert(await hasColor(effortFill,'background-color','var(--accent)'))
        await button('恢复默认推理强度').click()
        await slider.press('ArrowRight')
        assert.equal(await slider.getAttribute('aria-valuetext'),'低')
        assert(await hasColor(modelTrigger.getByText('低',{exact:true}),'color','var(--muted)'))
        assert.equal(await highestEffort.count(),0)
        await shot('effort')
        await effort.getByRole('button',{name:/demo/}).click()
        await page.getByRole('group',{name:'模型目录'}).waitFor()
        const initialModels=page.getByRole('group',{name:'模型目录'})
        assert.deepEqual(await initialModels.getByRole('button').allTextContents(),['demo'])
        assert.equal(await initialModels.getByRole('button',{name:'demo',exact:true}).getAttribute('aria-pressed'),'true')
        await shot('models')
        await page.evaluate(()=>document.documentElement.style.setProperty('--interface-size','20px'))
        await page.setViewportSize({width:320,height:viewport.height})
        const modelLayout=await initialModels.evaluate(list=>{
          const bounds=list.getBoundingClientRect()
          return {left:bounds.left,right:bounds.right,font:getComputedStyle(list.querySelector('button')).fontSize}
        })
        assert.equal(modelLayout.font,'20px')
        assert(modelLayout.left>=0 && modelLayout.right<=320)
        await page.evaluate(()=>document.documentElement.style.setProperty('--interface-size','14px'))
        await page.setViewportSize(viewport)
        await initialModels.getByRole('button',{name:'demo',exact:true}).click()
        await button('选择模型').click()
        assert.equal(await slider.getAttribute('aria-valuetext'),'低')
        await page.keyboard.press('Escape')

        const catalogRoute='**/clara.v1.CloudService/ListModels'
        await page.route(catalogRoute,async route=>{
          const response=await route.fetch()
          const catalog=await response.json()
          catalog.models.push(
            {alias:'managed-effort',displayName:'测试推理档位',reasoningEfforts:['none','low','high','max'],reasoningLevels:[
              {level:'none',displayName:'关闭'},{level:'low',displayName:'低'},{level:'high',displayName:'中'},{level:'max',displayName:'高'},
            ]},
            {alias:'single-effort',displayName:'单档推理',reasoningEfforts:['low']},
            {alias:'no-effort',displayName:'无推理档位'},
          )
          await route.fulfill({response,json:catalog})
        })
        await button('选择模型').click()
        await effort.getByRole('button',{name:/切换模型/}).click()
        const modelList=page.getByRole('group',{name:'模型目录'})
        await modelList.getByRole('button',{name:/测试推理档位/}).click()
        await button('选择模型').click()
        assert.equal(await effort.locator('.effort-ticks i').count(),4)
        assert.equal(await slider.getAttribute('max'),'3')
        assert.equal(await slider.getAttribute('aria-valuetext'),'默认强度')
        assert.equal(await effort.locator('.effort-levels').count(),0)
        for(const [key,label] of [['Home','关闭'],['ArrowRight','低'],['ArrowRight','中'],['End','高']]){
          await slider.press(key)
          assert.equal(await slider.getAttribute('aria-valuetext'),label)
          assert.notEqual(await slider.getAttribute('aria-disabled'),'true')
        }
        const motion=await effort.evaluate(group=>{
          const rail=group.querySelector('.effort-fill')
          const star=group.querySelector('.effort-particles i')
          return [getComputedStyle(rail).backgroundPosition,getComputedStyle(star).transform]
        })
        await page.waitForFunction(([position,transform])=>{
          const rail=document.querySelector('.effort-fill')
          const star=document.querySelector('.effort-particles i')
          return getComputedStyle(rail).backgroundPosition!==position && getComputedStyle(star).transform!==transform
        },motion)
        await shot('effort-max')
        await page.emulateMedia({reducedMotion:'reduce'})
        const animation=async selector=>effort.locator(selector).first().evaluate(node=>getComputedStyle(node).animationName)
        assert.equal(await animation('.effort-fill'),'none')
        assert.equal(await animation('.effort-particles i'),'none')
        await page.emulateMedia({reducedMotion:'no-preference'})

        await page.reload()
        await modelTrigger.filter({hasText:'测试推理档位高'}).waitFor()
        assert(await hasColor(highestEffort,'color',accentText))
        const originalColor=await highestEffort.evaluate(element=>getComputedStyle(element).color)
        await modelTrigger.click()
        assert.equal(await slider.getAttribute('aria-valuetext'),'高')
        const originalGradient=await effortFill.evaluate(element=>getComputedStyle(element).backgroundImage)
        const originalAccent=await page.evaluate(()=>{
          const root=document.documentElement
          const previous=root.style.getPropertyValue('--accent')
          const current=getComputedStyle(root).getPropertyValue('--accent').trim()
          root.style.setProperty('--accent',current==='#7760ad'?'#1876ab':'#7760ad')
          return previous
        })
        assert(await hasColor(highestEffort,'color',accentText))
        assert(await hasColor(effortTitle,'color',accentText))
        assert.notEqual(await highestEffort.evaluate(element=>getComputedStyle(element).color),originalColor)
        assert.notEqual(await effortFill.evaluate(element=>getComputedStyle(element).backgroundImage),originalGradient)
        await page.evaluate(accent=>document.documentElement.style.setProperty('--accent',accent),originalAccent)
        await button('恢复默认推理强度').click()
        assert.equal(await slider.getAttribute('aria-valuetext'),'默认强度')
        assert.equal(await effort.locator('.effort-particles').count(),0)
        await highestEffort.waitFor({state:'detached'})

        await effort.getByRole('button',{name:/切换模型/}).click()
        await modelList.getByRole('button',{name:/单档推理/}).click()
        await button('选择模型').click()
        assert.equal(await effort.locator('.effort-ticks i').count(),1)
        assert.equal(await slider.getAttribute('max'),'0')
        await slider.press('Enter')
        assert.equal(await slider.getAttribute('aria-valuetext'),'低')
        await effort.getByRole('button',{name:/切换模型/}).click()
        await modelList.getByRole('button',{name:/无推理档位/}).click()
        await button('选择模型').click()
        await modelList.waitFor()
        assert.equal(await slider.count(),0)
        assert.deepEqual(await modelList.getByRole('button').allTextContents(),['demo','测试推理档位','单档推理','无推理档位'])
        assert.equal(await modelList.getByRole('button',{name:'无推理档位',exact:true}).getAttribute('aria-pressed'),'true')
        await modelList.getByRole('button',{name:'demo',exact:true}).click()
        await page.unroute(catalogRoute)
        await button('选择模型').click()
        await slider.press('ArrowRight')
        await page.keyboard.press('Escape')

        await navigate('资料空间')
        await heading('全部').waitFor()
        await drawer()
        await page.getByRole('complementary',{name:'资料空间导航'}).getByRole('button',{name:'创建',exact:true}).click()
        await page.getByRole('menuitem',{name:'文件夹',exact:true}).click()
        await page.getByLabel('文件夹名称').fill('工作文件')
        await page.getByRole('dialog').getByRole('button',{name:'创建'}).click()
        await button('工作文件').click()
        const upload = page.waitForEvent('filechooser')
        await button('上传文件').click()
        await (await upload).setFiles({name:'reference.txt',mimeType:'text/plain',buffer:Buffer.from('reference for Clara')})
        await button('reference.txt').waitFor()
        await shot('library')
        await button('网格视图').click()
        assert.equal(await button('网格视图').getAttribute('aria-pressed'),'true')
        await button('上一级').click()
        await page.getByRole('textbox',{name:'搜索资料库'}).fill('reference')
        await page.locator('.library-open').getByText('reference.txt').waitFor()

        await navigate('主页')
        await button('添加内容').click()
        await shot('add')
        await page.getByRole('option',{name:'从资料库添加',exact:true}).click()
        await page.getByRole('dialog').getByRole('textbox',{name:'搜索资料库'}).fill('reference')
        await page.getByRole('dialog').getByRole('button',{name:'reference.txt'}).click()
        await button('移除 reference.txt').waitFor()

        const sourcePrompt = '首答 SLOW_TEST TITLE_SHIMMER_TEST'
        const sourceTitle = '演示 · ' + sourcePrompt
        const topbarTitle = page.locator('.topbar-title')
        const composer = page.getByRole('textbox',{name:'交给 Clara'})
        await composer.fill(sourcePrompt)
        if (mobile) {
          await page.setViewportSize({...viewport,height:480})
          const area = await composer.boundingBox()
          assert(area && area.y + area.height <= 480,'composer should stay in the visible viewport')
          await page.setViewportSize(viewport)
        }
        await composer.press('Enter')
        await page.locator('.message.mine').getByText(sourcePrompt,{exact:true}).waitFor()
        await topbarTitle.getByText(sourcePrompt,{exact:true}).waitFor()
        const sourceReply = page.getByText(new RegExp('Clara 演示回复：' + sourcePrompt + '.*Attachment:', 's'))
        await sourceReply.waitFor()
        await drawer()
        const pendingTopbar = topbarTitle.and(page.locator('[data-title-pending="true"]'))
        const pendingSidebar = page.locator('.conversation-navigation').getByRole('button',{name:sourcePrompt,exact:true})
          .locator('[data-title-pending="true"]')
        await Promise.all([pendingTopbar.waitFor(), pendingSidebar.waitFor()])
        for (const pending of [pendingTopbar, pendingSidebar]) {
          assert.notEqual(await pending.evaluate(element => getComputedStyle(element).animationName), 'none')
        }
        assert(await pendingTopbar.evaluate(element => {
          const root = document.documentElement
          const previous = root.style.getPropertyValue('--accent')
          const gradient = getComputedStyle(element).backgroundImage
          const accent = getComputedStyle(root).getPropertyValue('--accent').trim()
          root.style.setProperty('--accent', accent === '#1876ab' ? '#7760ad' : '#1876ab')
          const changed = getComputedStyle(element).backgroundImage !== gradient
          if (previous) root.style.setProperty('--accent', previous)
          else root.style.removeProperty('--accent')
          return changed
        }), 'the title shimmer should use the theme accent')
        if (mobile) await button('关闭导航').tap()
        await page.reload()
        await sourceReply.waitFor()
        await topbarTitle.getByText(sourceTitle,{exact:true}).waitFor()
        await pendingTopbar.waitFor({state:'detached'})
        await drawer()
        const completedSidebar = page.locator('.conversation-navigation').getByRole('button',{name:sourceTitle,exact:true})
        await completedSidebar.waitFor()
        assert.equal(await completedSidebar.locator('[data-title-pending="true"]').count(),0)
        if (mobile) await button('关闭导航').tap()
        assert.match(await button('选择模型').innerText(),/低/)
        await page.getByRole('textbox',{name:'发送消息'}).fill('验证过程 TIMELINE_LIVE_TEST')
        await button('发送消息').click()
        const execution = page.getByRole('region',{name:'执行过程'}).last()
        const timer = execution.getByRole('button',{name:/^用时/})
        await execution.getByText('正在验证账号沙盒',{exact:true}).waitFor()
        assert.equal(await timer.getAttribute('aria-expanded'),'true')
        await execution.getByRole('button',{name:/用时 [1-9] 秒/}).waitFor()
        const executed = page.getByText('Clara 演示回复：验证过程 TIMELINE_LIVE_TEST',{exact:true})
        await executed.waitFor()
        assert.equal(await executed.count(),1)
        assert.equal(await timer.getAttribute('aria-expanded'),'false')
        await execution.locator('.tool-group').first().waitFor({state:'detached'})
        await timer.click()
        await execution.getByText('运行了命令',{exact:true}).click()
        const shell = execution.getByRole('button',{name:/已运行 printf sandbox/})
        assert(await shell.locator('span').evaluate(label => label.scrollWidth > label.clientWidth), 'long command summary should truncate')
        await shell.click()
        const shellOutput = execution.getByLabel('工具输出')
        await shellOutput.waitFor()
        assert.match(await shellOutput.innerText(), /sandbox\nx{800}\nsandbox log line/)
        await execution.locator('.tool-detail').evaluate(async detail => {
          const folds = [detail.closest('.timeline-fold'), detail.closest('.tool-group')]
          const transitions = folds.flatMap(fold => fold.getAnimations({subtree:true}))
            .filter(animation => animation.transitionProperty === 'grid-template-rows')
          await Promise.allSettled(transitions.map(animation => animation.finished))
        })
        const widths = await execution.locator('.tool-detail').evaluate(detail => {
          const timeline = detail.closest('.timeline')
          const process = detail.closest('.turn-process')
          const rows = detail.closest('.tool-rows')
          return {
            panelFits: detail.getBoundingClientRect().right <= process.getBoundingClientRect().right,
            textFits: [...detail.querySelectorAll('pre')].every(pre => pre.scrollWidth <= pre.clientWidth),
            verticalScroll: rows.scrollHeight > rows.clientHeight,
            timelineFits: timeline.scrollWidth <= timeline.clientWidth,
          }
        })
        assert.deepEqual(widths, {panelFits: true, textFits: true, verticalScroll: true, timelineFits: true})
        await shot('agent-execution')
        await timer.click()

        await button('聊天选项').click()
        await button('持续目标').click()
        await heading('持续目标').waitFor()
        await button('关闭').click()
        await button('聊天选项').click()
        await button('进入计划模式').click()
        await page.locator('.composer-plan-mode').waitFor()
        const chatInput = page.getByRole('textbox',{name:'发送消息'})
        await chatInput.fill('先讨论计划 PLAN_TEST ASK')
        await button('发送消息').click()
        const question = page.locator('.chat-input').getByText('健康检查要返回什么？', {exact: true})
        await question.waitFor()
        assert.equal(await chatInput.isVisible(), false)
        await page.locator('.chat-input').getByRole('button', {name: /服务详情/}).click()
        const planning = page.getByRole('region',{name:'计划过程'}).last()
        const approval = page.getByRole('region',{name:'实施此计划？'})
        await approval.waitFor()
        assert.equal(await planning.locator('.turn-time button').count(),0)
        assert.equal(await planning.locator('.tool-group[open]').count(),0)
        await planning.getByText('读取了文件',{exact:true}).click()
        assert.equal(await planning.locator('.tool-rows .tool-row').count(),2)
        await planning.locator('.tool-row').first().click()
        await planning.getByLabel('工具参数').waitFor()
        await planning.getByText('已询问 1 个问题',{exact:true}).click()
        await planning.getByText('服务详情',{exact:true}).waitFor()
        await button('查看完整计划').click()
        await page.getByRole('dialog',{name:'完整计划'}).getByRole('heading',{name:'添加健康检查',exact:true}).waitFor()
        await page.keyboard.press('Escape')
        await button('告诉我怎么改').click()
        assert(await chatInput.evaluate(input => input === document.activeElement))
        await chatInput.fill('请修订计划 PLAN_TEST')
        await button('发送消息').click()
        await approval.waitFor()
        await button('跳过').click()
        await approval.waitFor({state:'hidden'})
        await page.reload()
        await page.locator('.proposal-card').nth(1).waitFor()
        assert.equal(await approval.count(),0)
        await chatInput.fill('准备执行的计划 PLAN_TEST')
        await button('发送消息').click()
        await approval.waitFor()
        await page.waitForFunction(() => {
          const timeline = document.querySelector('.timeline')
          return timeline.scrollHeight - timeline.clientHeight - timeline.scrollTop < 30
        })
        await shot('agent-plan')
        const planFeedback = page.locator('.proposal-card').last().getByRole('button',{name:'评价回复',exact:true})
        await planFeedback.click()
        await button('回复优秀').click()
        await planFeedback.and(page.locator('[aria-pressed="true"]')).waitFor()
        await button('是，实施此计划').click()
        const implementation = page.locator('.ordinary-message.theirs').filter({hasText:'已实施演示计划。'})
        await implementation.waitFor()
        assert.equal(await page.locator('.proposal-card').count(),3)
        assert.equal(await page.locator('.composer-plan-mode').count(),0)
        await implementation.getByRole('button',{name:'复制消息',exact:true}).click()
        assert.equal(await page.evaluate(() => window.copiedMessage),'已实施演示计划。')
        const feedback = implementation.getByRole('button',{name:'评价回复',exact:true})
        const pressed = value => page.locator(`[aria-pressed="${value}"]`)
        const positive = button('回复优秀')
        const negative = button('回复不佳')
        await feedback.focus()
        await page.keyboard.press('Enter')
        await positive.waitFor()
        await page.keyboard.press('Escape')
        await positive.waitFor({state:'hidden'})
        assert(await feedback.evaluate(element=>element===document.activeElement))
        if (mobile) await feedback.tap()
        else await feedback.click()
        await shot('reply-feedback')
        await positive.click()
        await feedback.and(pressed(true)).waitFor()

        const feedbackPeer = await chatContext.newPage()
        feedbackPeer.setDefaultTimeout(8000)
        try {
          await feedbackPeer.goto(page.url())
          const peerFeedback = feedbackPeer.locator('.ordinary-message.theirs').filter({hasText:'已实施演示计划。'})
            .getByRole('button',{name:'评价回复',exact:true})
          await peerFeedback.click()
          const peerNegative = feedbackPeer.getByRole('button',{name:'回复不佳',exact:true})
          await feedbackPeer.getByRole('button',{name:'回复优秀',exact:true}).and(feedbackPeer.locator('[aria-pressed="true"]')).waitFor()
          await peerNegative.click()
          await peerNegative.waitFor({state:'hidden'})
          await page.bringToFront()
          await feedback.click()
          await negative.and(pressed(true)).waitFor()
          await page.reload()
          await feedback.click()
          await negative.and(pressed(true)).click()
          await feedback.and(pressed(false)).waitFor()
        } finally {
          await feedbackPeer.close()
        }

        const source = page.url()
        const earlier = page.locator('.ordinary-message.theirs').filter({has:executed})
        await earlier.getByRole('button',{name:'消息更多操作',exact:true}).focus()
        assert.equal(await earlier.locator('.message-footer').evaluate(footer => getComputedStyle(footer).opacity),'1')
        await page.keyboard.press('Enter')
        await button('分支到新聊天').click()
        await page.waitForURL(url => url.href !== source)
        await executed.waitFor()
        assert.equal(await page.getByText('已实施演示计划。',{exact:true}).count(),0)
        const origin = page.locator('.branch-origin')
        const sourceLink = origin.getByRole('link',{name:sourceTitle,exact:true})
        await sourceLink.waitFor()
        assert.match(await origin.innerText(),/接续自/)
        assert.equal(new URL(await sourceLink.getAttribute('href'),page.url()).href,source)
        assert(await earlier.evaluate(message => message.nextElementSibling?.matches('.branch-origin')))

        await page.reload()
        await sourceLink.waitFor()
        await chatInput.fill('在分支中继续聊天')
        const branchReplyRead = page.waitForResponse(response => response.ok() && response.url().endsWith('/MarkConversationRead'))
        await button('发送消息').click()
        const continued = page.locator('.message.mine').getByText('在分支中继续聊天',{exact:true})
        await continued.waitFor()
        assert(await continued.evaluate(text => {
          const date = text.closest('.message').previousElementSibling
          return date?.matches('time.time') && date.previousElementSibling?.matches('.branch-origin')
        }))
        assert.equal(await origin.count(),1)
        await page.locator('.timeline').getByText('Clara 演示回复：在分支中继续聊天',{exact:true}).waitFor()
        await branchReplyRead
        await sourceLink.scrollIntoViewIfNeeded()
        await shot('branch-origin')
        const sourceChat=new URLSearchParams(new URL(source).hash.slice(1)).get('chat')
        assert(sourceChat)
        const ordinaryTimeline='**/clara.v1.CloudService/GetTimeline'
        let interruptedTurn
        await page.route(ordinaryTimeline,async route=>{
          if (route.request().postDataJSON().id!==sourceChat) return route.fallback()
          const response=await route.fetch()
          const body=await response.json()
          interruptedTurn=body.messages.find(message=>message.text==='已实施演示计划。').turnId
          body.process.push({sequence:String(BigInt(body.cursor)+1n),turnId:interruptedTurn,
            kind:'channel.interrupted',text:'测试：渠道回复需要核对'})
          await route.fulfill({response,json:body})
        })
        await sourceLink.click()
        await page.waitForURL(source)
        await implementation.waitFor()
        assert.equal(await origin.count(),0)
        const resendReply=confirmation('重新发送渠道回复')
        const retryReply=button('重新发送渠道回复')
        await retryReply.click()
        await resendReply.getByRole('button',{name:'取消',exact:true}).click()
        await resendReply.waitFor({state:'hidden'})
        assert.deepEqual(requestsFor('RetryChannelDelivery'),[])
        await page.route('**/clara.v1.CloudService/RetryChannelDelivery', route=>route.fulfill({json:{}}),{times:1})
        await retryReply.click()
        await resendReply.getByRole('button',{name:'重新发送',exact:true}).click()
        await resendReply.waitFor({state:'hidden'})
        assert(interruptedTurn)
        assert.deepEqual(requestsFor('RetryChannelDelivery'),[{id:sourceChat,turnId:interruptedTurn}])
        await page.unroute(ordinaryTimeline)
        await page.locator('.timeline').evaluate(timeline => {timeline.scrollTop = 0})
        await button('返回最新消息').click()
        await button('返回最新消息').waitFor({state:'hidden'})
        await drawer()
        await page.locator('.recent-row').filter({has:page.getByRole('button',{name:'会话选项 '+sourceTitle,exact:true})}).hover()
        await button('会话选项 '+sourceTitle).click()
        await shot('recent-menu')
        await button('置顶').click()
        const pinnedChat=page.getByRole('region',{name:'置顶会话'}).getByRole('button',{name:'取消置顶 '+sourceTitle,exact:true})
        await pinnedChat.waitFor()
        assert.equal(await pinnedChat.getAttribute('aria-pressed'),'true')
        await page.locator('.recent-row').filter({has:page.getByRole('button',{name:'会话选项 '+sourceTitle,exact:true})}).hover()
        await button('会话选项 '+sourceTitle).click()
        await button('重命名').click()
        await page.getByRole('dialog').getByRole('textbox').fill('已验证的聊天')
        await page.getByRole('dialog').getByRole('button',{name:'保存'}).click()
        await button('会话选项 已验证的聊天').waitFor()
        await page.locator('.recent-row').filter({has:page.getByRole('button',{name:'会话选项 已验证的聊天',exact:true})}).hover()
        await button('会话选项 已验证的聊天').click()
        await button('归档').click()
        await page.locator('.home-greeting h1').waitFor()
        const residentGoalReads=[]
        const recordGoalRead=request=>{
          if(new URL(request.url()).pathname.endsWith('/GetGoal')) residentGoalReads.push(request.postDataJSON()?.id)
        }
        page.on('request',recordGoalRead)
        if (mobile) await drawer()
        await button('Clara').click()
        await heading('Clara').waitFor()
        await button('聊天选项').click()
        assert.equal(await button('进入计划模式').count(),0)
        assert.equal(await button('退出计划模式').count(),0)
        assert.equal(await button('持续目标').count(),0)
        assert.equal(await page.locator('.clara-chat .chat-badge').filter({hasText:/计划模式|持续目标/}).count(),0)
        await button('聊天选项').click()
        assert.equal((await button('选择模型').innerText()).trim(),'demo')
        await button('选择模型').click()
        await effort.getByRole('button',{name:/切换模型/}).click()
        await modelList.getByRole('button',{name:'demo',exact:true}).click()
        await modelList.waitFor({state:'hidden'})
        await button('选择模型').click()
        await slider.press('Home')
        await effort.locator('input[aria-disabled="false"]').waitFor()
        await slider.press('ArrowRight')
        await button('选择模型').filter({hasText:'demo中'}).waitFor()
        const residentToken=await page.evaluate(()=>localStorage.getItem('clara-session'))
        const resident=await (await rpc('GetClara',{},residentToken)).json()
        const legacyDetails=await rpc('UpdateConversation',{id:resident.presentation.id,hideDetails:false},residentToken)
        assert(legacyDetails.ok,await legacyDetails.text())
        await page.reload()
        await button('选择模型').filter({hasText:'demo中'}).waitFor()
        assert.equal(await button('显示会话过程').count(),0)
        assert.equal(await button('隐藏会话过程').count(),0)
        const claraRequest=page.waitForRequest('**/clara.v1.CloudService/SendClaraMessage')
        const typing=page.locator('.clara-chat .clara-typing')
        const sentMessage=page.locator('.clara-chat .message.mine').filter({hasText:'常驻 Clara 验证 SLOW_TEST'})
        const receipt=sentMessage.locator('.message-receipt')
        await page.getByRole('textbox',{name:'发送消息'}).fill('常驻 Clara 验证 SLOW_TEST')
        await button('发送消息').click()
        assert.deepEqual((await claraRequest).postDataJSON().modelSelection,{alias:'demo',effort:'medium'})
        await page.locator('.clara-status').getByText('正在思考',{exact:true}).waitFor()
        await typing.waitFor()
        await receipt.getByText('已读',{exact:true}).waitFor()
        const dots=typing.locator('span')
        assert.equal(await dots.count(),3)
        assert.equal(new Set(await dots.evaluateAll(nodes=>nodes.map(node=>getComputedStyle(node).animationDelay))).size,3)
        await page.emulateMedia({reducedMotion:'reduce'})
        await page.waitForFunction(()=>document.documentElement.dataset.reducedMotion==='true')
        assert.deepEqual(await dots.evaluateAll(nodes=>nodes.map(node=>getComputedStyle(node).animationName)),['none','none','none'])
        await page.emulateMedia({reducedMotion:'no-preference'})
        await page.waitForFunction(()=>document.documentElement.dataset.reducedMotion==='false')
        await shot('clara-thinking')
        await page.getByText('Clara 演示回复：常驻 Clara 验证 SLOW_TEST',{exact:true}).waitFor()
        await receipt.waitFor({state:'hidden'})
        await typing.waitFor({state:'hidden'})
        await page.waitForFunction(()=>document.querySelector('.clara-status')?.textContent==='')
        assert.equal(await page.locator('.clara-chat .process, .clara-chat .process-toggle, .clara-chat .process-line').count(),0)
        const residentHistory=await (await rpc('GetClaraTimeline',{id:resident.presentation.id},residentToken)).json()
        assert(residentHistory.process.some(event=>event.kind==='tool' && event.text==='message_send'))
        assert(!residentGoalReads.includes(resident.presentation.id))
        page.off('request',recordGoalRead)
        const interruptedMessage=residentHistory.messages.find(message=>message.text==='Clara 演示回复：常驻 Clara 验证 SLOW_TEST')
        assert(interruptedMessage)
        await page.route('**/clara.v1.CloudService/GetClaraTimeline',async route=>{
          const response=await route.fetch()
          const body=await response.json()
          body.turns[0].error='测试：操作结果需要核对'
          body.turns[0].requiresConfirmation=true
          const message=body.messages.find(message=>message.id===interruptedMessage.id)
          Object.assign(message,{channelId:'telegram',channelLabel:'测试渠道',deliveryState:'interrupted'})
          await route.fulfill({response,json:body})
        })
        await page.reload()
        await page.getByText('测试：操作结果需要核对',{exact:true}).waitFor()
        assert.equal(await page.locator('.clara-chat .process, .clara-chat .process-toggle, .clara-chat .process-line').count(),0)
        const reviewed=confirmation('核对上一次操作')
        await button('已核对，允许继续').click()
        await reviewed.getByRole('button',{name:'取消',exact:true}).click()
        await reviewed.waitFor({state:'hidden'})
        assert.deepEqual(requestsFor('ConfirmInterruptedTurn'),[])
        await page.route('**/clara.v1.CloudService/ConfirmInterruptedTurn', route=>route.fulfill({json:{}}),{times:1})
        await button('已核对，允许继续').click()
        await reviewed.getByRole('button',{name:'允许继续',exact:true}).click()
        await reviewed.waitFor({state:'hidden'})
        assert.deepEqual(requestsFor('ConfirmInterruptedTurn'),[{id:resident.presentation.id,turnId:residentHistory.turns[0].id}])

        const resend=confirmation('重新发送渠道消息')
        const retryCount=requestsFor('RetryChannelDelivery').length
        await button('重新发送').click()
        await resend.getByRole('button',{name:'取消',exact:true}).click()
        await resend.waitFor({state:'hidden'})
        assert.equal(requestsFor('RetryChannelDelivery').length,retryCount)
        await page.route('**/clara.v1.CloudService/RetryChannelDelivery', route=>route.fulfill({json:{}}),{times:1})
        await button('重新发送').click()
        await resend.getByRole('button',{name:'重新发送',exact:true}).click()
        await resend.waitFor({state:'hidden'})
        assert.deepEqual(requestsFor('RetryChannelDelivery').slice(retryCount),[{id:resident.presentation.id,turnId:interruptedMessage.turnId,messageId:interruptedMessage.id}])
        await page.unroute('**/clara.v1.CloudService/GetClaraTimeline')
        await page.reload()
        await page.getByText('Clara 演示回复：常驻 Clara 验证 SLOW_TEST',{exact:true}).waitFor()
        assert.equal(await sentMessage.locator('.message-channel, time').count(),0)
        assert(await page.locator('.clara-chat .timeline-body > time').count()>0)
        const peer=String(Date.now())
        const sentBubble=page.locator('.mine .bubble').filter({hasText:'常驻 Clara 验证 SLOW_TEST'})
        assert(await sentBubble.evaluate(element=>{
          const probe=document.createElement('span')
          probe.style.background='var(--accent)'
          document.body.append(probe)
          const matches=getComputedStyle(element).backgroundColor===getComputedStyle(probe).backgroundColor
          probe.remove()
          return matches && element.getBoundingClientRect().width < element.closest('.message').getBoundingClientRect().width*.8
        }))
        const chatWidth=await page.locator('.chat-center').evaluate(element=>element.getBoundingClientRect().width)
        await button('Clara 详情').click()
        assert.equal(await page.locator('.chat-center').evaluate(element=>element.getBoundingClientRect().width),chatWidth)
        await button('绑定 Telegram').click()
        const contact=page.getByRole('dialog',{name:'随时联系 Clara'})
        await contact.getByRole('tab',{name:'微信',exact:true}).click()
        await contact.getByRole('button',{name:'连接微信',exact:true}).waitFor()
        await contact.getByRole('tab',{name:'企业微信',exact:true}).click()
        await contact.getByLabel('Bot ID:Secret').waitFor()
        await contact.getByRole('tab',{name:'企业微信',exact:true}).press('Home')
        assert.equal(await contact.getByRole('tab',{name:'Telegram',exact:true}).getAttribute('aria-selected'),'true')
        await contact.getByLabel('Chat ID').fill(peer)
        await contact.getByLabel('Bot Token').fill('invalid-token')
        await contact.getByRole('button',{name:'添加渠道',exact:true}).click()
        await contact.getByRole('alert').waitFor()
        await contact.getByLabel('Bot Token').fill(peer+':'+ 'fixture'.repeat(5))
        await contact.getByRole('button',{name:'添加渠道',exact:true}).click()
        await contact.getByText(peer,{exact:true}).waitFor()
        assert.equal(await contact.getByRole('alert').count(),0)
        await shot('clara-contact')
        await contact.getByRole('button',{name:'暂停',exact:true}).click()
        await contact.getByRole('button',{name:'启用',exact:true}).click()
        await contact.getByRole('button',{name:'暂停',exact:true}).waitFor()
        await contact.getByRole('button',{name:'关闭',exact:true}).click()
        await page.locator('.clara-panel [aria-label="已连接"]').waitFor()
        await page.keyboard.press('Escape')
        await page.locator('.clara-panel').waitFor({state:'hidden'})
        await page.getByText('来自 Telegram 的渠道验证',{exact:true}).waitFor()
        const externalReply=page.locator('article.message').filter({has:page.getByText('Clara 演示回复：来自 Telegram 的渠道验证',{exact:true})})
        await externalReply.getByText('已送达',{exact:true}).waitFor()
        assert.equal(await externalReply.locator('.message-channel').getByText('telegram · '+peer,{exact:true}).count(),1)
        assert.equal(await page.getByText('Clara 演示回复：来自 Telegram 的渠道验证',{exact:true}).count(),1)
        await shot('clara-channels')
        for (const [label,action] of [['折叠上下文','fold'],['压缩上下文','compress']]) {
          await button('聊天选项').click()
          const rewritten=page.waitForResponse('**/clara.v1.CloudService/RewriteClaraContext')
          await button(label).click()
          assert.equal((await rewritten).status(),200)
          assert(await page.getByText('Clara 演示回复：常驻 Clara 验证 SLOW_TEST',{exact:true}).isVisible())
          assert(await page.getByText('Clara 演示回复：来自 Telegram 的渠道验证',{exact:true}).isVisible())
        }
        await page.getByRole('textbox',{name:'发送消息'}).fill('折叠压缩后验证')
        await button('发送消息').click()
        await page.getByText('Clara 演示回复：折叠压缩后验证',{exact:true}).waitFor()

        await page.reload()
        await page.getByText('Clara 演示回复：来自 Telegram 的渠道验证',{exact:true}).waitFor()
        assert.equal(await page.locator('.message-channel').getByText('telegram · '+peer,{exact:true}).count(),2)

        await navigate('主页')
        await page.locator('.home-greeting h1').waitFor()
        await button('选择模型').filter({hasText:'demo低'}).waitFor()
        if (mobile) await drawer()
        await button('Clara').click()
        await button('选择模型').filter({hasText:'demo中'}).waitFor()
        await button('Clara 详情').click()
        await page.getByText('账号沙盒 · 已就绪').waitFor()
        await shot('clara-detail')
        await page.locator('.clara-panel').getByRole('button',{name:'定制 Clara'}).click()
        await page.getByLabel('Clara 名称').fill('Clara Lab')
        await button('紫色').click()
        await shot('clara-customize')
        await button('保存').click()
        await page.locator('.clara-panel').getByText('Clara Lab',{exact:true}).waitFor()
        await page.locator('.clara-panel').getByRole('button',{name:'定制 Clara'}).click()
        await page.getByLabel('Clara 名称').fill('Clara '+ '超长的名称'.repeat(12))
        await button('保存').click()
        await page.locator('.clara-identity h1').getByText('Clara '+ '超长的名称'.repeat(12),{exact:true}).waitFor()
        assert(await page.locator('.clara-identity h1').evaluate(element=>element.scrollWidth>element.clientWidth && element.getBoundingClientRect().right<=innerWidth))
        assert(await page.locator('.clara-identity').evaluate(element=>element.getBoundingClientRect().width<=240))
        await page.locator('.clara-panel').getByRole('button',{name:'定制 Clara'}).click()
        await page.getByLabel('Clara 名称').fill('Clara Lab')
        await button('保存').click()
        await button('关闭详情').click()
        await button('聊天选项').click()
        await button('暂停').click()
        await page.getByText('Clara 已暂停 · 新消息将排队').waitFor()
        await page.getByRole('textbox',{name:'发送消息'}).fill('暂停期间入队 SLOW_TEST')
        await button('发送消息').click()
        const queued=page.locator('.queue-item').filter({hasText:'暂停期间入队 SLOW_TEST'})
        const delivered=queued.getByText('已送达',{exact:true})
        await delivered.waitFor()
        assert.equal(await queued.getByText('已读',{exact:true}).count(),0)
        assert.equal(await typing.count(),0)
        await delivered.waitFor({state:'hidden',timeout:2500})
        assert(await queued.isVisible())
        await button('聊天选项').click()
        assert(await button('重置上下文').isDisabled())
        await button('重启').click()
        const promoted=page.locator('.clara-chat .message.mine').filter({hasText:'暂停期间入队 SLOW_TEST'})
        await promoted.getByText('已读',{exact:true}).waitFor()
        await page.getByText('Clara 演示回复：暂停期间入队 SLOW_TEST',{exact:true}).waitFor()
        assert.equal(await promoted.locator('.message-receipt').count(),0)
        const chatOptions=button('聊天选项')
        const resetItem=page.locator('.chat-options').getByRole('button',{name:'重置上下文',exact:true})
        const reset=confirmation('重置上下文')
        const resetCount=requestsFor('ControlClara').length
        await chatOptions.click()
        await resetItem.click()
        await reset.waitFor()
        const cancelReset=reset.getByRole('button',{name:'取消',exact:true})
        assert(await cancelReset.evaluate(element=>element===document.activeElement))
        const resetBounds=await reset.boundingBox()
        assert(resetBounds.x>=0 && resetBounds.x+resetBounds.width<=viewport.width)
        await page.keyboard.press('Escape')
        await reset.waitFor({state:'hidden'})
        assert.equal(requestsFor('ControlClara').length,resetCount)
        assert(await chatOptions.evaluate(element=>element===document.activeElement))
        await chatOptions.click()
        await resetItem.click()
        const resetResponse=page.waitForResponse('**/clara.v1.CloudService/ControlClara')
        await reset.getByRole('button',{name:'重置上下文',exact:true}).click()
        assert((await resetResponse).ok())
        await reset.waitFor({state:'hidden'})
        await resetItem.waitFor({state:'hidden'})
        assert.deepEqual(requestsFor('ControlClara').slice(resetCount),[{id:resident.presentation.id,action:'CLARA_ACTION_RESET'}])
        assert(await page.getByText('Clara 演示回复：常驻 Clara 验证 SLOW_TEST',{exact:true}).isVisible())

        await verifyAutomations(page,{mobile,shot})
        console.log(name+': Clara automations passed')

        await openSettings()
        await heading('常规').waitFor()
        assert.equal(await page.getByLabel('普通 Agent 的过程详情').count(),0)
        assert.equal(await page.getByLabel('Clara 默认隐藏过程').count(),0)
        await drawer()
        await page.getByRole('textbox',{name:'搜索设置'}).fill('外观')
        if (mobile) await shot('settings-drawer')
        await page.getByRole('complementary',{name:'设置导航'}).getByRole('button',{name:'外观',exact:true}).click()
        await heading('外观').waitFor()
        await shot('appearance')
        await button('浅色').click()
        await page.reload()
        await page.waitForFunction(()=>document.documentElement.dataset.theme==='light')
        assert.equal(await page.locator('html').getAttribute('data-theme'),'light')
        await openSettings()
        await setting('外观')
        await button('深色').click()
        await drawer()
        await page.getByRole('textbox',{name:'搜索设置'}).clear()
        await page.getByRole('complementary',{name:'设置导航'}).getByRole('button',{name:'存储',exact:true}).click()
        await heading('存储').waitFor()
        await page.getByText(/已使用 [1-9]/).waitFor()
        await shot('storage')
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth),viewport.width)
        await setting('账号与安全')
        await button('生成密钥').click()
        const newKey=page.getByRole('textbox',{name:'复制新密钥',exact:true})
        await newKey.waitFor()
        const initialKey=await newKey.inputValue()
        assert(initialKey)
        assert.equal(requestsFor('RotateAPIKey').length,1)
        const rotateKey=confirmation('轮换 API 密钥')
        assert.equal(await rotateKey.count(),0)
        await button('轮换密钥').click()
        await rotateKey.getByRole('button',{name:'取消',exact:true}).click()
        await rotateKey.waitFor({state:'hidden'})
        assert.equal(await newKey.inputValue(),initialKey)
        assert.equal(requestsFor('RotateAPIKey').length,1)
        await button('轮换密钥').click()
        await rotateKey.getByRole('button',{name:'轮换密钥',exact:true}).click()
        await rotateKey.waitFor({state:'hidden'})
        assert.notEqual(await newKey.inputValue(),initialKey)
        assert.equal(requestsFor('RotateAPIKey').length,2)
        await drawer()
        await button('账号菜单').click()
        await profile.getByRole('button',{name:'设置',exact:true}).waitFor()
        assert.equal(await profile.getByRole('button',{name:'管理',exact:true}).count(),0)
        assert.equal(await nav.getByRole('button',{name:/^(设置|管理)$/}).count(),0)
        assert.equal(await page.getByRole('navigation',{name:'后台管理'}).count(),0)
        const normalToken = await page.evaluate(() => localStorage.getItem('clara-session'))
        for (const method of adminReads.filter(method=>method!=='WatchRequestLogs')) {
          const response = await rpc(method,{},normalToken)
          assert.equal(response.status,403,method)
          assert.equal((await response.json()).code,'permission_denied')
        }
        await page.goto(base+'/admin/models')
        await page.getByRole('alert').getByText('需要管理员权限').waitFor()
        assert.equal(new URL(page.url()).pathname,'/')
        assert.equal(await heading('模型').count(),0)
        await verifyTemporaryChat(page, { base, mobile, rpc, token: normalToken, shot })

        assert.deepEqual(nativeDialogs,[])
        await chatContext.close()
        await verifyAdmin(browser,viewport,mobile,name,gatewayToken)
        console.log(name+': passed')
      }
    } finally {
      await browser.close()
    }
  }
} finally {
  try { process.kill(-server.pid, 'SIGTERM') } catch {}
  if (server.exitCode === null) await new Promise(resolve => server.once('exit', resolve))
  await new Promise(resolve => upstream.close(resolve))
  await rm(dir,{recursive:true,force:true})
}
