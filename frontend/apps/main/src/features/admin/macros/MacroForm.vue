<template>
  <Spinner v-if="formLoading"></Spinner>
  <form @submit="onSubmit" class="space-y-6 w-full" :class="{ 'opacity-50': formLoading }">
    <FormField v-slot="{ componentField }" name="name">
      <FormItem>
        <FormLabel>{{ t('globals.terms.name') }} </FormLabel>
        <FormControl>
          <Input type="text" placeholder="" v-bind="componentField" />
        </FormControl>
        <FormMessage />
      </FormItem>
    </FormField>

    <FormGrid>
      <FormField v-slot="{ componentField }" name="shortcut">
        <FormItem>
          <FormLabel
            >{{ t('quickReply.shortcut') }} ({{ t('globals.terms.optional', 1) }})</FormLabel
          >
          <FormControl>
            <div class="flex items-center gap-1">
              <span class="font-mono text-muted-foreground">/</span>
              <Input type="text" placeholder="envio" maxlength="26" v-bind="componentField" />
            </div>
          </FormControl>
          <FormDescription>{{ t('quickReply.shortcutHelp') }}</FormDescription>
          <FormMessage />
        </FormItem>
      </FormField>

      <FormField v-slot="{ componentField }" name="category">
        <FormItem>
          <FormLabel
            >{{ t('quickReply.category') }} ({{ t('globals.terms.optional', 1) }})</FormLabel
          >
          <FormControl>
            <Input type="text" :maxlength="MAX_CATEGORY_LENGTH" v-bind="componentField" />
          </FormControl>
          <FormMessage />
        </FormItem>
      </FormField>
    </FormGrid>

    <FormField v-slot="{ componentField }" name="message_content">
      <FormItem>
        <div class="flex items-center gap-1">
          <FormLabel>{{ t('admin.macro.messageContent') }}</FormLabel>
          <MessageVariablesHelp />
        </div>
        <FormControl>
          <div class="box p-2 h-96 min-h-96">
            <Editor
              v-model:htmlContent="componentField.modelValue"
              @update:htmlContent="(value) => componentField.onChange(value)"
              :placeholder="t('editor.newLine')"
              :insertContent="insertText"
              :autoFocus="false"
            />
          </div>
        </FormControl>
        <div class="flex flex-wrap items-center gap-2">
          <DropdownMenu>
            <DropdownMenuTrigger as-child>
              <Button type="button" variant="outline" size="sm">
                <Braces class="size-4" />
                {{ t('quickReply.insertVariable') }}
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" class="max-h-72 overflow-y-auto">
              <DropdownMenuItem
                v-for="name in QUICK_REPLY_VARIABLES"
                :key="name"
                @select="insertVariable(name)"
              >
                <span class="font-mono text-xs">{{ variableToken(name) }}</span>
              </DropdownMenuItem>
              <DropdownMenuItem @select="insertVariable('contact.attr.key')">
                <span class="font-mono text-xs">{{ variableToken('contact.attr.key') }}</span>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <Button type="button" variant="outline" size="sm" @click="fileInput?.click()">
            <Paperclip class="size-4" />
            {{ t('quickReply.addFiles') }}
          </Button>
          <input ref="fileInput" type="file" multiple class="hidden" @change="handleFileUpload" />
        </div>
        <FormDescription>{{ t('quickReply.variablesHelp') }}</FormDescription>
        <ReplyBoxAttachmentPreview
          v-if="mediaFiles.length > 0 || uploadingFiles.length > 0"
          :attachments="mediaFiles"
          :uploadingFiles="uploadingFiles"
          :onDelete="handleFileDelete"
        />
        <FormMessage />
      </FormItem>
    </FormField>

    <FormField
      v-slot="{ componentField }"
      name="actions"
      :validate-on-blur="false"
      :validate-on-change="false"
    >
      <FormItem>
        <FormLabel>
          {{ t('globals.terms.action', 2) }} ({{ t('globals.terms.optional', 1) }})
        </FormLabel>
        <FormControl>
          <ActionBuilder
            v-model:actions="componentField.modelValue"
            :config="actionConfig"
            @update:actions="(value) => componentField.onChange(value)"
          />
        </FormControl>
        <FormMessage />
      </FormItem>
    </FormField>

    <FormGrid>
      <FormField v-slot="{ componentField, handleChange }" name="visible_when">
        <FormItem>
          <FormLabel>{{ t('globals.messages.visibleWhen') }}</FormLabel>
          <FormControl>
            <SelectTag
              :items="[
                { label: t('globals.messages.replying'), value: 'replying' },
                {
                  label: t('actions.startingConversation'),
                  value: 'starting_conversation'
                },
                {
                  label: t('actions.addingPrivateNotes'),
                  value: 'adding_private_note'
                }
              ]"
              v-model="componentField.modelValue"
              @update:modelValue="handleChange"
            />
          </FormControl>
          <FormMessage />
        </FormItem>
      </FormField>

      <FormField v-slot="{ componentField }" name="inbox_ids">
        <FormItem>
          <FormLabel>{{ t('quickReply.inboxes') }}</FormLabel>
          <FormControl>
            <SelectTag
              name="inbox_ids"
              :items="inboxStore.options"
              :placeholder="t('quickReply.allInboxes')"
              v-model="componentField.modelValue"
              @update:modelValue="(value) => componentField.onChange(value)"
            />
          </FormControl>
          <FormDescription>{{ t('quickReply.inboxesHelp') }}</FormDescription>
          <FormMessage />
        </FormItem>
      </FormField>

      <FormField
        v-if="!personal"
        v-slot="{ componentField }"
        name="visibility"
        :validate-on-blur="false"
        :validate-on-change="false"
        :validate-on-input="false"
        :validate-on-mount="false"
        :validate-on-model-update="false"
      >
        <FormItem>
          <FormLabel>{{ t('globals.terms.visibility') }}</FormLabel>
          <FormControl>
            <Select v-bind="componentField">
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  <SelectItem value="all">{{ t('sharedView.allAgents') }}</SelectItem>
                  <SelectItem value="team">{{ t('globals.terms.team') }}</SelectItem>
                  <SelectItem value="user">{{ t('globals.terms.agent') }}</SelectItem>
                </SelectGroup>
              </SelectContent>
            </Select>
          </FormControl>
          <FormMessage />
        </FormItem>
      </FormField>

      <FormField
        v-if="!personal && form.values.visibility === 'team'"
        v-slot="{ componentField }"
        name="team_id"
      >
        <FormItem>
          <FormLabel>{{ t('globals.terms.team') }}</FormLabel>
          <FormControl>
            <SelectTeamCombobox v-bind="componentField" />
          </FormControl>
          <FormMessage />
        </FormItem>
      </FormField>

      <FormField
        v-if="!personal && form.values.visibility === 'user'"
        v-slot="{ componentField }"
        name="user_id"
      >
        <FormItem>
          <FormLabel>{{ t('globals.terms.agent') }}</FormLabel>
          <FormControl>
            <SelectAgentCombobox v-bind="componentField" />
          </FormControl>
          <FormMessage />
        </FormItem>
      </FormField>
    </FormGrid>
    <Button type="submit" :isLoading="isLoading">{{ submitLabel }}</Button>
  </form>
