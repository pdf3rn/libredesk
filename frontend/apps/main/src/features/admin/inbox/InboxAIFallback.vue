<template>
  <section class="box p-4 space-y-4" data-testid="inbox-ai-fallback">
    <div>
      <h3 class="font-medium">{{ $t('admin.inbox.aiFallback.title') }}</h3>
      <p class="text-sm text-muted-foreground">{{ $t('admin.inbox.aiFallback.description') }}</p>
    </div>

    <div v-if="loading" class="text-sm text-muted-foreground">{{ $t('globals.terms.loading') }}</div>
    <!-- Not a form: the inbox form above is the only one on the page. -->
    <div v-else class="space-y-4">
      <div class="flex items-center justify-between gap-4">
        <Label :for="ids.enabled">{{ $t('admin.inbox.aiFallback.enabled') }}</Label>
        <Switch :id="ids.enabled" v-model:checked="config.enabled" data-testid="ai-fallback-enabled" />
      </div>

      <p v-if="!assistants.length" class="text-sm text-muted-foreground" role="note">
        {{ $t('admin.inbox.aiFallback.noAssistants') }}
      </p>

      <div class="grid gap-4 md:grid-cols-2">
        <div class="space-y-1.5">
          <Label :for="ids.assistant">{{ $t('admin.inbox.aiFallback.assistant') }}</Label>
          <Select v-model="assistantID" :disabled="!assistants.length">
            <SelectTrigger :id="ids.assistant" data-testid="ai-fallback-assistant">
              <SelectValue :placeholder="$t('admin.inbox.aiFallback.selectAssistant')" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem v-for="a in assistants" :key="a.id" :value="String(a.id)">
                {{ a.name }}
              </SelectItem>
            </SelectContent>
          </Select>
        </div>

        <div class="space-y-1.5">
          <Label :for="ids.timing">{{ $t('admin.inbox.aiFallback.timing') }}</Label>
          <Select v-model="timing">
            <SelectTrigger :id="ids.timing" data-testid="ai-fallback-timing">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="immediate">{{ $t('admin.inbox.aiFallback.timing.immediate') }}</SelectItem>
              <SelectItem value="after_wait">{{ $t('admin.inbox.aiFallback.timing.afterWait') }}</SelectItem>
            </SelectContent>
          </Select>
          <p v-if="timing === 'immediate'" class="text-xs text-muted-foreground" data-testid="ai-fallback-immediate-help">
            {{ $t('admin.inbox.aiFallback.timing.immediateHelp') }}
          </p>
        </div>

        <div v-if="timing === 'after_wait'" class="space-y-1.5">
          <Label :for="ids.minutes">{{ $t('admin.inbox.aiFallback.afterMinutes') }}</Label>
          <Input
            :id="ids.minutes"
            v-model.number="config.after_minutes"
            type="number"
            min="1"
            max="1440"
            data-testid="ai-fallback-minutes"
            @keydown.enter.prevent="save"
          />
          <p class="text-xs text-muted-foreground">{{ $t('admin.inbox.aiFallback.afterMinutesHelp') }}</p>
        </div>

        <div class="space-y-1.5">
          <Label :for="ids.when">{{ $t('admin.inbox.aiFallback.activeWhen') }}</Label>
          <Select v-model="config.active_when">
            <SelectTrigger :id="ids.when" data-testid="ai-fallback-when">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem v-for="option in whenOptions" :key="option.value" :value="option.value">
                {{ $t(option.label) }}
              </SelectItem>
            </SelectContent>
          </Select>
          <p v-if="whenHelp" class="text-xs text-muted-foreground">{{ $t(whenHelp) }}</p>
        </div>

        <div class="space-y-1.5">
          <Label :for="ids.scope">{{ $t('admin.inbox.aiFallback.scope') }}</Label>
          <Select v-model="config.scope">
            <SelectTrigger :id="ids.scope" data-testid="ai-fallback-scope">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem v-for="option in scopeOptions" :key="option.value" :value="option.value">
                {{ $t(option.label) }}
              </SelectItem>
            </SelectContent>
          </Select>
        </div>
      </div>

      <Button type="button" size="sm" :disabled="saving" data-testid="ai-fallback-save" @click="save">
        {{ $t('globals.messages.save') }}
      </Button>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button } from '@shared-ui/components/ui/button'
