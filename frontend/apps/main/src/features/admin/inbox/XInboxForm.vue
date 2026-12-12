<template>
  <form @submit="onSubmit" class="space-y-6 w-full">
    <div
      v-if="initialValues?.token_invalid"
      class="box border-destructive/40 bg-destructive/5 p-3 text-sm flex items-start gap-2"
    >
      <TriangleAlert class="size-4 mt-0.5 text-destructive shrink-0" />
      <span>{{ $t('admin.inbox.x.tokenInvalid') }}</span>
    </div>

    <div
      v-if="availability && !availability.available"
      class="box border-destructive/40 bg-destructive/5 p-3 text-sm flex items-start gap-2"
      data-testid="x-unavailable"
    >
      <TriangleAlert class="size-4 mt-0.5 text-destructive shrink-0" />
      <span>{{ $t('admin.inbox.x.error.unavailable') }}</span>
    </div>

    <div
      class="box border-amber-500/40 bg-amber-500/5 p-4 text-sm space-y-2"
      data-testid="x-warning"
    >
      <p class="flex items-center gap-2 font-medium">
        <TriangleAlert class="size-4 text-amber-600 shrink-0" />
        {{ $t('admin.inbox.x.warning.title') }}
      </p>
      <ul class="list-disc pl-6 space-y-1 text-muted-foreground">
        <li>{{ $t('admin.inbox.x.warning.cost') }}</li>
        <li>{{ $t('admin.inbox.x.warning.encryption') }}</li>
        <li>{{ $t('admin.inbox.x.warning.app') }}</li>
        <li>{{ $t('admin.inbox.x.warning.publicURL') }}</li>
        <li>{{ $t('admin.inbox.x.warning.textOnly') }}</li>
      </ul>
    </div>

    <FormField v-slot="{ componentField }" name="name">
      <FormItem>
        <FormLabel>{{ $t('globals.terms.name') }}</FormLabel>
        <FormControl>
          <Input type="text" placeholder="" v-bind="componentField" />
        </FormControl>
        <FormMessage />
      </FormItem>
    </FormField>

    <FormField v-slot="{ componentField, handleChange }" name="enabled">
      <FormItem>
        <SwitchField
          :title="$t('globals.terms.enabled')"
          :checked="componentField.modelValue"
          @update:checked="handleChange"
        />
      </FormItem>
    </FormField>

    <FormField v-slot="{ componentField, handleChange }" name="prompt_tags_on_reply">
      <FormItem>
        <SwitchField
          :title="$t('admin.inbox.promptTagsOnReply')"
          :description="$t('admin.inbox.promptTagsOnReply.description')"
          :checked="componentField.modelValue"
          @update:checked="handleChange"
        />
      </FormItem>
    </FormField>

    <div class="max-w-xl">
      <FormField v-slot="{ componentField }" name="reopen_window_hours">
        <FormItem>
          <FormLabel>{{ $t('admin.inbox.whatsapp.reopenWindow') }}</FormLabel>
          <FormControl>
            <Input type="number" min="0" placeholder="48" v-bind="componentField" />
          </FormControl>
          <FormDescription>
            {{ $t('admin.inbox.whatsapp.reopenWindow.description') }}
          </FormDescription>
          <FormMessage />
        </FormItem>
      </FormField>
    </div>

    <div class="box p-4 space-y-4">
      <h3 class="ui-heading">{{ $t('admin.inbox.x.app') }}</h3>
      <p class="ui-description flex items-start gap-1.5">
        <Lightbulb class="size-4 mt-0.5 shrink-0" />
        <span>{{ $t('admin.inbox.x.app.description') }}</span>
      </p>
      <div v-if="callbackURL" class="max-w-xl space-y-2">
        <Label>{{ $t('admin.inbox.x.callbackURL') }}</Label>
        <div class="flex items-center gap-2">
          <Input :model-value="callbackURL" readonly class="font-mono text-xs" />
          <CopyButton :text="callbackURL" />
        </div>
      </div>
      <div class="max-w-xl">
        <FormField v-slot="{ componentField }" name="config.client_id">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.x.clientID') }}</FormLabel>
            <FormControl>
              <Input type="text" autocomplete="off" v-bind="componentField" />
            </FormControl>
            <FormMessage />
          </FormItem>
        </FormField>
      </div>
      <div class="max-w-xl">
        <FormField v-slot="{ componentField }" name="config.client_secret">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.x.clientSecret') }}</FormLabel>
            <FormControl>
              <Input type="password" autocomplete="off" v-bind="componentField" />
            </FormControl>
            <FormDescription>{{ $t('admin.inbox.x.clientSecret.description') }}</FormDescription>
            <FormMessage />
          </FormItem>
        </FormField>
      </div>
      <div class="max-w-xl">
        <FormField v-slot="{ componentField }" name="config.bearer_token">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.x.bearerToken') }}</FormLabel>
            <FormControl>
              <Input type="password" autocomplete="off" v-bind="componentField" />
            </FormControl>
            <FormDescription>{{ $t('admin.inbox.x.bearerToken.description') }}</FormDescription>
            <FormMessage />
          </FormItem>
        </FormField>
      </div>
    </div>

    <div class="box p-4 space-y-5" data-testid="x-setup">
      <h3 class="ui-heading">{{ $t('admin.inbox.x.setup') }}</h3>
      <p v-if="isNewForm" class="ui-description">{{ $t('admin.inbox.x.afterCreate') }}</p>
      <template v-else>
        <!-- 1. The account that answers. -->
        <div class="space-y-2">
          <div class="flex items-center gap-2 font-medium text-sm">
            <StepMark :done="status.connected" :n="1" />
            {{ $t('admin.inbox.x.step.connect') }}
          </div>
          <p class="ui-description pl-7">
            <template v-if="status.connected">
              {{ $t('admin.inbox.x.connectedAs', { username: '@' + status.username }) }}
            </template>
            <template v-else>{{ $t('admin.inbox.x.step.connect.description') }}</template>
          </p>
          <div class="pl-7">
            <Button
              type="button"
              variant="outline"
              size="sm"
              :is-loading="busy === 'connect'"
              :disabled="!!busy"
              data-testid="x-connect"
              @click="connect"
            >
              {{ status.connected ? $t('admin.inbox.x.reconnect') : $t('admin.inbox.x.connect') }}
            </Button>
          </div>
        </div>

        <!-- 2. The account's X Chat keys. -->
        <div class="space-y-2">
          <div class="flex items-center gap-2 font-medium text-sm">
            <StepMark :done="status.has_keys" :n="2" />
            {{ $t('admin.inbox.x.step.keys') }}
          </div>
          <p class="ui-description pl-7">
            {{
              status.has_keys
                ? $t('admin.inbox.x.step.keys.done')
                : $t('admin.inbox.x.step.keys.description')
            }}
          </p>
          <div v-if="status.connected && status.has_keys && !changingKeys" class="pl-7">
            <button
              type="button"
              class="text-xs underline text-muted-foreground"
              @click="changingKeys = true"
            >
              {{ $t('admin.inbox.x.changeKeys') }}
            </button>
          </div>
          <div v-else-if="status.connected" class="pl-7 space-y-3 max-w-xl">
            <template v-if="!useBlob">
              <div class="flex items-center gap-2">
                <Input
                  v-model="pin"
                  type="password"
                  inputmode="numeric"
                  autocomplete="off"
                  :placeholder="$t('admin.inbox.x.pin')"
                  class="max-w-48"
                  data-testid="x-pin"
                />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  :is-loading="busy === 'keys'"
                  :disabled="!!busy || !pin.trim()"
                  @click="saveKeys({ pin })"
                >
                  {{ $t('admin.inbox.x.unlock') }}
                </Button>
              </div>
              <p class="text-xs text-muted-foreground">{{ $t('admin.inbox.x.pin.description') }}</p>
            </template>
            <template v-else>
              <Textarea
                v-model="keyBlob"
                rows="3"
                class="font-mono text-xs"
                :placeholder="$t('admin.inbox.x.keyBlob')"
                data-testid="x-key-blob"
              />
              <div class="flex items-center gap-2">
                <Input
                  v-model="keyVersion"
                  type="text"
                  :placeholder="$t('admin.inbox.x.keyVersion')"
                  class="max-w-48"
                />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  :is-loading="busy === 'keys'"
                  :disabled="!!busy || !keyBlob.trim()"
                  data-testid="x-save-keys"
                  @click="saveKeys({ key_blob: keyBlob, key_version: keyVersion })"
                >
                  {{ $t('globals.messages.save') }}
                </Button>
              </div>
            </template>
            <button
              type="button"
              class="text-xs underline text-muted-foreground"
              data-testid="x-toggle-blob"
              @click="useBlob = !useBlob"
            >
              {{ useBlob ? $t('admin.inbox.x.usePin') : $t('admin.inbox.x.useBlob') }}
            </button>
          </div>
        </div>

        <!-- 3. Start receiving. -->
        <div class="space-y-2">
          <div class="flex items-center gap-2 font-medium text-sm">
            <StepMark :done="status.receiving" :n="3" />
            {{ $t('admin.inbox.x.step.activate') }}
          </div>
          <p class="ui-description pl-7">
            {{
              status.receiving
                ? $t('admin.inbox.x.step.activate.done')
                : $t('admin.inbox.x.step.activate.description')
            }}
          </p>
          <div v-if="webhookURL" class="pl-7 max-w-xl space-y-2">
            <Label>{{ $t('admin.inbox.x.webhookURL') }}</Label>
            <div class="flex items-center gap-2">
              <Input :model-value="webhookURL" readonly class="font-mono text-xs" />
              <CopyButton :text="webhookURL" />
            </div>
          </div>
          <div class="pl-7">
            <Button
              type="button"
              variant="outline"
              size="sm"
              :is-loading="busy === 'activate'"
              :disabled="!!busy || !status.connected || !status.has_keys"
              data-testid="x-activate"
              @click="activate"
            >
              {{ status.receiving ? $t('admin.inbox.x.reactivate') : $t('admin.inbox.x.activate') }}
            </Button>
          </div>
        </div>
      </template>
    </div>

    <Button type="submit" :is-loading="isLoading" :disabled="isLoading">
      {{ submitLabel }}
    </Button>
  </form>
