import {expect, test} from 'bun:test'
import {mergeTaskRows, taskRounds, type TaskEntry} from './src/task-transcript'

function row(n:number,kind:string,text='',extra:Partial<TaskEntry>={}) {
  return {sequence:BigInt(n),text:JSON.stringify({id:'task',name:'Agent',at:n*1000,kind,text,...extra})}
}

test('task history joins backwards pages and live overlap without repeating the final reply',()=>{
  const first=row(1,'started','request',{round:1})
  const middle=row(2,'progress','checking',{round:1})
  const next=row(6,'followup','again',{round:2})
  const latest=mergeTaskRows([next,row(7,'delta','liv',{round:2}),row(8,'delta','e',{round:2})],
    [first,middle,row(3,'answer','done',{round:1}),row(4,'completed','done',{round:1}),row(5,'started','other',{id:'other'}),next])
  const rounds=taskRounds(latest,'task',true)
  expect(rounds).toHaveLength(2)
  expect(rounds[0].turn.finishedAt-rounds[0].turn.startedAt).toEqual(3000n)
  expect(rounds[0].events.map(e=>e.text)).toEqual(['checking'])
  expect(rounds[0].final).toBe('done')
  expect(rounds[1].start?.text).toBe('again')
  expect(rounds[1].events[0].text).toBe('live')
  const finished=taskRounds(mergeTaskRows(latest,[row(9,'reset','',{round:2}),row(10,'completed','new',{round:2})]),'task',false)
  expect(finished[1].events).toHaveLength(0)
  expect(finished[1].final).toBe('new')
})

test('concurrent tools match by call ID and messages keep their direction',()=>{
  const tool=(n:number,kind:string,id:string,text:string)=>row(n,kind,text,{tool:'read',call_id:id})
  const [round]=taskRounds([row(1,'started'),tool(2,'tool','a','a'),tool(3,'tool','b','b'),
    row(4,'message','check'),row(5,'reply','ready'),tool(6,'error','b','error B'),tool(7,'result','a','output A'),
    row(8,'cancelled','stopped')],'task',false)
  expect(round.tools.get(2n)?.output).toBe('output A')
  expect(round.tools.get(3n)?.status).toBe('failed')
  expect(round.messages.map(item=>item.kind)).toEqual(['message','reply'])
  expect(round.turn.state).toBe('stopped')
})

test('legacy records omit unknown times and queued follow-ups only begin on delivery',()=>{
  const history=[row(1,'started','start',{at:undefined}),row(2,'completed','hello',{at:undefined}),
    row(3,'followup','queued',{queued:true}),row(4,'round','queued',{round:2}),row(5,'file','',{round:2,change:{kind:'created',path:'test.txt',added:1,removed:0}})]
  const rounds=taskRounds(history,'task',false)
  expect(rounds[0].turn.startedAt).toBe(0n)
  expect(rounds[1].turn.state).toBe('interrupted')
  expect(rounds[1].files[0].added).toBe(1)
})

test('child progress precedes the tools it introduced and interleaved messages keep their position',()=>{
  const step = {step:1,round:1}
  const tool = {...step,tool:'read',call_id:'call'}
  const result = row(5,'result','tool output',tool)
  const [partial] = taskRounds([result],'task',true)
  expect(partial.events[0].kind).toBe('tool.call')
  expect(partial.tools.get(5n)?.output).toBe('tool output')
  const [round] = taskRounds([
    row(1,'started','check',{round:1}),
    row(2,'delta','first',step),
    row(3,'tool','request',tool),
    row(4,'message','clarification',step),
    result,
    row(6,'reasoning','summary',step),
    row(7,'progress','first step',step),
  ],'task',true)
  expect(round.events.map(event=>event.kind)).toEqual(['reasoning.summary','progress','tool.call','task.message','tool.result'])
  expect(round.tools.size).toBe(1)
  expect(round.tools.get(3n)?.output).toBe('tool output')
})
