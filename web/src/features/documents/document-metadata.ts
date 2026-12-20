export type DocumentInfo = {title: string; description: string; tags: string[]; frontmatterJson?: string}
export type DocumentField = keyof DocumentInfo
export type MetadataDraft = {
  field: DocumentField
  base: DocumentInfo
  text: string
  tags: string[]
}

export function beginMetadataEdit(base: DocumentInfo, field: DocumentField): MetadataDraft {
  return {field, base, text:field === 'tags' ? '' : base[field] ?? '{}', tags:base.tags}
}

export function changeMetadataText(draft: MetadataDraft, text: string): MetadataDraft {
  return {...draft, text:draft.field === 'title' ? text.replace(/\r\n?|\n/g,' ') : text}
}

export function wikiTagsWithInput(tags: string[], input: string) {
  const tag = input.trim()
  return tag && !tags.includes(tag) ? [...tags, tag] : tags
}

export function editedMetadata({field, base, text, tags}: MetadataDraft): DocumentInfo {
  return {
    title:field === 'title' ? text : base.title,
    description:field === 'description' ? text : base.description,
    tags:field === 'tags' ? wikiTagsWithInput(tags,text) : base.tags,
    frontmatterJson:field === 'frontmatterJson' ? text : base.frontmatterJson,
  }
}
