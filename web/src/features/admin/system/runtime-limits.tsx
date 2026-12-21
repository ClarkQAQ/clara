import { useState, type FormEvent } from 'react'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { LimitRow, readLimit, readLimits, type Limit } from './limit-fields'
import type { RuntimeFieldProps } from './runtime-settings'

const commandTimeout = ['command_timeout', '命令默认超时', 'time', '本地、SSH 和桌面命令共用的单次执行时限，可按执行环境单独设置。'] as const

const groups = [
  {title: '文件类型', fields: [
    ['pdf_bytes', 'PDF', 'file', '单个 PDF 的大小上限，适用于上传、预览和 Agent 读取。'],
    ['image_bytes', '图片', 'file', '上传图片或将图片发给模型时，按单张原图的文件大小计算。'],
    ['office_bytes', '文档', 'file', '上传和预览 DOCX、XLSX、PPTX 时，按原文件大小计算。'],
    ['text_bytes', '文本', 'file', '上传、保存或预览 Markdown、CSV 等文本文件时，按单个文件的大小计算。'],
    ['audio_bytes', '音频', 'file', '上传、转写音频或保存合成语音时，按单个音频文件的大小计算。'],
    ['video_bytes', '视频', 'file', '单个视频文件的大小上限，适用于上传和保存。'],
  ]},
  {title: 'ZIP 导入与导出', fields: [
    ['zip_bytes', '压缩包大小', 'bytes', '每个导入或导出的 ZIP 文件的实际字节数。'],
    ['tree_bytes', '展开大小', 'bytes', '每次导入或导出的所有文件解压后的字节总数。'],
    ['tree_entries', '条目数', 'int', '每次导入或导出的文件和目录总数，含补齐的目录。'],
  ]},
  {title: '对话与检索', fields: [
    ['message_bytes', '正文与草稿', 'bytes', '单条消息正文和单份草稿分别按 UTF-8 字节计算，附件文件大小另计。'],
    ['answer_bytes', '单条回答', 'bytes', '你回答 Agent 提问时，每道题的答复单独按 UTF-8 字节计算。'],
    ['quote_chars', '引用摘要字符数', 'int', '回复消息时，限制模型能看到的引用原文长度。原消息保持完整。'],
    ['history_bytes', '近期历史', 'bytes', '重建对话上下文时，从最新消息向前载入的内容量。更早的消息仍可检索。'],
    ['search_bytes', '检索词', 'bytes', '搜索聊天或资料空间时，单次检索词的 UTF-8 字节上限。'],
  ]},
  {title: '工具与任务', fields: [
    ['tool_timeout', '工具默认超时', 'time', '单次工具调用的最长执行时间。工具单独指定的时限优先。'],
    ['task_wait', '子任务单次等待', 'time', 'Agent 每次等待子任务结果的最长时间。等待超时后，子任务仍可继续运行。'],
    ['task_concurrency', '每轮并发子任务', 'int', '同一轮对话中可同时运行的子 Agent 数量。PDF 阅读任务也占用名额。'],
    ['parallel_tools', '只读工具并行数', 'int', '同一步中可同时执行的只读工具数量，超出的调用分批执行。'],
    ['output_bytes', '每批输出', 'bytes', '同一步的工具共享文本输出额度。超出部分可由 Agent 分页读取。'],
    ['command_count', '本地脚本命令数', 'int', '云端工作区的单个脚本中，命令执行次数和循环迭代次数分别计数，任一超限即停止。'],
    commandTimeout,
    ['local_command_timeout', '本地命令超时', 'command', 'Agent 在云端工作区执行一次脚本的最长时间。'],
    ['ssh_command_timeout', 'SSH 命令超时', 'command', 'Agent 通过 SSH 在远程主机执行一次命令的最长时间。'],
    ['desktop_command_timeout', '桌面命令超时', 'command', 'Agent 通过桌面连接器在已连接设备上执行一次命令的最长时间。'],
  ]},
  {title: '文档与媒体', fields: [
    ['image_pixels', '解码像素数', 'int', '按原图宽度乘以高度计算。超限时跳过缩略图和 BlurHash 生成，Agent 也不解码原图。'],
  ]},
  {title: '自动化与保留时间', fields: [
    ['mail_bytes', '邮件正文', 'bytes', '从 IMAP 邮箱读取单封邮件时，每次取回的数据量。较长的正文会继续分段读取。'],
    ['inbox_bytes', 'HTTP 收件', 'bytes', 'HTTP 收件按整个 JSON 请求体计算，手动添加时按标题、主题和正文合计，超限拒收。'],
    ['tick_timeout', '心跳执行超时', 'time', '个人 Agent 每次心跳允许运行的最长时间，超时后停止并记为失败。'],
    ['tick_retention', '心跳记录保留时间', 'time', '从心跳开始时计算保留时间，过期且已结束的运行记录会被清理。'],
    ['temporary_ttl', '临时聊天闲置时间', 'time', '临时聊天在这段时间内没有更新或新事件时，系统会清理聊天及其临时附件。'],
  ]},
] as const

export function limitPatch(form: FormData) {
  return readLimits(form, groups.flatMap<Limit>(group => group.fields))
}

export function RuntimeLimits({settings, disabled}: RuntimeFieldProps) {
  const [command, setCommand] = useState(settings.effectiveLimits.command_timeout)

  function updateCommand(event: FormEvent<HTMLFieldSetElement>) {
    const input = event.target
    if ((input instanceof HTMLInputElement || input instanceof HTMLSelectElement) &&
      input.name.startsWith(commandTimeout[0]) && input.form) {
      try {
        setCommand(readLimit(new FormData(input.form), commandTimeout) || settings.defaultLimits.command_timeout)
      } catch {
        // Keep the last valid timeout while the parent input is incomplete.
      }
    }
  }

  const sections = groups.map(group => ({
    title: group.title,
    fields: group.fields.filter(([name]) => settings.defaultLimits[name] !== undefined),
  })).filter(group => group.fields.length)
  if (!sections.length) return null
  return <fieldset className="runtime-groups" disabled={disabled} onChange={updateCommand}>
    {sections.map(group => <SettingsGroup key={group.title} title={group.title} variant="card">
      {group.fields.map(item => {
        const [name, , kind] = item
        const inherited = kind === 'command' ? command : settings.defaultLimits[name]
        return <LimitRow key={name} item={item} inherited={inherited} override={settings.limitOverrides[name]} />
      })}
    </SettingsGroup>)}
  </fieldset>
}
