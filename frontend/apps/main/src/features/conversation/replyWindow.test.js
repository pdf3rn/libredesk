import { describe, expect, it } from 'vitest'
import {
  replyWindowLength,
  replyWindowState,
  formatDuration,
  formatWindowLength,
  tiktokSendableImage
} from './replyWindow.js'

const HOUR = 3600 * 1000
const now = Date.parse('2026-12-12T12:00:00Z')
const conv = (channel, inboundHoursAgo, meta = {}) => ({
  inbox_channel: channel,
  meta,
  contact_last_inbound_at:
    inboundHoursAgo == null ? null : new Date(now - inboundHoursAgo * HOUR).toISOString()
})

describe('replyWindowLength', () => {
  it('knows the window of each channel', () => {
    expect(replyWindowLength(conv('whatsapp'), {})).toBe(24 * HOUR)
    expect(replyWindowLength(conv('messenger'), { config: {} })).toBe(24 * HOUR)
    expect(replyWindowLength(conv('instagram'), { config: { human_agent_tag: true } })).toBe(
      7 * 24 * HOUR
    )
    expect(replyWindowLength(conv('email'), {})).toBe(0)
    expect(replyWindowLength(conv('livechat'), {})).toBe(0)
    expect(replyWindowLength(conv('telegram'), {})).toBe(0)
    expect(replyWindowLength(conv('tiktok'), {})).toBe(48 * HOUR)
  })

  it("counts down TikTok's 48 hours", () => {
    const s = replyWindowState(conv('tiktok', 47), {}, now)
    expect(s.level).toBe('closing')
    expect(s.remainingMs).toBe(HOUR)
    expect(replyWindowState(conv('tiktok', 49), {}, now).level).toBe('closed')
    expect(formatWindowLength(48 * HOUR)).toBe('2 d')
  })

  it('has none for public replies to comments', () => {
    const c = conv('messenger', 1, { meta_comment: { post_id: 'p1' } })
    expect(replyWindowLength(c, { config: {} })).toBe(0)
  })
})

describe('replyWindowState', () => {
  it('counts the time left from the customer last message', () => {
    const s = replyWindowState(conv('whatsapp', 5.5), {}, now)
    expect(s.level).toBe('open')
    expect(s.remainingMs).toBe(18.5 * HOUR)
    expect(s.closesAt).toBe(now + 18.5 * HOUR)
  })

  it('warns when it is about to close', () => {
    expect(replyWindowState(conv('whatsapp', 22.5), {}, now).level).toBe('closing')
  })

  it('is closed after the window, or without a customer message', () => {
    expect(replyWindowState(conv('messenger', 25), { config: {} }, now).level).toBe('closed')
    expect(replyWindowState(conv('whatsapp', null), {}, now)).toMatchObject({
      level: 'closed',
      remainingMs: 0
    })
  })

  it('uses 7 days with the human agent tag', () => {
    const s = replyWindowState(conv('messenger', 30), { config: { human_agent_tag: true } }, now)
    expect(s.level).toBe('open')
    expect(s.remainingMs).toBe((7 * 24 - 30) * HOUR)
  })

  it('is null for channels without a window', () => {
    expect(replyWindowState(conv('email', 1), {}, now)).toBeNull()
  })
})

describe('formatDuration', () => {
  it('rounds down to what a person reads', () => {
    expect(formatDuration(30 * 1000)).toBe('< 1 min')
    expect(formatDuration(12 * 60 * 1000 + 59 * 1000)).toBe('12 min')
    expect(formatDuration(18 * HOUR + 5 * 60 * 1000)).toBe('18 h 5 min')
    expect(formatDuration(3 * HOUR)).toBe('3 h')
    expect(formatDuration(6 * 24 * HOUR + 23.9 * HOUR)).toBe('6 d 23 h')
    expect(formatDuration(2 * 24 * HOUR)).toBe('2 d')
  })

  it('names the window', () => {
    expect(formatWindowLength(24 * HOUR)).toBe('24 h')
    expect(formatWindowLength(7 * 24 * HOUR)).toBe('7 d')
  })
})

describe('tiktokSendableImage', () => {
  it('takes JPEG and PNG of up to 3 MB', () => {
    expect(tiktokSendableImage({ content_type: 'image/jpeg', size: 1000 })).toBe(true)
    expect(
      tiktokSendableImage({ content_type: 'image/png; charset=binary', size: 3 * 1024 * 1024 })
    ).toBe(true)
    expect(tiktokSendableImage({ content_type: 'image/png', size: 3 * 1024 * 1024 + 1 })).toBe(
      false
    )
    expect(tiktokSendableImage({ content_type: 'image/gif', size: 10 })).toBe(false)
    expect(tiktokSendableImage({ content_type: 'application/pdf', size: 10 })).toBe(false)
    expect(tiktokSendableImage({ content_type: 'image/jpeg', size: 0 })).toBe(false)
  })
})
