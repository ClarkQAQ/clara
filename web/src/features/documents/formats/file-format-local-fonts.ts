import { packagedFonts } from '@docx-editor.dev/fonts'
import { cjkFonts } from '@docx-editor.dev/fonts-cjk/browser'

export const officeFonts = [packagedFonts(), cjkFonts()] as const
