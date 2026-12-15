import { expect, test } from 'bun:test'
import { createRef } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { DocumentHeader, WikiTagInput } from './src/document-header'
import { beginMetadataEdit, changeMetadataText, editedMetadata } from './src/document-metadata'

const value = {title:'笔记', description:'', tags:['qwq','ewew']}

test('editable headers show text and compact tags until a field is opened', () => {
  const html = renderToStaticMarkup(<DocumentHeader value={value} onChange={() => {}} />)
  expect(html).toContain('<h1><button')
  expect(html).toContain('添加描述')
  expect(html).toContain('编辑标签 qwq')
  expect(html).toContain('编辑标签 ewew')
  expect(html).not.toMatch(/添加标签|移除标签|<input|<textarea/)
  const tags = renderToStaticMarkup(<WikiTagInput tags={value.tags} removeTag={() => {}} placeholder="添加标签" />)
  expect(tags).toContain('移除标签 qwq')
  expect(tags).toContain('移除标签 ewew')
  expect(tags).toContain('placeholder="添加标签"')
})

test('only supported, writable fields offer placeholders and new memories start with the title open', () => {
  const empty = {title:'',description:'',tags:[]}
  const memory = renderToStaticMarkup(<DocumentHeader value={empty} titleInput={createRef()} onChange={() => {}} />)
  expect(memory).toContain('<textarea')
  expect(memory).toContain('添加标签')
  expect(memory).not.toContain('<input')
  const skill = renderToStaticMarkup(<DocumentHeader value={empty} showTags={false} onChange={() => {}} />)
  expect(skill).not.toContain('添加标签')
  const file = renderToStaticMarkup(<DocumentHeader value={value} readOnly />)
  expect(file).toContain('<h1>笔记</h1>')
  expect(file).toContain('qwq')
  expect(file).not.toMatch(/<button|<input|<textarea|添加描述|添加标签/)
})

test('editing a field keeps its original value for cancellation and includes pending tags once', () => {
  const title = changeMetadataText(beginMetadataEdit(value,'title'),'A\r\nB')
  expect(editedMetadata(title)).toEqual({...value,title:'A B'})
  const description = changeMetadataText(beginMetadataEdit(value,'description'),'A\nB')
  expect(editedMetadata(description)).toEqual({...value,description:'A\nB'})
  const tags = {...beginMetadataEdit(value,'tags'),tags:['qwq']}
  expect(editedMetadata(changeMetadataText(tags,'  新标签 ')).tags).toEqual(['qwq','新标签'])
  expect(editedMetadata(changeMetadataText(tags,'qwq')).tags).toEqual(['qwq'])
  expect(tags.base.tags).toEqual(['qwq','ewew'])
})