</template>

<script setup>
import { computed, h, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useForm } from 'vee-validate'
import { toTypedSchema } from '@shared-ui/lib/zodSchema'
import * as z from 'zod'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
  FormDescription
} from '@shared-ui/components/ui/form/index.js'
import { Input } from '@shared-ui/components/ui/input/index.js'
import { Textarea } from '@shared-ui/components/ui/textarea/index.js'
import { Label } from '@shared-ui/components/ui/label'
import SwitchField from '@shared-ui/components/SwitchField.vue'
import { Button } from '@shared-ui/components/ui/button/index.js'
import CopyButton from '@/components/button/CopyButton.vue'
import { Check, Lightbulb, TriangleAlert } from 'lucide-vue-next'
import api from '@/api'
import { EMITTER_EVENTS } from '@/constants/emitterEvents.js'
import { useEmitter } from '@/composables/useEmitter'
import { handleHTTPError } from '@shared-ui/utils/http.js'
import { useI18n } from 'vue-i18n'

const props = defineProps({
  initialValues: { type: Object, default: () => ({}) },
  submitForm: { type: Function, required: true },
  submitLabel: { type: String, default: '' },
  isNewForm: { type: Boolean, default: false },
  isLoading: { type: Boolean, default: false }
})

const { t } = useI18n()
const emitter = useEmitter()
const route = useRoute()
const router = useRouter()

