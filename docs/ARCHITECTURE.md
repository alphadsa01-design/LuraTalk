# AirTalk Architecture & Engineering Design

The browser uses Next.js for the interface. Caddy proxies the web app, Go API, and self-hosted LiveKit signaling through one origin.

```text
Browser ── HTTPS / WSS ── Caddy ── Next.js
                           ├────── Go HTTP API and WebSocket hub ── PostgreSQL
                           └────── LiveKit signaling
Browser ── WebRTC media ────────── LiveKit SFU
```

The Go process holds presence, room membership, pending invites, recent matches, and the queue. The database stores accounts, moderation data, conversations, and history preferences. One Go instance coordinates a deployment. Eight workers handle matched-pair notifications and persistence. The client loads the LiveKit library only when starting a media call.

## 2. Matchmaking Algorithm Math

The matchmaking engine pairs users based on a multi-dimensional score function:

$$Score(A, B) = W_{lang} \cdot C_{language} + W_{int} \cdot C_{interest} + W_{intent} \cdot C_{intention} + W_{mood} \cdot C_{mood} + W_{trust} \cdot C_{trust} - Penalty_{recent} - Penalty_{block}$$

### Weights & Parameters
1. **Language Compatibility ($C_{language} \in [0, 30]$)**:
   - Same native language: $+30$ pts.
   - Target practice overlap (User A wants to practice User B's native language): $+25$ pts.
   - Shared target language: $+20$ pts.
2. **Interest Similarity ($C_{interest} \in [0, 30]$)**:
   - Jaccard similarity index: $\frac{|A \cap B|}{|A \cup B|} \times 30$ pts.
3. **Intention Match ($C_{intent} \in [0, 20]$)**:
   - Identical intention (e.g. "Deep conversation", "Gaming", "Language"): $+20$ pts.
   - Casual fallback: $+10$ pts.
4. **Mood Harmony ($C_{mood} \in [0, 15]$)**:
   - Same mood: $+15$ pts.
   - Harmonic pairs (Chill ↔ Deep, Curious ↔ Talkative): $+12$ pts.
5. **Trust Score Factor ($C_{trust} \in [0, 10]$)**:
   - High-trust pool normalization: $\frac{Trust_A + Trust_B}{200} \times 10$ pts.
6. **Hard Penalties**:
   - Blocked relationship: $-\infty$ (Prohibits matching permanently).
   - Matched within last 30 minutes: $-50$ pts.

---

## 3. Mystery Match Progression

1. The server assigns a room-scoped alias and displays the participant as Stranger.
2. A participant can choose to share their common interests.
3. A participant can choose to reveal their username, account ID, avatar, and available profile fields. The alias stays stable for chat and games.

The other participant's server history becomes visible when the partner reveals their identity. History deletion hides a row for its owner and preserves the participation record.

## 4. Abuse prevention

The API verifies session and ban state against the database on new connections. WebSocket messages are bounded, checked against current room or invite state, and subject to rate limits. A successful moderation ban updates the account and closes its WebSocket. Blocks persist in PostgreSQL and are loaded into the matchmaking process at startup.
