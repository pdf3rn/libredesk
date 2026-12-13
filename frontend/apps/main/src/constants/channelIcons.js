import { MessageSquare, Webhook, Facebook, Instagram } from 'lucide-vue-next'
import WhatsAppIcon from '@main/components/icons/WhatsAppIcon.vue'
import TelegramIcon from '@main/components/icons/TelegramIcon.vue'
import XIcon from '@main/components/icons/XIcon.vue'
import TikTokIcon from '@main/components/icons/TikTokIcon.vue'

export const CHANNEL_ICONS = {
  livechat: MessageSquare,
  whatsapp: WhatsAppIcon,
  telegram: TelegramIcon,
  api: Webhook,
  messenger: Facebook,
  instagram: Instagram,
  x: XIcon,
  tiktok: TikTokIcon
}
