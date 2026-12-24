# AirTalk WebSocket Real-Time Protocol Specification

Native development uses `ws://localhost:8080/ws`. Browser clients offer the WebSocket subprotocols `aura-auth` and the session JWT. Native clients can also send an `Authorization: Bearer` header. Deployments use a same-origin `wss://` connection.

All messages follow the envelope format:
```json
{
  "type": "event:name",
  "payload": { ... }
}
```

---

## 1. Client → Server Events

| Event Type | Payload Fields | Description |
|---|---|---|
| `queue:join` | `mode`, `preferences` | Enters matchmaking queue |
| `queue:leave` | `{}` | Leaves matchmaking queue |
| `match:next` | `mode`, `preferences` | Skips current match & immediately re-queues |
| `direct:call` | `targetUserId` | Requests a short-lived invitation |
| `direct:call_accept`, `direct:call_reject`, `direct:call_block`, `direct:call_cancel` | `callId` | Responds to the authenticated user’s invitation |
| `call:end` | `roomName` | Ends the current call |
| `webrtc:signal` | `roomName`, `type`, event fields | Relays local WebRTC signaling within the current room |
| `chat:send` | `content`, `sourceLang`, `targetLang`, `enableTranslation` | Sends in-call chat message |
| `chat:typing` | `{}` | Broadcasts typing indicator to peer |
| `mystery:reveal_request` | `{}` | Shares the caller’s next profile stage with the peer |
| `game:action` | `actionType`, `gameType`, `data` | Sends move, vote, or answer in mini-game |
| `friend:request` | `friendId` | Sends mutual friend request |
| `safety:block` | `blockedUserId` | Blocks user and immediately disconnects |
| `safety:report` | `reportedUserId`, `reason`, `description` | Submits moderation report |
| `rematch:vote` | `peerId`, `liked` | Private "Talk again?" vote after a random call. Only valid for a pair matched in the last 30 minutes; `liked: false` withdraws a vote. The peer is never told about a one-sided vote |

---

## 2. Server → Client Events

| Event Type | Payload Fields | Description |
|---|---|---|
| `system:connected` | `userId`, `username`, `timestamp` | Connection handshake confirmed |
| `queue:status` | `status`, `mode`, `message` | Queue status update |
| `match:found` | `matchId`, `roomName`, `mode`, `selfId`, `livekitToken`, `livekitUrl`, `peer`, `icebreakerSuggestion` | Match paired successfully |
| `match:peer_left` | `roomName`, `reason` | Peer left or skipped |
| `chat:message` | `id`, `conversationId`, `senderId`, `senderName`, `content`, `isTranslated`, `translatedContent`, `timestamp` | Broadcasts text chat message |
| `mystery:update` | `id`, `mysteryLevel`, fields visible at that stage | Peer profile updated |
| `mystery:self_update` | `mysteryLevel` | Confirms your own profile reveal |
| `game:update` | `gameId`, `gameType`, `turn`, `status`, `board`, `scores`, `customData` | Synchronized game state |
| `friend:update` | `status`, `friendId`, `message` | Friend request accepted |
| `safety:alert` | `message` | Safety notification or rate limit warning |
| `rematch:waiting` | `peerId` | Your ❤️ vote was saved; waiting to see if the peer feels the same (sent only to the voter) |
| `rematch:mutual` | `peer` (`id`, `username`, `avatarId`) | Both users voted ❤️ — an accepted friendship was created for both |
