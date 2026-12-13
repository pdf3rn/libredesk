import { Extension } from '@tiptap/vue-3'
import Suggestion from '@tiptap/suggestion'
import { PluginKey } from '@tiptap/pm/state'
import QuickReplyList from './QuickReplyList.vue'
import { createSuggestionRenderer } from './suggestionRenderer'

export const QuickReplyPluginKey = new PluginKey('quickReply')

// "/" at the start of a line or after a space lists the quick replies; picking one hands it to
// the editor's owner, which fills it in. "/" inside a word or a link does not open the list.
export const quickReplySuggestion = {
  char: '/',
  pluginKey: QuickReplyPluginKey,
  allowSpaces: false,
  allow: ({ editor }) => editor.options.editorProps?.quickRepliesEnabled?.() ?? false,
  items: async ({ query, editor }) =>
    (await editor.options.editorProps?.getQuickReplies?.(query)) ?? [],
  command: ({ editor, range, props }) =>
    editor.options.editorProps?.onQuickReply?.(props, { editor, range }),
  render: () => createSuggestionRenderer(QuickReplyList)
}

export const QuickReplies = Extension.create({
  name: 'quickReplies',
  addProseMirrorPlugins() {
    return [Suggestion({ editor: this.editor, ...quickReplySuggestion })]
  }
})
