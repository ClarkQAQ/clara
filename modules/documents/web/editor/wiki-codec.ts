import {Slice} from 'prosemirror-model'
import {ReplaceStep, Step} from 'prosemirror-transform'
import { checkWikiDocument, wikiSchema } from './wiki-schema'
import { parseWikiMarkdown, serializeWikiMarkdown } from './wiki-document'

function documentFromJSON(input: string) {
  const doc = wikiSchema.nodeFromJSON(JSON.parse(input))
  checkWikiDocument(doc)
  return doc
}

Object.assign(globalThis, {
  parseWiki(markdown: string) {
    return JSON.stringify(parseWikiMarkdown(markdown).toJSON())
  },
  applyWiki(document: string, changes: string, output: 'document' | 'markdown') {
    let doc = documentFromJSON(document)
    for (const change of JSON.parse(changes)) {
      const outcome = Step.fromJSON(wikiSchema, change).apply(doc)
      if (!outcome.doc) throw new Error(outcome.failed || 'invalid edit')
      doc = outcome.doc
    }
    if (output === 'document') {
      checkWikiDocument(doc)
      return JSON.stringify({document: doc.toJSON()})
    }
    return JSON.stringify({document: doc.toJSON(), markdown: serializeWikiMarkdown(doc)})
  },
  replaceWiki(document: string, markdown: string) {
    const before = documentFromJSON(document)
    const after = parseWikiMarkdown(markdown)
    const start = before.content.findDiffStart(after.content)
    if (start === null) return JSON.stringify([new ReplaceStep(0, 0, Slice.empty).toJSON()])
    const end = before.content.findDiffEnd(after.content)
    if (end !== null) {
      const overlap = Math.max(0, start - Math.min(end.a, end.b))
      const edit = new ReplaceStep(start, end.a + overlap, after.slice(start, end.b + overlap))
      if (edit.apply(before).doc?.eq(after)) return JSON.stringify([edit.toJSON()])
    }
    return JSON.stringify([new ReplaceStep(0, before.content.size, new Slice(after.content, 0, 0)).toJSON()])
  },
})
