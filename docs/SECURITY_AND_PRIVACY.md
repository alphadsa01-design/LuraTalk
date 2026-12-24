# AirTalk Security and Privacy

Anonymous sign-in creates an account ID and signed session token without requiring an email address or phone number. Production must provide its own session and administrator keys.

The signaling server sees chat text so it can apply moderation and optional phrase translation. The base deployment does not record audio or create voice transcripts. PostgreSQL stores account data, friendship state, moderation records, and call history. A participant can hide their own history entry. Uploaded media lives on the local upload volume and is served to anyone who has its URL.

Mystery calls use room-scoped aliases for signaling, chat, games, and media identities. A user chooses when to share interests and when to disclose their account profile. An unrevealed partner’s account profile does not appear in the other participant’s server history.

Blocking persists the relationship and prevents future direct or random matches between the accounts. Server-verified invitations bind call responses to their participants. Moderation bans disable new authenticated requests and close the active WebSocket. The deployment uses a separate admin key for moderation routes.

The public deployment uses HTTPS and WSS at the proxy. The Go API accepts browser requests only from configured origins. It trusts forwarded IP information only from configured proxy CIDRs.
