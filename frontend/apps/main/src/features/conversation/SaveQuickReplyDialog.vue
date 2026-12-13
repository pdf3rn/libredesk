<template>
  <Dialog v-model:open="open">
    <DialogContent class="sm:max-w-md">
      <DialogHeader>
        <DialogTitle>{{ t('quickReply.saveAs') }}</DialogTitle>
        <DialogDescription>{{ t('quickReply.saveAsHelp') }}</DialogDescription>
      </DialogHeader>
      <form class="grid gap-4" @submit.prevent="save">
        <label class="grid gap-1 text-sm">
          {{ t('globals.terms.name') }}
          <Input v-model="name" required maxlength="140" autofocus />
        </label>
        <label class="grid gap-1 text-sm">
          {{ t('quickReply.shortcut') }} ({{ t('globals.terms.optional', 1) }})
          <div class="flex items-center gap-1">
            <span class="font-mono text-muted-foreground">/</span>
            <Input v-model="shortcut" maxlength="26" placeholder="envio" />
          </div>
          <span v-if="shortcutInvalid" class="text-xs text-destructive">{{
            t('macro.invalidShortcut')
          }}</span>
        </label>
        <DialogFooter>
          <Button type="button" variant="outline" @click="open = false">
            {{ t('globals.messages.cancel') }}
          </Button>
          <Button type="submit" :isLoading="saving" :disabled="!name.trim() || shortcutInvalid">
            {{ t('globals.messages.save') }}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button } from '@shared-ui/components/ui/button'
import { Input } from '@shared-ui/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle
} from '@shared-ui/components/ui/dialog'
import { handleHTTPError } from '@shared-ui/utils/http.js'
import { useEmitter } from '@main/composables/useEmitter'
import { EMITTER_EVENTS } from '@main/constants/emitterEvents.js'
import { useMacroStore } from '@main/stores/macro'
import { useUserStore } from '@main/stores/user'
import { SHORTCUT_PATTERN, normalizeShortcut } from '@main/features/conversation/quickReplies'
import api from '@main/api'

// The message being written becomes a personal quick reply of the agent.
const open = defineModel('open', { default: false })
const props = defineProps({
  content: { type: String, default: '' }
})

const { t } = useI18n()
const emitter = useEmitter()
const macroStore = useMacroStore()
const userStore = useUserStore()
const name = ref('')
const shortcut = ref('')
const saving = ref(false)

const shortcutInvalid = computed(() => {
  const value = normalizeShortcut(shortcut.value)
  return value !== '' && !SHORTCUT_PATTERN.test(value)
})

watch(open, (isOpen) => {
  if (!isOpen) return
  name.value = ''
  shortcut.value = ''
})

const save = async () => {
  saving.value = true
  try {
    await api.createMacro({
      name: name.value.trim(),
      shortcut: normalizeShortcut(shortcut.value),
      message_content: props.content,
      visibility: 'user',
      user_id: String(userStore.userID),
      visible_when: ['replying', 'starting_conversation', 'adding_private_note'],
      actions: []
    })
    macroStore.clearCache()
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, { description: t('quickReply.saved') })
    open.value = false
  } catch (error) {
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: handleHTTPError(error).message
    })
  } finally {
    saving.value = false
  }
}
</script>