// StepMark shows a step's number, or a check once it is done.
const StepMark = (p) =>
  h(
    'span',
    {
      class:
        'inline-flex size-5 items-center justify-center rounded-full text-xs shrink-0 ' +
        (p.done ? 'bg-primary text-primary-foreground' : 'border text-muted-foreground')
    },
    p.done ? [h(Check, { class: 'size-3' })] : String(p.n)
  )
StepMark.props = ['done', 'n']

const availability = ref(null)
const status = ref({ connected: false, has_keys: false, receiving: false, username: '' })
const webhookURL = ref('')
const callbackURL = computed(() => availability.value?.callback_url || '')
const busy = ref('')
const pin = ref('')
const useBlob = ref(false)
const keyBlob = ref('')
const keyVersion = ref('')
const changingKeys = ref(false)
const inboxID = computed(() => props.initialValues?.id)

const submitLabel = computed(
  () =>
    props.submitLabel ||
    (props.isNewForm ? t('globals.messages.create') : t('globals.messages.save'))
)

const toastError = (error) =>
  emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
    variant: 'destructive',
    description: handleHTTPError(error).message
  })

const applyStatus = (data) => {
  if (!data) return
  status.value = data
  webhookURL.value = data.webhook_url || ''
}

const refreshStatus = async () => {
  if (!inboxID.value) return
  try {
    applyStatus((await api.getXStatus(inboxID.value)).data.data)
  } catch (error) {
    toastError(error)
  }
}

