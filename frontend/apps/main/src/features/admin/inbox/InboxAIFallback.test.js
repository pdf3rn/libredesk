// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick } from 'vue'

const { getConfig, saveConfig, getAssistants, emit } = vi.hoisted(() => ({
  getConfig: vi.fn(),
  saveConfig: vi.fn(),
  getAssistants: vi.fn(),
  emit: vi.fn()
}))
vi.mock('@/api', () => ({
  default: {
    getInboxAIFallback: getConfig,
    updateInboxAIFallback: saveConfig,
    getAIAssistantsCompact: getAssistants
  }
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key) => key }) }))
vi.mock('@/composables/useEmitter', () => ({ useEmitter: () => ({ emit }) }))
vi.mock('@shared-ui/utils/http.js', () => ({ handleHTTPError: (error) => error }))
import InboxAIFallback from './InboxAIFallback.vue'

let app
let root
const settle = async () => {
  for (let i = 0; i < 10; i++) await nextTick()
}
afterEach(() => {
  app?.unmount()
  root?.remove()
  vi.clearAllMocks()
})

const stored = {
  inbox_id: 7,
  enabled: true,
  assistant_id: 3,
  after_minutes: 15,
  active_when: 'outside_business_hours',
  scope: 'unassigned'
}

const mount = async (assistants = [{ id: 3, name: 'Lola' }]) => {
  getConfig.mockResolvedValue({ data: { data: { ...stored } } })
  getAssistants.mockResolvedValue({ data: { data: assistants } })
  root = document.createElement('div')
  document.body.append(root)
  app = createApp(InboxAIFallback, { inboxId: 7 })
  app.config.globalProperties.$t = (key) => key
  app.mount(root)
  await settle()
}

describe('InboxAIFallback', () => {
  it('loads the inbox setting and the assistants', async () => {
    await mount()
    expect(getConfig).toHaveBeenCalledWith(7)
    expect(root.querySelector('[data-testid=ai-fallback-minutes]').value).toBe('15')
    expect(root.textContent).toContain('Lola')
    expect(root.textContent).toContain('admin.inbox.aiFallback.whenHelp.outsideBusinessHours')
  })

  it('saves the edited setting', async () => {
    await mount()
    saveConfig.mockResolvedValue({ data: { data: { ...stored, after_minutes: 5 } } })
    const minutes = root.querySelector('[data-testid=ai-fallback-minutes]')
    minutes.value = '5'
    minutes.dispatchEvent(new Event('input'))
    await settle()
    root.querySelector('form').dispatchEvent(new Event('submit'))
    await settle()
    expect(saveConfig).toHaveBeenCalledWith(7, expect.objectContaining({ after_minutes: 5, assistant_id: 3, enabled: true }))
    expect(emit).toHaveBeenCalledWith(expect.anything(), { description: 'globals.messages.savedSuccessfully' })
  })

  it('shows the server error', async () => {
    await mount()
    saveConfig.mockRejectedValue({ message: 'Elige un asistente de IA activo.' })
    root.querySelector('form').dispatchEvent(new Event('submit'))
    await settle()
    expect(emit).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({ variant: 'destructive', description: 'Elige un asistente de IA activo.' }))
  })

  it('explains that an assistant is needed', async () => {
    await mount([])
    expect(root.textContent).toContain('admin.inbox.aiFallback.noAssistants')
  })
})