import { Input } from '@shared-ui/components/ui/input'
import { Label } from '@shared-ui/components/ui/label'
import { Switch } from '@shared-ui/components/ui/switch'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue
} from '@shared-ui/components/ui/select'
import { handleHTTPError } from '@shared-ui/utils/http.js'
import { useEmitter } from '@/composables/useEmitter'
import { EMITTER_EVENTS } from '@/constants/emitterEvents.js'
import api from '@/api'

const props = defineProps({
  inboxId: { type: Number, required: true }
})

const { t } = useI18n()
const emitter = useEmitter()
const uid = useId()
const ids = {
  enabled: `${uid}-enabled`,
  assistant: `${uid}-assistant`,
  timing: `${uid}-timing`,
  minutes: `${uid}-minutes`,
  when: `${uid}-when`,
  scope: `${uid}-scope`
}

const whenOptions = [
  { value: 'always', label: 'admin.inbox.aiFallback.when.always' },
  { value: 'outside_business_hours', label: 'admin.inbox.aiFallback.when.outsideBusinessHours' },
  { value: 'no_agents_online', label: 'admin.inbox.aiFallback.when.noAgentsOnline' }
]
const scopeOptions = [
  { value: 'unassigned', label: 'admin.inbox.aiFallback.scope.unassigned' },
  { value: 'unanswered', label: 'admin.inbox.aiFallback.scope.unanswered' }
]

const loading = ref(true)
const saving = ref(false)
const assistants = ref([])
const config = ref({
  enabled: false,
  assistant_id: 0,
  after_minutes: 10,
  active_when: 'always',
  scope: 'unassigned'
})

// The select works with strings; the API with numbers, 0 meaning none.
const assistantID = computed({
  get: () => (config.value.assistant_id ? String(config.value.assistant_id) : undefined),
  set: (value) => {
    config.value.assistant_id = Number(value) || 0
  }
})

// 0 minutes means the assistant answers first, as soon as the customer writes. The choice is kept
// apart from the minutes, so clearing the field to type a new number does not switch it.
const DEFAULT_WAIT = 10
const timing = ref('after_wait')
watch(timing, (value) => {
  if (value === 'after_wait' && !(Number(config.value.after_minutes) > 0)) {
    config.value.after_minutes = DEFAULT_WAIT
  }
})

const whenHelp = computed(
  () =>
    ({
      outside_business_hours: 'admin.inbox.aiFallback.whenHelp.outsideBusinessHours',
      no_agents_online: 'admin.inbox.aiFallback.whenHelp.noAgentsOnline'
    })[config.value.active_when]
)

const toastError = (error) =>
  emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
    variant: 'destructive',
    description: handleHTTPError(error).message
  })

const setConfig = (value) => {
  config.value = value
  timing.value = Number(value.after_minutes) === 0 ? 'immediate' : 'after_wait'
}

const load = async () => {
  loading.value = true
  try {
    const [settings, list] = await Promise.all([
      api.getInboxAIFallback(props.inboxId),
      api.getAIAssistantsCompact()
    ])
    setConfig(settings.data.data)
    assistants.value = list.data.data || []
  } catch (error) {
    toastError(error)
  } finally {
    loading.value = false
  }
}

const save = async () => {
  if (saving.value) return
  const minutes = timing.value === 'immediate' ? 0 : Number(config.value.after_minutes)
  if (timing.value === 'after_wait' && !(Number.isInteger(minutes) && minutes >= 1 && minutes <= 1440)) {
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: t('admin.inbox.aiFallback.invalidMinutes', { min: 1, max: 1440 })
    })
    return
  }
  saving.value = true
  try {
    const { data } = await api.updateInboxAIFallback(props.inboxId, {
      ...config.value,
      after_minutes: minutes
    })
    setConfig(data.data)
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, { description: t('globals.messages.savedSuccessfully') })
  } catch (error) {
    toastError(error)
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>
