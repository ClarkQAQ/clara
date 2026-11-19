import assert from 'node:assert/strict'
import {spawn} from 'node:child_process'
import {mkdtemp,mkdir,rm} from 'node:fs/promises'
import {createServer} from 'node:net'
import {tmpdir} from 'node:os'
import {join,resolve} from 'node:path'
import {fileURLToPath} from 'node:url'
import {chromium,firefox} from 'playwright'

const root=fileURLToPath(new URL('..',import.meta.url))
const dir=await mkdtemp(join(tmpdir(),'clara-queue-'))
const results=resolve(root,'test-results/queue')
await mkdir(results,{recursive:true})
const port=await new Promise(resolve=>{const s=createServer().listen(0,'127.0.0.1',()=>{const p=s.address().port;s.close(()=>resolve(p))})})
const base='http://127.0.0.1:'+port
const binary=process.env.CLARA_TEST_BINARY
const server=spawn(binary||'go',binary?['server']:['run','.','server'],{
 cwd:root,detached:true,stdio:['ignore','ignore','inherit'],
 env:{...process.env,LISTEN:'127.0.0.1:'+port,DATA_ROOT:dir, DATABASE_URL: '',WEB_ROOT:join(root,'web/dist'),ACCOUNT_REGISTRATION:'true',MODEL_DEMO:'true',SECRETS_CONFIG_KEY:Buffer.alloc(32).toString('base64')},
})
async function rpc(method,payload,token) {
 const response=await fetch(base+'/api/rpc/clara.v1.CloudService/'+method,{method:'POST',headers:{'content-type':'application/json','connect-protocol-version':'1',...(token?{authorization:'Bearer '+token}:{})},body:JSON.stringify(payload)})
 assert(response.ok,await response.clone().text())
 return response.json()
}
async function until(check) {
 for(let i=0;i<150;i++){if(await check())return;await new Promise(resolve=>setTimeout(resolve,100))}
 throw new Error('condition timed out')
}
async function verifyQueueSteering(page,token,temporary) {
 const button=name=>page.getByRole('button',{name,exact:true})
 const prompt='QUEUE_HOLD_TEST 引导测试'
 await page.goto(base)
 const toggle=button('临时聊天')
 await toggle.waitFor()
 if(temporary)await toggle.click()
 await page.getByRole('textbox',{name:temporary?'发送消息':'交给 Clara',exact:true}).fill(prompt)
 const created=page.waitForResponse('**/clara.v1.CloudService/CreateConversation')
 await button('发送消息').click()
 const {conversation}=await (await created).json()
 assert.equal(Boolean(conversation.temporary),temporary)
 const {id}=conversation
 await until(async()=> (await rpc('GetTimeline',{id},token)).process?.some(event=>event.kind==='question.async'))
 const {turnId}= (await rpc('GetTimeline',{id},token)).messages.find(message=>message.text===prompt)
 const queued=[]
 for(const text of ['引导前一条','需要引导的消息','引导后一条']) {
  const item=await rpc('SendMessage',{id,text,mode:'queue',requestId:text},token)
  assert.equal(item.status,'queued')
  queued.push(item.messageId)
 }
 const {queue:before}=await rpc('GetMessageQueue',{id},token)
 assert.deepEqual(before.messages.map(message=>message.id),queued)
 await until(async()=>await page.locator('.queue-item').count()===queued.length)
 const row=page.locator('.queue-item').filter({hasText:'需要引导的消息'})
 const updating=page.waitForResponse('**/clara.v1.CloudService/UpdateMessageQueue')
 await row.getByRole('button',{name:'引导',exact:true}).click()
 const updated=await updating
 assert.equal(updated.status(),200,await updated.text())
 const payload=updated.request().postDataJSON()
 assert(payload.requestId)
 assert.deepEqual(payload,{id,messageId:queued[1],action:'steer',version:before.version,requestId:payload.requestId})
 const result=await updated.json()
 assert.deepEqual(result.queue.messages.map(message=>message.id),[queued[0],queued[2]])
 assert.equal(BigInt(result.queue.version),BigInt(before.version)+1n)
 await row.waitFor({state:'detached'})
 await page.locator('.timeline .message.mine').getByText('需要引导的消息',{exact:true}).waitFor()
 assert.deepEqual(await rpc('UpdateMessageQueue',payload,token),result)
 const timeline=await rpc('GetTimeline',{id},token)
 assert.deepEqual(timeline.queue,result.queue)
 assert.deepEqual(timeline.messages.filter(message=>message.id===queued[1]).map(message=>message.turnId),[turnId])
}
try {
 await until(async()=>{try{return(await fetch(base)).ok}catch{return false}})
 for(const [engine,runtime] of [['chromium',chromium],['firefox',firefox]]) {
  const browser=await runtime.launch()
  try {
   for(const mobile of [false,true]) {
    const name=engine+(mobile?'-mobile':'-desktop')
    const {token}=await rpc('Register',{email:name+'@queue.test',password:'queue-testing-password'})
    const {conversation}=await rpc('CreateConversation',{title:'队列测试'},token)
    await rpc('SendMessage',{id:conversation.id,text:'QUEUE_HOLD_TEST',requestId:'initial'},token)
    await until(async()=> (await rpc('GetTimeline',{id:conversation.id},token)).process?.some(event=>event.kind==='question.async'))
    const context=await browser.newContext({viewport:mobile?{width:390,height:844}:{width:1440,height:1000},hasTouch:mobile,colorScheme:'dark'})
    const page=await context.newPage()
    page.setDefaultTimeout(10000)
    const errors=[]
    page.on('pageerror',error=>errors.push(error.message))
    page.on('dialog',dialog=>{
      errors.push('意外的浏览器弹窗：'+dialog.message())
      void dialog.dismiss()
    })
    await page.addInitScript(token=>localStorage.setItem('clara-session',token),token)
    await page.goto(base)
    const button=label=>page.getByRole('button',{name:label,exact:true})
    if(mobile)await button('展开导航').click()
    await button('队列测试').click()
    const input=page.getByRole('textbox',{name:'发送消息',exact:true})
    await button('停止回复').waitFor()
    assert.equal(await page.locator('.composer-tools .send').count(),1)
    assert.equal(await page.locator('.composer-tools > .icon').count(),0)
    await input.press('Enter')
    assert(await button('停止回复').isVisible())
    await input.fill('队列一')
    const first=page.waitForRequest('**/clara.v1.CloudService/SendMessage')
    await input.press('Alt+Enter')
    assert.equal((await first).postDataJSON().mode,'queue')
    await until(async()=>await page.locator('.queue-item').count()===1)
    assert.equal(await page.locator('.timeline .message.user').filter({hasText:'队列一'}).count(),0)
    await input.fill('队列二')
    await button('发送消息').click({modifiers:['Alt']})
    await until(async()=>await page.locator('.queue-item').count()===2)
    await input.fill('换行')
    await input.press('Shift+Enter')
    await input.type('保留')
    assert.equal(await input.inputValue(),'换行\n保留')
    await input.dispatchEvent('keydown',{key:'Enter',isComposing:true})
    assert.equal(await input.inputValue(),'换行\n保留')
    await input.fill('')
    await page.screenshot({path:join(results,name+'-running.png')})
    const row=page.locator('.queue-item').filter({hasText:'队列一'})
    await row.getByRole('button',{name:'排队消息选项'}).click()
    await page.getByRole('menuitem',{name:'启用队列模式'}).click()
    await until(async()=> (await rpc('GetPreferences',{},token)).preferences?.composer?.followupMode==='queue')
    await input.fill('暂存草稿')
    const queueOptions=row.getByRole('button',{name:'排队消息选项'})
    const editQueued=async()=>{
      await queueOptions.click()
      await page.getByRole('menuitem',{name:'编辑消息'}).click()
    }
    const withdrawals=[]
    page.on('request',request=>{
      if (!request.url().endsWith('/UpdateMessageQueue')) return
      const payload=request.postDataJSON()
      if (payload.action==='withdraw') withdrawals.push(payload)
    })
    const replaceDraft=page.getByRole('dialog',{name:'替换草稿',exact:true})
    await editQueued()
    await replaceDraft.getByRole('button',{name:'取消',exact:true}).click()
    await replaceDraft.waitFor({state:'hidden'})
    assert(await queueOptions.evaluate(element=>element===document.activeElement))
    assert.equal(await input.inputValue(),'暂存草稿')
    assert.equal(await page.locator('.queue-item').count(),2)
    assert.equal(withdrawals.length,0)
    await editQueued()
    await replaceDraft.getByRole('button',{name:'替换草稿',exact:true}).click()
    await replaceDraft.waitFor({state:'hidden'})
    await until(async()=>await input.inputValue()==='队列一')
    await until(async()=>await page.locator('.queue-item').count()===1)
    assert(await input.evaluate(element=>element===document.activeElement))
    assert.equal(withdrawals.length,1)
    await button('排队发送').click()
    await until(async()=>await page.locator('.queue-item').count()===2)
    assert.equal(await input.inputValue(),'')
    await editQueued()
    await until(async()=>await input.inputValue()==='队列一')
    await until(async()=>await page.locator('.queue-item').count()===1)
    assert.equal(await replaceDraft.count(),0)
    assert.equal(withdrawals.length,2)
    await button('排队发送').click()
    await until(async()=>await page.locator('.queue-item').count()===2)
    await input.fill('引导指令')
    const inverse=page.waitForRequest('**/clara.v1.CloudService/SendMessage')
    await input.press('Alt+Enter')
    assert.equal((await inverse).postDataJSON().mode,'steer')
    await until(async()=> (await rpc('GetTimeline',{id:conversation.id},token)).messages?.some(message=>message.text==='引导指令'))
    await page.locator('.queue-item').first().getByRole('button',{name:'排队消息选项'}).click()
    await page.getByRole('menuitem',{name:'停用队列模式'}).click()
    await until(async()=> (await rpc('GetPreferences',{},token)).preferences?.composer?.followupMode==='steer')
    await button('停止回复').click()
    await button('继续队列').waitFor()
    await until(async()=>await page.locator('.queue-item').count()===3)
    await page.screenshot({path:join(results,name+'-paused.png')})
    await input.fill('暂停时追加')
    await input.press('Alt+Enter')
    await until(async()=>await page.locator('.queue-item').count()===4)
    assert(await button('继续队列').isVisible())
    await input.fill('替代消息')
    await button('发送消息').click()
    const dialog=page.getByRole('dialog',{name:'发送消息？'})
    await dialog.waitFor()
    assert((await dialog.textContent()).includes('4 条消息'))
    await page.screenshot({path:join(results,name+'-confirmation.png')})
    await page.keyboard.press('Escape')
    assert.equal(await input.inputValue(),'替代消息')
    assert.equal(await page.locator('.queue-item').count(),4)
    await button('发送消息').click()
    await dialog.getByRole('button',{name:'清空队列',exact:true}).click()
    await dialog.waitFor({state:'hidden'})
    await until(async()=>{
     const timeline=await rpc('GetTimeline',{id:conversation.id},token)
     return timeline.messages?.some(message=>message.role==='assistant'&&message.text.includes('替代消息')) && !(timeline.queue?.messages?.length)
    })
    await until(async()=>await page.locator('.queue-item').count()===0)
    // Keep and send executes the new message before resuming the existing queue.
    await rpc('SendMessage',{id:conversation.id,text:'QUEUE_HOLD_TEST second',requestId:'second-run'},token)
    await button('停止回复').waitFor()
    await until(async()=> (await rpc('GetTimeline',{id:conversation.id},token)).process?.filter(event=>event.kind==='question.async').length>=2)
    await input.fill('保留的排队消息')
    await input.press('Alt+Enter')
    await until(async()=>await page.locator('.queue-item').count()===1)
    await button('停止回复').click()
    await button('继续队列').waitFor()
    await input.fill('优先的新消息')
    await button('发送消息').click()
    await dialog.waitFor()
    await dialog.getByRole('button',{name:'发送消息',exact:true}).click()
    await dialog.waitFor({state:'hidden'})
    await until(async()=> (await rpc('GetTimeline',{id:conversation.id},token)).messages?.some(message=>message.role==='assistant'&&message.text.includes('保留的排队消息')))
    const ordered=(await rpc('GetTimeline',{id:conversation.id},token)).messages
    assert(ordered.findIndex(message=>message.text==='Clara 演示回复：优先的新消息')<ordered.findIndex(message=>message.text==='保留的排队消息'))
    await until(async()=>await page.locator('.queue-item').count()===0)
    // Continue starts the saved queue without sending the empty composer.
    await rpc('SendMessage',{id:conversation.id,text:'QUEUE_HOLD_TEST third',requestId:'third-run'},token)
    await button('停止回复').waitFor()
    await until(async()=> (await rpc('GetTimeline',{id:conversation.id},token)).process?.filter(event=>event.kind==='question.async').length>=3)
    await input.fill('继续执行的消息')
    await input.press('Alt+Enter')
    await until(async()=>await page.locator('.queue-item').count()===1)
    await button('停止回复').click()
    await button('继续队列').click()
    await until(async()=> (await rpc('GetTimeline',{id:conversation.id},token)).messages?.some(message=>message.role==='assistant'&&message.text.includes('继续执行的消息')))
    await until(async()=>await page.locator('.queue-item').count()===0)
    // Default mode is account-wide, including a new browser document.
    await page.reload()
    if(await page.locator('.home-greeting').count()) {if(mobile)await button('展开导航').click();await button('队列测试').click()}
    if(mobile)await button('展开导航').click()
    await button('账号菜单').click()
    await page.getByRole('group',{name:'账号菜单',exact:true}).getByRole('button',{name:'设置',exact:true}).click()
    await page.getByRole('heading',{name:'常规',exact:true}).waitFor()
    const settings=page.getByRole('group',{name:'后续消息处理方式'})
    await settings.waitFor()
    assert.equal(await settings.getByRole('button',{name:'引导',exact:true}).getAttribute('aria-pressed'),'true')
    await settings.getByRole('button',{name:'排队',exact:true}).click()
    await until(async()=> (await rpc('GetPreferences',{},token)).preferences?.composer?.followupMode==='queue')
    await page.screenshot({path:join(results,name+'-settings.png')})
    const bounds=await page.evaluate(()=>({width:innerWidth,scroll:document.documentElement.scrollWidth}))
    assert(bounds.scroll<=bounds.width+1,JSON.stringify(bounds))
    await verifyQueueSteering(page,token,false)
    await verifyQueueSteering(page,token,true)
    assert.deepEqual(errors,[])
    console.log(name+' queue UI passed')
    await context.close()
   }
  } finally {await browser.close()}
 }
} finally {
 try {process.kill(-server.pid,'SIGTERM')} catch {}
 await new Promise(resolve=>server.once('exit',resolve))
 await rm(dir,{recursive:true,force:true})
}