</template>

<script setup>
import MessageVariablesHelp from '@main/components/editor/MessageVariablesHelp.vue'
import FormGrid from '@shared-ui/components/FormGrid.vue'
import { ref, watch, computed, nextTick, onMounted } from 'vue'
import { Braces, Paperclip } from 'lucide-vue-next'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger
} from '@shared-ui/components/ui/dropdown-menu'
import ReplyBoxAttachmentPreview from '@/features/conversation/message/attachment/ReplyBoxAttachmentPreview.vue'
import { useFileUpload } from '@main/composables/useFileUpload'
import { useInboxStore } from '@main/stores/inbox'
import { useUserStore } from '@main/stores/user'
import { QUICK_REPLY_VARIABLES, normalizeShortcut } from '@main/features/conversation/quickReplies'
import { useForm } from 'vee-validate'
import { toTypedSchema } from '@shared-ui/lib/zodSchema'
import { Button } from '@shared-ui/components/ui/button/index.js'
import { Spinner } from '@shared-ui/components/ui/spinner/index.js'
import { Input } from '@shared-ui/components/ui/input/index.js'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
  FormDescription
} from '@shared-ui/components/ui/form/index.js'
import ActionBuilder from '@/features/admin/macros/ActionBuilder.vue'
import { useConversationFilters } from '@main/composables/useConversationFilters.js'
import { getTextFromHTML } from '@shared-ui/utils/string'
import { createFormSchema, MAX_CATEGORY_LENGTH } from './formSchema.js'
import SelectAgentCombobox from '@main/components/combobox/SelectAgentCombobox.vue'
import SelectTeamCombobox from '@main/components/combobox/SelectTeamCombobox.vue'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
  SelectTag
} from '@shared-ui/components/ui/select/index.js'
import { useI18n } from 'vue-i18n'
import Editor from '@main/components/editor/ConversationEditor.vue'

