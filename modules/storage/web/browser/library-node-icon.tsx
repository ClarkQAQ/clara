import { Archive, AudioLines, BookOpen, File, FileText, Folder, Image, Sparkles, Video } from 'lucide-react'

const icons = {
  folder: Folder, skill: Sparkles,
  image: Image, page: FileText, memory: BookOpen, text: FileText,
  document: FileText, audio: AudioLines, video: Video, archive: Archive,
}

export function nodeIcon(kind: string) {
  return icons[kind as keyof typeof icons] ?? File
}

export function NodeIcon({kind}: {kind:string}) {
  const Icon = nodeIcon(kind)
  return <Icon aria-hidden="true" />
}
