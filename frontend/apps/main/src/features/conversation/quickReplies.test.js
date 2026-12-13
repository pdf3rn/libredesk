import { describe, expect, it } from 'vitest'
import {
  TEMPLATE_ITEM,
  mergeAttachments,
  normalizeShortcut,
  quickReplyProblem,
  SHORTCUT_PATTERN,
  toQuickReplyItems,
  unfilledWarning
} from './quickReplies'

const MB = 1024 * 1024
const pdf = { content_type: 'application/pdf', size: 2 * MB, filename: 'catalogo.pdf' }
const png = { content_type: 'image/png', size: 1 * MB, filename: 'foto.png' }
const bigPng = { content_type: 'image/png', size: 4 * MB, filename: 'grande.png' }
const bigVideo = { content_type: 'video/mp4', size: 20 * MB, filename: 'video.mp4' }

describe('quickReplyProblem', () => {
  it('lets text go anywhere', () => {
    for (const channel of ['email', 'whatsapp', 'x', 'tiktok', 'livechat']) {
      expect(quickReplyProblem({ attachments: [] }, channel)).toBe('')
    }
  })

  it('marks files X cannot send', () => {
    expect(quickReplyProblem({ attachments: [png] }, 'x')).toBe('quickReply.problem.textOnly')
  })

  it('marks files TikTok cannot send', () => {
    expect(quickReplyProblem({ attachments: [png] }, 'tiktok')).toBe('')
    expect(quickReplyProblem({ attachments: [pdf] }, 'tiktok')).toBe(
      'quickReply.problem.tiktokImages'
    )
    expect(quickReplyProblem({ attachments: [bigPng] }, 'tiktok')).toBe(
      'quickReply.problem.tiktokImages'
    )
  })

  it('marks files over the WhatsApp limits', () => {
    expect(quickReplyProblem({ attachments: [pdf, png] }, 'whatsapp')).toBe('')
    expect(quickReplyProblem({ attachments: [bigVideo] }, 'whatsapp')).toBe(
      'quickReply.problem.whatsappSize'
    )
    expect(quickReplyProblem({ attachments: [bigPng] }, 'whatsapp')).toBe('')
  })

  it('takes any file in a private note', () => {
    expect(quickReplyProblem({ attachments: [pdf] }, 'x', true)).toBe('')
  })
})

describe('toQuickReplyItems', () => {
  const results = [
    {
      id: 1,
      name: 'Envíos',
      shortcut: 'envio',
      category: 'Logística',
      preview: 'Enviamos en 24 h',
      has_message_content: true,
      actions: [],
      attachments: [pdf]
    },
    {
      id: 2,
      name: 'Cerrar',
      has_message_content: false,
      actions: [{ type: 'set_status', value: ['Closed'] }]
    },
    { id: 3, name: 'Vacía', has_message_content: false, actions: [] }
  ]

  it('keeps macros with text or actions and marks channel problems', () => {
    const items = toQuickReplyItems(results, { channel: 'x' })
    expect(items.map((i) => i.id)).toEqual([1, 2])
    expect(items[0]).toMatchObject({
      shortcut: 'envio',
      category: 'Logística',
      problem: 'quickReply.problem.textOnly'
    })
    expect(items[1].problem).toBe('')
  })

  it('offers a template first when the WhatsApp window is closed', () => {
    const items = toQuickReplyItems(results, { channel: 'whatsapp', windowClosed: true })
    expect(items[0]).toBe(TEMPLATE_ITEM)
    expect(
      toQuickReplyItems(results, {
        channel: 'whatsapp',
        windowClosed: true,
        isPrivateNote: true
      })[0].id
    ).toBe(1)
  })
})

describe('shortcuts', () => {
  it('normalizes and validates', () => {
    expect(normalizeShortcut(' /Envio ')).toBe('envio')
    expect(SHORTCUT_PATTERN.test('envio-express_2')).toBe(true)
    expect(SHORTCUT_PATTERN.test('e')).toBe(false)
    expect(SHORTCUT_PATTERN.test('en vio')).toBe(false)
  })
})

describe('mergeAttachments', () => {
  it('adds files once', () => {
    expect(mergeAttachments([{ id: 1 }], [{ id: 1 }, { id: 2 }]).map((f) => f.id)).toEqual([1, 2])
  })
})

describe('unfilledWarning', () => {
  const t = (key, { names }) => `${key}:${names}`
  it('names the variables left empty or unknown', () => {
    expect(unfilledWarning({ missing: [], unknown: [] }, t)).toBe('')
    expect(unfilledWarning({ missing: ['contact.email'], unknown: ['foo', 'bar'] }, t)).toBe(
      'quickReply.missingVariables:contact.email quickReply.unknownVariables:foo, bar'
    )
  })
})