const connect = async () => {
  busy.value = 'connect'
  try {
    const resp = await api.authorizeX(inboxID.value)
    window.location.href = resp.data.data
  } catch (error) {
    toastError(error)
    busy.value = ''
  }
}

const saveKeys = async (body) => {
  busy.value = 'keys'
  try {
    applyStatus((await api.setXKeys(inboxID.value, body)).data.data)
    pin.value = ''
    keyBlob.value = ''
    changingKeys.value = false
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, { description: t('admin.inbox.x.keysSaved') })
  } catch (error) {
    toastError(error)
  } finally {
    pin.value = ''
    busy.value = ''
  }
}

const activate = async () => {
  busy.value = 'activate'
  try {
    applyStatus((await api.activateX(inboxID.value)).data.data)
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, { description: t('admin.inbox.x.activated') })
  } catch (error) {
    toastError(error)
  } finally {
    busy.value = ''
  }
}

onMounted(async () => {
  try {
    availability.value = (await api.getXAvailability()).data.data
  } catch {
    availability.value = null
  }
  // Back from X's consent page.
  const result = route.query.x
  if (result) {
    if (result === 'connected') {
      emitter.emit(EMITTER_EVENTS.SHOW_TOAST, { description: t('admin.inbox.x.connected') })
    } else {
      emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
        variant: 'destructive',
        description: t('admin.inbox.x.connectFailed')
      })
    }
    const query = { ...route.query }
    delete query.x
    router.replace({ query })
  }
})

watch(inboxID, refreshStatus, { immediate: true })

const required = t('globals.messages.required')
const schema = z.object({
  name: z.string().min(1, required),
  enabled: z.boolean().optional(),
  prompt_tags_on_reply: z.boolean().optional(),
  reopen_window_hours: z.coerce.number().int().min(0).optional(),
  config: z.object({
    client_id: z.string().trim().min(1, required),
    client_secret: z.string().trim().min(1, required),
    bearer_token: z.string().trim().min(1, required)
  })
})

const form = useForm({
  validationSchema: toTypedSchema(schema),
  initialValues: {
    name: '',
    enabled: true,
    prompt_tags_on_reply: false,
    reopen_window_hours: 48,
    config: { client_id: '', client_secret: '', bearer_token: '' }
  }
})

const onSubmit = form.handleSubmit(async (values) => {
  await props.submitForm(values)
})

watch(
  () => props.initialValues,
  (newValues) => {
    if (Object.keys(newValues).length === 0) return
    form.setValues(
      {
        name: newValues.name || '',
        enabled: newValues.enabled ?? true,
        prompt_tags_on_reply: !!newValues.prompt_tags_on_reply,
        reopen_window_hours: newValues.reopen_window_hours ?? 0,
        config: {
          client_id: newValues.config?.client_id || '',
          client_secret: newValues.config?.client_secret || '',
          bearer_token: newValues.config?.bearer_token || ''
        }
      },
      false
    )
  },
  { deep: true, immediate: true }
)
</script>
