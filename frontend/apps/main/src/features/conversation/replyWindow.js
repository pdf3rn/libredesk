// Reply windows: WhatsApp, Meta and TikTok only deliver a business reply for a while after the customer's
// last message. The reply box counts the time left down so agents know how long they have.
import { metaCommentPost } from './metaComment.js'

const MINUTE = 60 * 1000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

// Below this the time left is shown as a warning.
export const CLOSING_SOON_MS = 2 * HOUR

// replyWindowLength is how long the inbox's window lasts, or 0 when the channel has none.
// Meta's HUMAN_AGENT tag stretches Messenger and Instagram replies to 7 days. Public replies to
// comments have no window.
export const replyWindowLength = (conversation, inbox) => {
  switch (conversation?.inbox_channel) {
    case 'whatsapp':
      return DAY
    case 'messenger':
    case 'instagram':
      if (metaCommentPost(conversation)) return 0
      return inbox?.config?.human_agent_tag ? 7 * DAY : DAY
    case 'tiktok':
      return 2 * DAY
    default:
      return 0
  }
}

// replyWindowState is the window of a conversation at a moment, or null when there is none.
export const replyWindowState = (conversation, inbox, now = Date.now()) => {
  const length = replyWindowLength(conversation, inbox)
  if (!length) return null
  const inboundAt = conversation?.contact_last_inbound_at
    ? new Date(conversation.contact_last_inbound_at).getTime()
    : 0
  const closesAt = inboundAt ? inboundAt + length : 0
  const remainingMs = closesAt ? Math.max(0, closesAt - now) : 0
  let level = 'open'
  if (remainingMs <= 0) level = 'closed'
  else if (remainingMs <= CLOSING_SOON_MS) level = 'closing'
  return { length, closesAt, remainingMs, level }
}

// formatDuration writes a time left the way a person reads it: "6 d 23 h", "18 h 5 min", "12 min".
// It rounds down, so it never promises more time than there is.
export const formatDuration = (ms) => {
  if (ms < MINUTE) return '< 1 min'
  const days = Math.floor(ms / DAY)
  const hours = Math.floor((ms % DAY) / HOUR)
  const minutes = Math.floor((ms % HOUR) / MINUTE)
  if (days > 0) return hours > 0 ? `${days} d ${hours} h` : `${days} d`
  if (hours > 0) return minutes > 0 ? `${hours} h ${minutes} min` : `${hours} h`
  return `${minutes} min`
}

// formatWindowLength names the window: "24 h" or "7 d".
export const formatWindowLength = (ms) =>
  ms % DAY === 0 && ms > DAY ? `${ms / DAY} d` : `${ms / HOUR} h`

// TikTok takes JPEG or PNG images of up to 3 MB in a reply, nothing else.
export const TIKTOK_MAX_IMAGE_BYTES = 3 * 1024 * 1024
export const tiktokSendableImage = (file) => {
  const type = (file?.content_type || '').split(';')[0].trim().toLowerCase()
  return (
    ['image/jpeg', 'image/jpg', 'image/png'].includes(type) &&
    file.size > 0 &&
    file.size <= TIKTOK_MAX_IMAGE_BYTES
  )
}
