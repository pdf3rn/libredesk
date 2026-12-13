import { tiktokSendableImage } from '@main/features/conversation/replyWindow.js'

// Variables a quick reply's message may hold, as {{name}} or {{name|fallback}}. Mirrors
// Variables in internal/macro/vars.go. Contact attributes are {{contact.attr.<key>}}.
export const QUICK_REPLY_VARIABLES = [
  'contact.first_name',
  'contact.last_name',
  'contact.full_name',
  'contact.email',
  'contact.phone',
  'contact.country',
  'agent.first_name',
  'agent.last_name',
  'agent.full_name',
  'agent.email',
  'conversation.reference_number',
  'conversation.subject',
  'inbox.name',
  'date',
  'time'
]

// The shape of a shortcut: what follows "/" in the reply box. Mirrors shortcutRe in internal/macro.
export const SHORTCUT_PATTERN = /^[a-z0-9_-]{2,25}$/

export const normalizeShortcut = (value = '') => value.trim().replace(/^\//, '').toLowerCase()

// Meta's per-type upload caps, less the 2% headroom the backend applies.
const WA_MAX_BYTES = {
  image: 5 * 0.98 * 1024 * 1024,
  video: 16 * 0.98 * 1024 * 1024,
  audio: 16 * 0.98 * 1024 * 1024,
  document: 100 * 0.98 * 1024 * 1024
}

const waMediaType = (contentType = '') => {
  if (['image/jpeg', 'image/png'].includes(contentType)) return 'image'
  if (['video/mp4', 'video/3gpp', 'video/3gp'].includes(contentType)) return 'video'
  if (contentType.startsWith('audio/')) return 'audio'
  return 'document'
}

/**
 * Why a quick reply's files cannot go out on a channel, as an i18n key; '' when they can.
 * Private notes take any file.
 */
export const quickReplyProblem = (item, channel, isPrivateNote = false) => {
  const files = item?.attachments || []
  if (isPrivateNote || files.length === 0) return ''
  if (channel === 'x') return 'quickReply.problem.textOnly'
  if (channel === 'tiktok' && files.some((f) => !tiktokSendableImage(f)))
    return 'quickReply.problem.tiktokImages'
  if (
    channel === 'whatsapp' &&
    files.some((f) => f.size > WA_MAX_BYTES[waMediaType(f.content_type)])
  )
    return 'quickReply.problem.whatsappSize'
  return ''
}

// The item at the top of the "/" list when a WhatsApp reply can only be a template.
export const TEMPLATE_ITEM = Object.freeze({ id: 'whatsapp-template', kind: 'whatsapp_template' })

/**
 * The items of the "/" list: the quick replies with their channel problem, after a template
 * item when the WhatsApp window is closed. Macros with neither text nor actions are left out.
 */
export const toQuickReplyItems = (
  results,
  { channel, isPrivateNote = false, windowClosed = false } = {}
) => {
  const items = (results || [])
    .filter((m) => m.has_message_content || m.actions?.length)
    .map((m) => ({
      id: m.id,
      kind: 'quick_reply',
      name: m.name,
      shortcut: m.shortcut || '',
      category: m.category || '',
      preview: m.preview || '',
      attachments: m.attachments || [],
      actions: m.actions || [],
      problem: quickReplyProblem(m, channel, isPrivateNote)
    }))
  if (windowClosed && !isPrivateNote) return [TEMPLATE_ITEM, ...items]
  return items
}

/** Files of a quick reply added to the reply box, without the ones already there. */
export const mergeAttachments = (current, added) => {
  const ids = new Set((current || []).map((f) => f.id))
  return [...(current || []), ...(added || []).filter((f) => !ids.has(f.id))]
}

/** The warning for variables a filled-in macro left empty or did not know; '' when none. */
export const unfilledWarning = (rendered, t) => {
  const parts = []
  if (rendered?.missing?.length)
    parts.push(t('quickReply.missingVariables', { names: rendered.missing.join(', ') }))
  if (rendered?.unknown?.length)
    parts.push(t('quickReply.unknownVariables', { names: rendered.unknown.join(', ') }))
  return parts.join(' ')
}
