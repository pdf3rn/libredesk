// formatChannelIdentity returns how a contact's channel identity is shown to agents.
// API inbox identities are stored as "<inbox id>:<identifier>" and shown without the prefix.
export function formatChannelIdentity(identity) {
  if (!identity) return ''
  const id = identity.identifier || ''
  // WhatsApp identifies who hides their number by a user ID such as "CO.123".
  if (identity.channel === 'whatsapp') return /^\d+$/.test(id) ? '+' + id : id
  if (identity.channel === 'api') return id.slice(id.indexOf(':') + 1)
  return id
}
