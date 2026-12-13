<template>
  <form @submit="onSubmit" class="space-y-6 w-full">
    <div
      v-if="initialValues?.token_invalid"
      class="box border-destructive/40 bg-destructive/5 p-3 text-sm flex items-start gap-2"
    >
      <TriangleAlert class="size-4 mt-0.5 text-destructive shrink-0" />
      <span>{{ $t('admin.inbox.tiktok.tokenInvalid') }}</span>
    </div>

    <div
      class="box border-amber-500/40 bg-amber-500/5 p-4 text-sm space-y-2"
      data-testid="tiktok-warning"
    >
      <p class="flex items-center gap-2 font-medium">
        <TriangleAlert class="size-4 text-amber-600 shrink-0" />
        {{ $t('admin.inbox.tiktok.warning.title') }}
      </p>
      <ul class="list-disc pl-6 space-y-1 text-muted-foreground">
        <li>{{ $t('admin.inbox.tiktok.warning.account') }}</li>
        <li>{{ $t('admin.inbox.tiktok.warning.regions') }}</li>
        <li>{{ $t('admin.inbox.tiktok.warning.review') }}</li>
        <li>{{ $t('admin.inbox.tiktok.warning.window') }}</li>
        <li>{{ $t('admin.inbox.tiktok.warning.content') }}</li>
        <li>{{ $t('admin.inbox.tiktok.warning.publicURL') }}</li>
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
      <h3 class="ui-heading">{{ $t('admin.inbox.tiktok.app') }}</h3>
      <p class="ui-description flex items-start gap-1.5">
        <Lightbulb class="size-4 mt-0.5 shrink-0" />
        <span>{{ $t('admin.inbox.tiktok.app.description') }}</span>
      </p>
      <div v-if="callbackURL" class="max-w-xl space-y-2">
        <Label>{{ $t('admin.inbox.tiktok.callbackURL') }}</Label>
        <div class="flex items-center gap-2">
          <Input :model-value="callbackURL" readonly class="font-mono text-xs" />
          <CopyButton :text="callbackURL" />
        </div>
      </div>
      <div v-if="webhookURL" class="max-w-xl space-y-2">
        <Label>{{ $t('admin.inbox.tiktok.webhookURL') }}</Label>
        <div class="flex items-center gap-2">
          <Input :model-value="webhookURL" readonly class="font-mono text-xs" />
          <CopyButton :text="webhookURL" />
        </div>
        <p class="text-xs text-muted-foreground">
          {{ $t('admin.inbox.tiktok.webhookURL.description') }}
        </p>
      </div>
      <div class="max-w-xl">
        <FormField v-slot="{ componentField }" name="config.client_id">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.tiktok.clientID') }}</FormLabel>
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
            <FormLabel>{{ $t('admin.inbox.tiktok.clientSecret') }}</FormLabel>
            <FormControl>
              <Input type="password" autocomplete="off" v-bind="componentField" />
            </FormControl>
            <FormDescription>{{
              $t('admin.inbox.tiktok.clientSecret.description')
            }}</FormDescription>
            <FormMessage />
          </FormItem>
        </FormField>
      </div>
      <div class="max-w-xl">
        <FormField v-slot="{ componentField }" name="config.authorize_url">
          <FormItem>
            <FormLabel>{{ $t('admin.inbox.tiktok.authorizeURL') }}</FormLabel>
            <FormControl>
              <Input type="url" autocomplete="off" placeholder="https://" v-bind="componentField" />
            </FormControl>
            <FormDescription>{{
              $t('admin.inbox.tiktok.authorizeURL.description')
            }}</FormDescription>
            <FormMessage />
          </FormItem>
        </FormField>
      </div>
    </div>

    <div class="box p-4 space-y-3" data-testid="tiktok-setup">
      <h3 class="ui-heading">{{ $t('admin.inbox.tiktok.account') }}</h3>
      <p v-if="isNewForm" class="ui-description">{{ $t('admin.inbox.tiktok.afterCreate') }}</p>
      <template v-else>
        <p class="ui-description" data-testid="tiktok-status">
          <template v-if="status.connected">
            {{ $t('admin.inbox.tiktok.connectedAs', { account: accountName }) }}
          </template>
          <template v-else>{{ $t('admin.inbox.tiktok.connect.description') }}</template>
        </p>
        <Button
          type="button"
          variant="outline"
          size="sm"
          :is-loading="busy"
          :disabled="busy"
          data-testid="tiktok-connect"
          @click="connect"
        >
          {{
            status.connected ? $t('admin.inbox.tiktok.reconnect') : $t('admin.inbox.tiktok.connect')
          }}
        </Button>
      </template>
    </div>

    <Button type="submit" :is-loading="isLoading" :disabled="isLoading">
      {{ submitLabel }}
    </Button>
  </form>
</template>

<script setup>
import { computed, onMounted, ref, watch } from 'vue'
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
import { Label } from '@shared-ui/components/ui/label'
import SwitchField from '@shared-ui/components/SwitchField.vue'
import { Button } from '@shared-ui/components/ui/button/index.js'
import CopyButton from '@/components/button/CopyButton.vue'
import { Lightbulb, TriangleAlert } from 'lucide-vue-next'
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

const status = ref({ connected: false, username: '', display_name: '' })
const webhookURL = ref('')
const callbackURL = ref('')
const busy = ref(false)
const inboxID = computed(() => props.initialValues?.id)

const accountName = computed(() => {
  const { username, display_name: name } = status.value
  if (name && username) return `${name} (@${username})`
  return name || (username ? '@' + username : status.value.business_id || '')
})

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
  if ('connected' in data) status.value = data
  webhookURL.value = data.webhook_url || webhookURL.value
  callbackURL.value = data.callback_url || callbackURL.value
}

const refreshStatus = async () => {
  if (!inboxID.value) return
  try {
    applyStatus((await api.getTikTokStatus(inboxID.value)).data.data)
  } catch (error) {
    toastError(error)
  }
}

const connect = async () => {
  busy.value = true
  try {
    const resp = await api.authorizeTikTok(inboxID.value)
    window.location.href = resp.data.data
  } catch (error) {
    toastError(error)
    busy.value = false
  }
}

onMounted(async () => {
  try {
    const info = (await api.getTikTokInfo()).data.data
    webhookURL.value = webhookURL.value || info.webhook_url || ''
    callbackURL.value = callbackURL.value || info.callback_url || ''
  } catch {
    // The status call fills these in for an existing inbox.
  }
  // Back from TikTok's authorization page.
  const result = route.query.tiktok
  if (result) {
    if (result === 'connected') {
      emitter.emit(EMITTER_EVENTS.SHOW_TOAST, { description: t('admin.inbox.tiktok.connected') })
    } else {
      emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
        variant: 'destructive',
        description: t('admin.inbox.tiktok.connectFailed')
      })
    }
    const query = { ...route.query }
    delete query.tiktok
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
    authorize_url: z
      .string()
      .trim()
      .min(1, required)
      .refine((v) => /^https?:\/\/\S+$/i.test(v), t('admin.inbox.tiktok.error.authorizeURL'))
  })
})

const form = useForm({
  validationSchema: toTypedSchema(schema),
  initialValues: {
    name: '',
    enabled: true,
    prompt_tags_on_reply: false,
    reopen_window_hours: 48,
    config: { client_id: '', client_secret: '', authorize_url: '' }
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
          authorize_url: newValues.config?.authorize_url || ''
        }
      },
      false
    )
  },
  { deep: true, immediate: true }
)
</script>