const { macroActions } = useConversationFilters()
const { t } = useI18n()
const formLoading = ref(false)
const props = defineProps({
  initialValues: {
    type: Object,
    default: () => ({})
  },
  submitForm: {
    type: Function,
    required: true
  },
  submitLabel: {
    type: String,
    default: ''
  },
  isLoading: {
    type: Boolean,
    default: false
  },
  // A personal quick reply of the agent: no visibility fields, always theirs.
  personal: {
    type: Boolean,
    default: false
  }
})

const inboxStore = useInboxStore()
const userStore = useUserStore()
onMounted(() => inboxStore.fetchInboxes())

// The macro's files are uploaded for macros and become its own when it is saved.
const fileInput = ref(null)
const { uploadingFiles, handleFileUpload, handleFileDelete, mediaFiles, setMediaFiles } =
  useFileUpload({ linkedModel: 'macros' })

// Variables go in at the cursor; the value is cleared so the same one can go in again.
const insertText = ref('')
const variableToken = (name) => `{{${name}}}`
const insertVariable = async (name) => {
  insertText.value = variableToken(name)
  await nextTick()
  insertText.value = ''
}

const submitLabel = computed(() => {
  return (
    props.submitLabel ||
    (props.initialValues.id ? t('globals.messages.save') : t('globals.messages.create'))
  )
})
const form = useForm({
  validationSchema: toTypedSchema(createFormSchema(t)),
  initialValues: {
    visible_when: props.initialValues.visible_when || [
      'replying',
      'starting_conversation',
      'adding_private_note'
    ],
    visibility: props.personal ? 'user' : props.initialValues.visibility || 'all',
    user_id: props.personal ? String(userStore.userID) : undefined,
    shortcut: '',
    category: '',
    inbox_ids: []
  }
})

const actionConfig = ref({
  actions: macroActions,
  typePlaceholder: t('placeholders.selectAction'),
  valuePlaceholder: t('placeholders.selectValue'),
  addButtonText: t('actions.addAction')
})

const onSubmit = form.handleSubmit(async (values) => {
  // If the text of HTML is empty then set the HTML to empty string
  const textContent = getTextFromHTML(values.message_content)
  if (textContent.length === 0) {
    values.message_content = ''
  }
  props.submitForm({
    ...values,
    shortcut: normalizeShortcut(values.shortcut || ''),
    category: (values.category || '').trim(),
    inbox_ids: (values.inbox_ids || []).map(Number),
    attachment_ids: mediaFiles.value.map((f) => f.id),
    ...(props.personal
      ? { visibility: 'user', user_id: String(userStore.userID), team_id: null }
      : {})
  })
})

watch(
  () => props.initialValues,
  (newValues) => {
    if (Object.keys(newValues).length === 0) return
    form.setValues(
      {
        ...newValues,
        shortcut: newValues.shortcut || '',
        category: newValues.category || '',
        inbox_ids: (newValues.inbox_ids || []).map(String)
      },
      false
    )
    setMediaFiles([...(newValues.attachments || [])])
  },
  { immediate: true }
)
</script>
