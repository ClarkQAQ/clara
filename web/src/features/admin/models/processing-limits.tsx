import type { ReactNode } from 'react'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import type { ToolKind } from '../../billing/tool-rights'
import { LimitRow, readLimits, type Limit } from '../system/limit-fields'

type Scope = ToolKind | 'model'

const fields = {
  search: [
    ['web_query_runes', '网络搜索字符数', 'int', '限制单次网络搜索词和个人 Agent 关注关键词的字符数。'],
    ['web_results', '网络搜索每批条数', 'int', '一次网络搜索最多可请求的结果条数，实际返回量取决于搜索服务。'],
  ],
  speech: [
    ['speech_bytes', '朗读每段文本', 'bytes', '朗读消息或生成语音时，每段文本按 UTF-8 字节计算，长文本分段合成。'],
  ],
  asr: [
    ['asr_bytes', '语音识别每段大小', 'bytes', '听写和音频转写时，每段音频的大小上限。大小或时长先达到上限就分段。'],
    ['asr_seconds', '语音识别每段秒数', 'int', '听写或转写时，每段音频的时长上限。识别服务可能进一步分段。'],
  ],
  document: [
    ['ocr_pages', '文档识别每批页数', 'int', '控制每批返回的识别页数。首次调用会识别整份文档并计费，剩余结果可分批读取。'],
    ['ocr_timeout', '文档识别超时', 'time', '单次文档识别允许的最长时间，超时后停止本次识别。'],
  ],
  model: [
    ['input_images', '每次模型请求图片数', 'int', '单次模型请求中，附件图片、工具查看的图片和 PDF 页图共用名额。其余附件可按需读取。'],
    ['image_output_pixels', '模型图片像素数', 'int', '发给模型的单张图片或 PDF 页图超过此像素总数时，按比例缩小。'],
    ['image_edge', '模型图片长边像素', 'int', '限制发给模型的图片长边长度，也限制 PDF 页面的渲染宽度。'],
  ],
} as const satisfies Record<Scope, readonly Limit[]>

export function scopeOverrides(form: FormData, scope: Scope) {
  return readLimits(form, fields[scope])
}

export function ProcessingLimits({scope, defaults, overrides, children}: {
  scope: Scope; defaults: Record<string, bigint>; overrides?: Record<string, bigint>; children?: ReactNode
}) {
  return <SettingsGroup className="config-section admin-form-group" title="处理限制" headingLevel="h3">
    {fields[scope].map(item => {
      const [name] = item
      return defaults[name] !== undefined && <LimitRow key={name} item={item} inherited={defaults[name]} override={overrides?.[name]} />
    })}
    {children}
  </SettingsGroup>
}
