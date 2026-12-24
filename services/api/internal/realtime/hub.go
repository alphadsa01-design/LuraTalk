package realtime

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"airtak/services/api/internal/ai"
	"airtak/services/api/internal/auth"
	"airtak/services/api/internal/config"
	"airtak/services/api/internal/database"
	"airtak/services/api/internal/games"
	"airtak/services/api/internal/livekit"
	"airtak/services/api/internal/matchmaking"
	"airtak/services/api/internal/models"
	"airtak/services/api/internal/moderation"
	"airtak/services/api/internal/telemetry"
	"airtak/services/api/internal/topics"
	"airtak/services/api/internal/trust"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

type DirectCallInvite struct {
	CallID    string
	CallerID  string
	CalleeID  string
	RoomName  string
	ExpiresAt time.Time
}

type Hub struct {
	Clients         map[string]*Client            // userID -> *Client
	Rooms           map[string]map[string]*Client // roomName -> userID -> *Client
	PendingInvites  map[string]*DirectCallInvite  // callID -> *DirectCallInvite
	RematchPairs    map[string]time.Time
	RematchVotes    map[string]map[string]bool
	Register        chan *Client
	Unregister      chan *Client
	Broadcast       chan []byte
	MatchEngine     *matchmaking.MatchmakingEngine
	LiveKitTokenGen *livekit.TokenGenerator
	AIEngine        *ai.AssistantEngine
	GameManager     *games.GameManager
	TrustEngine     *trust.TrustEngine
	ModService      *moderation.ModerationService
	Cfg             *config.Config
	mu              sync.RWMutex
	done            chan struct{}
	stopped         chan struct{}
}

func NewHub(
	cfg *config.Config,
	matchEngine *matchmaking.MatchmakingEngine,
	livekitGen *livekit.TokenGenerator,
	aiEngine *ai.AssistantEngine,
	gameManager *games.GameManager,
	trustEngine *trust.TrustEngine,
	modService *moderation.ModerationService,
) *Hub {
	return &Hub{
		Clients:         make(map[string]*Client),
		Rooms:           make(map[string]map[string]*Client),
		PendingInvites:  make(map[string]*DirectCallInvite),
		RematchPairs:    make(map[string]time.Time),
		RematchVotes:    make(map[string]map[string]bool),
		Register:        make(chan *Client),
		Unregister:      make(chan *Client),
		Broadcast:       make(chan []byte),
		done:            make(chan struct{}),
		stopped:         make(chan struct{}),
		MatchEngine:     matchEngine,
		LiveKitTokenGen: livekitGen,
		AIEngine:        aiEngine,
		GameManager:     gameManager,
		TrustEngine:     trustEngine,
		ModService:      modService,
		Cfg:             cfg,
	}
}

func (h *Hub) Run() {
	defer close(h.stopped)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.done:
			return
		case now := <-ticker.C:
			h.mu.Lock()
			h.pruneRematchesLocked(now)
			for id, invite := range h.PendingInvites {
				if time.Now().After(invite.ExpiresAt) {
					h.finishInviteLocked(id, "expired")
				}
			}
			h.mu.Unlock()
		case client := <-h.Register:
			h.mu.Lock()
			old := h.Clients[client.UserID]
			room := ""
			if old != nil && old != client {
				client.queueTicket = old.queueTicket
				room = h.endRoomLocked(old, "connection_replaced")
				old.CloseSend()
				old.Conn.Close()
			}
			h.Clients[client.UserID] = client
			h.mu.Unlock()
			h.finalizeConversation(room)
			client.SendJSON("system:connected", map[string]interface{}{
				"userId": client.UserID, "username": client.Username, "timestamp": time.Now().UnixMilli(),
			})
		case client := <-h.Unregister:
			h.removeClient(client)
		case message := <-h.Broadcast:
			h.mu.RLock()
			for _, client := range h.Clients {
				client.mu.Lock()
				if !client.isClosed {
					select {
					case client.Send <- message:
					default:
					}
				}
				client.mu.Unlock()
			}
			h.mu.RUnlock()
		}
	}
}

func (h *Hub) Stop() {
	close(h.done)
	<-h.stopped
	h.mu.RLock()
	clients := make([]*Client, 0, len(h.Clients))
	for _, client := range h.Clients {
		clients = append(clients, client)
	}
	h.mu.RUnlock()
	for _, client := range clients {
		client.Conn.Close()
		h.removeClient(client)
	}
}

func (h *Hub) removeClient(client *Client) {
	h.mu.Lock()
	client.CloseSend()
	if h.Clients[client.UserID] != client {
		h.mu.Unlock()
		return
	}
	delete(h.Clients, client.UserID)
	h.leaveQueueLocked(client)
	for id, invite := range h.PendingInvites {
		if invite.CallerID == client.UserID || invite.CalleeID == client.UserID {
			h.finishInviteLocked(id, "disconnected")
		}
	}
	room := h.endRoomLocked(client, "client_disconnected")
	h.mu.Unlock()
	h.finalizeConversation(room)
}

func (h *Hub) leaveQueueLocked(client *Client) {
	client.queueTicket = ""
	h.MatchEngine.LeaveQueue(client.UserID)
}

func (h *Hub) endRoomLocked(client *Client, reason string) string {
	room := client.ActiveRoom
	if room == "" {
		return ""
	}
	for _, peer := range h.Rooms[room] {
		peer.ActiveRoom = ""
		if peer != client {
			peer.SendJSON("match:peer_left", map[string]string{"reason": reason, "roomName": room})
		}
	}
	client.ActiveRoom = ""
	delete(h.Rooms, room)
	h.GameManager.EndGame(room)
	return room
}

func (h *Hub) finishInviteLocked(id, reason string) {
	invite := h.PendingInvites[id]
	delete(h.PendingInvites, id)
	if invite == nil {
		return
	}
	if caller := h.Clients[invite.CallerID]; caller != nil && reason != "cancelled" {
		caller.SendJSON("direct:call_rejected", map[string]string{"callId": id, "reason": reason})
	}
	if callee := h.Clients[invite.CalleeID]; callee != nil && reason != "declined" && reason != "blocked" {
		callee.SendJSON("direct:call_cancelled", map[string]string{"callId": id, "callerId": invite.CallerID})
	}
}

// ServeWS upgrades the HTTP request to WebSocket with header-based authentication
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	var token string
	var selectedSubprotocol string

	// 1. Authorization header (e.g. backend / native clients)
	if authH := r.Header.Get("Authorization"); authH != "" {
		parts := strings.Split(authH, " ")
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			token = strings.TrimSpace(parts[1])
		}
	}

	// 2. Sec-WebSocket-Protocol header (browser WebSocket clients)
	if token == "" {
		if protoHeader := r.Header.Get("Sec-WebSocket-Protocol"); protoHeader != "" {
			protocols := strings.Split(protoHeader, ",")
			for i, p := range protocols {
				trimmed := strings.TrimSpace(p)
				if strings.EqualFold(trimmed, "aura-auth") && i+1 < len(protocols) {
					token = strings.TrimSpace(protocols[i+1])
					selectedSubprotocol = "aura-auth"
					break
				} else if len(trimmed) > 20 && strings.Count(trimmed, ".") == 2 {
					// Direct JWT passed as subprotocol
					token = trimmed
					selectedSubprotocol = trimmed
					break
				}
			}
		}
	}

	if protoHeader := r.Header.Get("Sec-WebSocket-Protocol"); protoHeader != "" && selectedSubprotocol == "" {
		protocols := strings.Split(protoHeader, ",")
		for _, p := range protocols {
			trimmed := strings.TrimSpace(p)
			if strings.EqualFold(trimmed, "aura-auth") {
				selectedSubprotocol = "aura-auth"
				break
			}
		}
	}

	if token == "" {
		http.Error(w, "Unauthorized: missing websocket authorization header or protocol", http.StatusUnauthorized)
		return
	}

	claims, err := auth.ValidateJWT(h.Cfg, token)
	if err != nil {
		http.Error(w, "Unauthorized: invalid token", http.StatusUnauthorized)
		return
	}

	userUUID, err := uuid.Parse(claims.UserID)
	if err != nil {
		http.Error(w, "Unauthorized: invalid user ID", http.StatusUnauthorized)
		return
	}

	user, err := auth.GetUserByID(userUUID)
	if err != nil || user == nil || user.IsBanned {
		http.Error(w, "Forbidden: account is suspended", http.StatusForbidden)
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  2048,
		WriteBufferSize: 2048,
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			return h.Cfg.IsOriginAllowed(origin)
		},
	}
	if selectedSubprotocol != "" {
		upgrader.Subprotocols = []string{selectedSubprotocol}
	}
	conn, err := upgrader.Upgrade(w, r, nil)

	if err != nil {
		log.Printf("WS upgrade error: %v", err)
		return
	}

	client := &Client{
		Hub:          h,
		Conn:         conn,
		Send:         make(chan []byte, 256),
		UserID:       claims.UserID,
		Username:     user.Username,
		AvatarID:     user.AvatarID,
		MysteryLevel: 1,
	}

	select {
	case h.Register <- client:
	case <-h.done:
		conn.Close()
		return
	}
	telemetry.Monitor.RecordEvent(telemetry.EventWSConnect)
	telemetry.Monitor.RecordSystemLog("WS", fmt.Sprintf("WebSocket client connected: @%s (ID: %s)", client.Username, client.UserID[:8]), "info")

	go client.WritePump()
	go client.ReadPump()
}

// HandleMatchFound is invoked by the MatchmakingEngine when two users are paired
func (h *Hub) HandleMatchFound(pair *matchmaking.MatchedPair) {
	h.mu.Lock()
	a := h.Clients[pair.TicketA.UserID]
	b := h.Clients[pair.TicketB.UserID]
	readyA := a != nil && a.queueTicket == pair.TicketA.TicketID && a.ActiveRoom == ""
	readyB := b != nil && b.queueTicket == pair.TicketB.TicketID && b.ActiveRoom == ""
	if !readyA || !readyB || h.MatchEngine.IsBlocked(pair.TicketA.UserID, pair.TicketB.UserID) {
		if readyA {
			_ = h.MatchEngine.JoinQueue(pair.TicketA)
		}
		if readyB {
			_ = h.MatchEngine.JoinQueue(pair.TicketB)
		}
		h.mu.Unlock()
		return
	}

	h.openRoomLocked(pair.RoomName, a, b, pair.TicketA.Mode)
	if pair.TicketA.Mode != matchmaking.ModeMystery {
		h.recordRematchPairLocked(a.UserID, b.UserID, pair.MatchedAt)
	}
	var sharedTopic *topics.Topic
	if wanted := pair.TicketA.Preferences.Topic; wanted != "" && wanted == pair.TicketB.Preferences.Topic {
		if item, ok := topics.ByID(wanted); ok {
			sharedTopic = &item
		}
	}
	a.profile = matchProfile{pair.TicketA.Username, pair.TicketA.AvatarID, pair.TicketA.CountryCode, pair.TicketA.Preferences.Mood, pair.TicketA.Preferences.Intention, pair.SharedInterests}
	b.profile = matchProfile{pair.TicketB.Username, pair.TicketB.AvatarID, pair.TicketB.CountryCode, pair.TicketB.Preferences.Mood, pair.TicketB.Preferences.Intention, pair.SharedInterests}
	h.mu.Unlock()

	shared := pair.SharedInterests
	if pair.TicketA.Mode == matchmaking.ModeMystery {
		shared = nil
	}
	iceA, iceB := h.AIEngine.GeneratePairIcebreakers(
		shared, pair.TicketA.Preferences.Intention, pair.TicketA.Preferences.Mood,
		pair.TicketB.Preferences.Intention, pair.TicketB.Preferences.Mood,
	)
	h.publishRoom(pair.RoomName, a, b, pair.TicketA.Mode, iceA, iceB, false, sharedTopic)
}

func (h *Hub) openRoomLocked(room string, a, b *Client, mode matchmaking.MatchMode) {
	h.Rooms[room] = map[string]*Client{a.UserID: a, b.UserID: b}
	for _, client := range []*Client{a, b} {
		h.leaveQueueLocked(client)
		client.ActiveRoom = room
		client.MysteryLevel = 3
		client.publicID = client.UserID
		client.profile = matchProfile{Username: client.Username, AvatarID: client.AvatarID}
		if mode == matchmaking.ModeMystery {
			client.MysteryLevel = 1
			client.publicID = uuid.NewString()
		}
	}
}

func (h *Hub) publishRoom(room string, a, b *Client, mode matchmaking.MatchMode, iceA, iceB string, direct bool, sharedTopic *topics.Topic) {
	conversation := models.Conversation{ID: uuid.New(), RoomName: room, Type: "random_" + string(mode), CreatedAt: time.Now().UTC()}
	if direct {
		conversation.Type = "direct_voice"
	}
	participants := []models.ConversationParticipant{
		{ID: uuid.New(), ConversationID: conversation.ID, UserID: uuid.MustParse(a.UserID), JoinedAt: conversation.CreatedAt},
		{ID: uuid.New(), ConversationID: conversation.ID, UserID: uuid.MustParse(b.UserID), JoinedAt: conversation.CreatedAt},
	}
	if err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&conversation).Error; err != nil {
			return err
		}
		return tx.Create(&participants).Error
	}); err != nil {
		log.Printf("Save conversation: %v", err)
	}

	h.mu.RLock()
	if a.ActiveRoom != room || b.ActiveRoom != room {
		h.mu.RUnlock()
		h.finalizeConversation(room)
		return
	}
	for i, entry := range []struct {
		client, peer *Client
		ice          string
	}{{a, b, iceA}, {b, a, iceB}} {
		name := entry.client.profile.Username
		if mode == matchmaking.ModeMystery {
			name = "Stranger"
		}
		token, _ := h.LiveKitTokenGen.GenerateRoomToken(room, entry.client.publicID, name, true)
		entry.client.SendJSON("match:found", map[string]interface{}{
			"matchId": conversation.ID, "roomName": room, "mode": mode,
			"livekitToken": token, "livekitUrl": h.LiveKitTokenGen.GetLiveKitURL(),
			"isInitiator": i == 0, "peer": entry.peer.publicProfile(), "selfId": entry.client.publicID,
			"icebreakerSuggestion": entry.ice, "topic": sharedTopic,
		})
	}
	h.mu.RUnlock()
}

func (h *Hub) queueClient(client *Client, payload json.RawMessage, event string) {
	var request struct {
		Mode        matchmaking.MatchMode       `json:"mode"`
		Preferences matchmaking.UserPreferences `json:"preferences"`
	}
	if json.Unmarshal(payload, &request) != nil || (request.Mode != matchmaking.ModeVoice && request.Mode != matchmaking.ModeText && request.Mode != matchmaking.ModeMystery) {
		client.SendJSON("queue:status", map[string]string{"status": "error", "message": "Invalid match mode."})
		return
	}
	limit := 12
	if event == "match:next" {
		limit = 24
	}
	if !h.TrustEngine.CheckRateLimit(client.UserID+":"+event, limit, time.Minute) {
		client.SendJSON("queue:status", map[string]string{"status": "error", "message": "Please wait before searching again."})
		return
	}
	user, err := auth.GetUserByID(uuid.MustParse(client.UserID))
	if err != nil || user == nil || user.IsBanned {
		client.SendJSON("queue:status", map[string]string{"status": "error", "message": "Unable to start matchmaking."})
		return
	}
	if !topics.IsToday(request.Preferences.Topic, time.Now()) {
		request.Preferences.Topic = ""
	}
	ticket := matchmaking.MatchTicket{
		TicketID: uuid.NewString(), UserID: client.UserID, Username: user.Username, AvatarID: user.AvatarID,
		Mode: request.Mode, Preferences: request.Preferences, CountryCode: user.CountryCode, TrustScore: user.TrustScore,
	}
	h.mu.Lock()
	if h.Clients[client.UserID] != client {
		h.mu.Unlock()
		return
	}
	room := h.endRoomLocked(client, "requeued")
	client.queueTicket = ticket.TicketID
	if err := h.MatchEngine.JoinQueue(&ticket); err != nil {
		client.queueTicket = ""
		client.SendJSON("queue:status", map[string]string{"status": "error", "message": "Unable to start matchmaking."})
	} else {
		client.SendJSON("queue:status", map[string]string{"status": "queued", "mode": string(request.Mode)})
	}
	h.mu.Unlock()
	telemetry.Monitor.RecordEvent(telemetry.EventMatchQueue)
	h.finalizeConversation(room)
}

func (h *Hub) placeDirectCall(client *Client, payload json.RawMessage) {
	var request struct {
		TargetUserID string `json:"targetUserId"`
	}
	if json.Unmarshal(payload, &request) != nil || !h.TrustEngine.CheckRateLimit(client.UserID+":direct", 10, time.Minute) {
		client.SendJSON("direct:call_failed", map[string]string{"message": "Please wait before calling again."})
		return
	}
	target, err := uuid.Parse(request.TargetUserID)
	if err != nil || target.String() == client.UserID || h.MatchEngine.IsBlocked(client.UserID, target.String()) {
		client.SendJSON("direct:call_failed", map[string]string{"message": "Cannot call this user."})
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	callee := h.Clients[target.String()]
	if h.Clients[client.UserID] != client || callee == nil || client.ActiveRoom != "" || callee.ActiveRoom != "" {
		client.SendJSON("direct:call_failed", map[string]string{"message": "User is offline or busy."})
		return
	}
	for _, invite := range h.PendingInvites {
		if invite.CallerID == client.UserID || invite.CalleeID == client.UserID || invite.CallerID == callee.UserID || invite.CalleeID == callee.UserID {
			client.SendJSON("direct:call_failed", map[string]string{"message": "A call is already ringing."})
			return
		}
	}
	callID := uuid.NewString()
	room := "direct_" + callID
	h.leaveQueueLocked(client)
	h.PendingInvites[callID] = &DirectCallInvite{callID, client.UserID, callee.UserID, room, time.Now().Add(45 * time.Second)}
	callee.SendJSON("direct:incoming_call", map[string]string{
		"callId": callID, "roomName": room, "callerId": client.UserID, "callerName": client.Username, "callerAvatarId": client.AvatarID,
	})
	client.SendJSON("direct:outgoing_ringing", map[string]string{"callId": callID, "targetUserId": callee.UserID})
}

func (h *Hub) directResponse(client *Client, payload json.RawMessage, event string) {
	var request struct {
		CallID       string `json:"callId"`
		TargetUserID string `json:"targetUserId"`
		CallerID     string `json:"callerId"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return
	}
	h.mu.Lock()
	if h.Clients[client.UserID] != client {
		h.mu.Unlock()
		return
	}
	if request.CallID == "" {
		// Cancel can race with receipt of the outgoing ringing event.
		for id, invite := range h.PendingInvites {
			if (event == "direct:call_cancel" && invite.CallerID == client.UserID && invite.CalleeID == request.TargetUserID) ||
				(event == "direct:call_reject" && invite.CalleeID == client.UserID && invite.CallerID == request.CallerID) {
				request.CallID = id
				break
			}
		}
	}
	invite := h.PendingInvites[request.CallID]
	if invite == nil || (event == "direct:call_cancel" && invite.CallerID != client.UserID) ||
		(event != "direct:call_cancel" && invite.CalleeID != client.UserID) {
		h.mu.Unlock()
		return
	}
	if time.Now().After(invite.ExpiresAt) {
		h.finishInviteLocked(invite.CallID, "expired")
		h.mu.Unlock()
		return
	}
	switch event {
	case "direct:call_cancel":
		h.finishInviteLocked(invite.CallID, "cancelled")
	case "direct:call_reject":
		h.finishInviteLocked(invite.CallID, "declined")
	case "direct:call_block":
		h.finishInviteLocked(invite.CallID, "blocked")
		h.mu.Unlock()
		h.blockUser(client, invite.CallerID)
		return
	case "direct:call_accept":
		caller := h.Clients[invite.CallerID]
		if caller == nil || caller.ActiveRoom != "" || client.ActiveRoom != "" || h.MatchEngine.IsBlocked(caller.UserID, client.UserID) {
			h.finishInviteLocked(invite.CallID, "busy")
			h.mu.Unlock()
			client.SendJSON("direct:call_failed", map[string]string{"message": "Call is no longer available."})
			return
		}
		delete(h.PendingInvites, invite.CallID)
		h.openRoomLocked(invite.RoomName, caller, client, matchmaking.ModeVoice)
		h.mu.Unlock()
		h.publishRoom(invite.RoomName, caller, client, matchmaking.ModeVoice, "", "", true, nil)
		return
	}
	h.mu.Unlock()
}

func (h *Hub) resolvePeer(room, target string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, peer := range h.Rooms[room] {
		if peer.publicID == target {
			return peer.UserID
		}
	}
	return target
}

func (h *Hub) blockUser(client *Client, target string) {
	blocker, errA := uuid.Parse(client.UserID)
	blocked, errB := uuid.Parse(target)
	if errA != nil || errB != nil {
		return
	}
	if _, err := h.ModService.BlockUser(blocker, blocked); err != nil {
		client.SendJSON("safety:alert", map[string]string{"message": "Could not block this user. Please try again."})
		return
	}
	h.MatchEngine.AddBlock(blocker.String(), blocked.String())
	h.mu.Lock()
	room := ""
	if h.Rooms[client.ActiveRoom][blocked.String()] != nil {
		room = h.endRoomLocked(client, "blocked")
	}
	h.mu.Unlock()
	h.finalizeConversation(room)
}

func (h *Hub) HandleClientMessage(client *Client, msg WSMessage) {
	h.mu.RLock()
	current := h.Clients[client.UserID] == client
	room, publicID, level := client.ActiveRoom, client.publicID, client.MysteryLevel
	profile := client.publicProfile()
	h.mu.RUnlock()
	if !current {
		return
	}
	switch msg.Type {
	case "queue:join", "match:next":
		h.queueClient(client, msg.Payload, msg.Type)
	case "queue:leave":
		h.mu.Lock()
		if h.Clients[client.UserID] == client {
			h.leaveQueueLocked(client)
		}
		h.mu.Unlock()
		client.SendJSON("queue:status", map[string]string{"status": "idle"})
	case "call:end":
		var request struct {
			RoomName string `json:"roomName"`
		}
		if json.Unmarshal(msg.Payload, &request) != nil || request.RoomName != room || room == "" {
			return
		}
		h.mu.Lock()
		ended := ""
		if client.ActiveRoom == room {
			ended = h.endRoomLocked(client, "hung_up")
		}
		h.mu.Unlock()
		h.finalizeConversation(ended)
	case "direct:call":
		h.placeDirectCall(client, msg.Payload)
	case "direct:call_accept", "direct:call_reject", "direct:call_cancel", "direct:call_block":
		h.directResponse(client, msg.Payload, msg.Type)
	case "chat:send":
		if room == "" {
			return
		}
		var payload struct {
			ID                string `json:"id"`
			Content           string `json:"content"`
			SourceLang        string `json:"sourceLang"`
			TargetLang        string `json:"targetLang"`
			EnableTranslation bool   `json:"enableTranslation"`
		}
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			return
		}

		// Enforce max message length and clean null bytes
		cleanContent := strings.ReplaceAll(payload.Content, "\x00", "")
		cleanContent = strings.TrimSpace(cleanContent)
		if cleanContent == "" {
			return
		}
		if utf8.RuneCountInString(cleanContent) > 1000 {
			cleanContent = string([]rune(cleanContent)[:1000])
		}

		// Rate limiting check
		if !h.TrustEngine.CheckRateLimit(client.UserID, 20, time.Minute) {
			client.SendJSON("safety:alert", map[string]string{
				"message": "You are sending messages too fast. Please slow down.",
			})
			return
		}

		// Sanitize links, phishing, and spam
		sanitizedContent, _ := h.TrustEngine.SanitizeMessage(cleanContent)

		var translatedContent string
		var isTranslated bool
		if payload.EnableTranslation && payload.TargetLang != "" {
			t, err := h.AIEngine.TranslateMessage(sanitizedContent, payload.SourceLang, payload.TargetLang)
			translatedContent = t
			isTranslated = err == nil && t != sanitizedContent
		}

		msgID := payload.ID
		if msgID == "" {
			msgID = uuid.New().String()
		}

		chatMsg := map[string]interface{}{
			"id":                msgID,
			"conversationId":    room,
			"senderId":          publicID,
			"senderName":        profile.Username,
			"content":           sanitizedContent,
			"isTranslated":      isTranslated,
			"translatedContent": translatedContent,
			"timestamp":         time.Now().UnixMilli(),
		}

		h.broadcastToRoomExcept(room, client.UserID, "chat:message", chatMsg)

	case "rematch:vote":
		h.handleRematchVote(client, msg.Payload)
	case "chat:typing":
		if room != "" {
			h.broadcastToRoomExcept(room, client.UserID, "chat:typing", map[string]interface{}{
				"userId":   publicID,
				"isTyping": true,
			})
		}

	case "webrtc:signal":
		if room != "" {
			var raw map[string]interface{}
			if err := json.Unmarshal(msg.Payload, &raw); err == nil && raw != nil && raw["roomName"] == room {
				raw["fromUserId"] = publicID
				h.broadcastToRoomExcept(room, client.UserID, "webrtc:signal", raw)
			}
		}

	case "mystery:reveal_request":
		h.mu.Lock()
		if room == "" || client.ActiveRoom != room || level >= 3 {
			h.mu.Unlock()
			return
		}
		client.MysteryLevel++
		revealed := client.publicProfile()
		if revealed.MysteryLevel == 3 {
			for _, member := range h.Rooms[room] {
				if member != client && member.MysteryLevel == 3 {
					h.recordRematchPairLocked(client.UserID, member.UserID, time.Now())
				}
			}
		}
		h.mu.Unlock()
		if revealed.MysteryLevel == 3 && database.DB != nil {
			database.DB.Model(&models.ConversationParticipant{}).
				Where("user_id = ? AND conversation_id IN (?)", client.UserID, database.DB.Model(&models.Conversation{}).Select("id").Where("room_name = ?", room)).
				Update("profile_revealed_at", time.Now().UTC())
		}
		h.broadcastToRoomExcept(room, client.UserID, "mystery:update", revealed)
		client.SendJSON("mystery:self_update", map[string]int{"mysteryLevel": revealed.MysteryLevel})

	case "game:action":
		if room == "" {
			return
		}
		var payload struct {
			ActionType string                 `json:"actionType"` // "start", "move", "vote", "answer", "reset"
			GameType   games.GameType         `json:"gameType"`
			Data       map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			return
		}

		h.mu.RLock()
		if h.Rooms[room][client.UserID] != client {
			h.mu.RUnlock()
			return
		}
		var session *games.GameSession
		if payload.ActionType == "start" {
			for _, peer := range h.Rooms[room] {
				if peer != client {
					session = h.GameManager.StartGame(room, payload.GameType, publicID, peer.publicID, payload.Data)
					break
				}
			}
		} else {
			session, _ = h.GameManager.HandleAction(room, publicID, payload.ActionType, payload.Data)
		}
		h.mu.RUnlock()
		if session != nil {
			h.broadcastToRoom(room, "game:update", session)
		}

	case "safety:block":
		var payload struct {
			BlockedUserID string `json:"blockedUserId"`
		}
		if json.Unmarshal(msg.Payload, &payload) == nil {
			h.blockUser(client, h.resolvePeer(room, payload.BlockedUserID))
		}

	case "safety:report":
		var payload struct {
			ReportedUserID string `json:"reportedUserId"`
			Reason         string `json:"reason"`
			Description    string `json:"description"`
		}
		if err := json.Unmarshal(msg.Payload, &payload); err == nil && payload.ReportedUserID != "" {
			reporterUUID, err1 := uuid.Parse(client.UserID)
			reportedUUID, err2 := uuid.Parse(h.resolvePeer(room, payload.ReportedUserID))
			if err1 != nil || err2 != nil || reporterUUID == reportedUUID {
				client.SendJSON("safety:alert", map[string]string{
					"message": "Invalid report submission.",
				})
				return
			}

			_, isNew, err := h.ModService.CreateReport(reporterUUID, reportedUUID, nil, payload.Reason, payload.Description)
			if err == nil && isNew {
				h.TrustEngine.UpdateTrustScore(reportedUUID, -20, "report_received")
				telemetry.Monitor.RecordEvent(telemetry.EventUserReport)
			}

			client.SendJSON("safety:alert", map[string]string{
				"message": "Report submitted. Our moderation team is reviewing this.",
			})
		}

	case "friend:request":
		if room != "" {
			h.mu.RLock()
			revealed := true
			for _, member := range h.Rooms[room] {
				if member.MysteryLevel < 3 {
					revealed = false
					break
				}
			}
			h.mu.RUnlock()
			if !revealed {
				return
			}
		}
		var payload struct {
			FriendID string `json:"friendId"`
		}
		if err := json.Unmarshal(msg.Payload, &payload); err == nil && payload.FriendID != "" {
			userUUID, err1 := uuid.Parse(client.UserID)
			friendUUID, err2 := uuid.Parse(payload.FriendID)

			if err1 == nil && err2 == nil && userUUID != friendUUID {
				if !h.ModService.IsBlocked(userUUID, friendUUID) {
					// Check if reciprocal pending request already exists (mutual friend match)
					var reverseReq models.Friendship
					if err := database.DB.Where("user_id = ? AND friend_id = ? AND status = 'pending'", friendUUID, userUUID).First(&reverseReq).Error; err == nil {
						// Mutual add! Accept both sides
						reverseReq.Status = "accepted"
						database.DB.Save(&reverseReq)

						var myReciprocal models.Friendship
						if err := database.DB.Where("user_id = ? AND friend_id = ?", userUUID, friendUUID).First(&myReciprocal).Error; err != nil {
							myReciprocal = models.Friendship{
								ID:        uuid.New(),
								UserID:    userUUID,
								FriendID:  friendUUID,
								Status:    "accepted",
								CreatedAt: time.Now().UTC(),
							}
							database.DB.Create(&myReciprocal)
						} else {
							myReciprocal.Status = "accepted"
							database.DB.Save(&myReciprocal)
						}

						// Notify both users in real-time
						h.mu.RLock()
						targetClient, exists := h.Clients[payload.FriendID]
						h.mu.RUnlock()
						if exists && targetClient != nil {
							targetClient.SendJSON("friend:update", map[string]interface{}{
								"status":   "accepted",
								"friendId": client.UserID,
							})
							targetClient.SendJSON("friend:accepted", map[string]interface{}{
								"friendId": client.UserID,
								"username": client.Username,
							})
						}

						client.SendJSON("friend:update", map[string]interface{}{
							"status":   "accepted",
							"friendId": payload.FriendID,
						})
						client.SendJSON("friend:accepted", map[string]interface{}{
							"friendId": payload.FriendID,
						})
						return
					}

					var existing models.Friendship
					if err := database.DB.Where("user_id = ? AND friend_id = ?", userUUID, friendUUID).First(&existing).Error; err != nil {
						reqFriendship := models.Friendship{
							ID:        uuid.New(),
							UserID:    userUUID,
							FriendID:  friendUUID,
							Status:    "pending",
							CreatedAt: time.Now().UTC(),
						}
						database.DB.Create(&reqFriendship)
					}

					// Notify recipient live if online
					h.mu.RLock()
					targetClient, exists := h.Clients[payload.FriendID]
					h.mu.RUnlock()
					if exists && targetClient != nil {
						targetClient.SendJSON("friend:request_received", map[string]interface{}{
							"fromUserId":   client.UserID,
							"fromUsername": client.Username,
							"fromAvatarId": client.AvatarID,
						})
						targetClient.SendJSON("friend:update", map[string]interface{}{
							"status":   "pending",
							"friendId": client.UserID,
						})
					}

					client.SendJSON("friend:request_sent", map[string]string{
						"status":   "pending",
						"friendId": payload.FriendID,
					})
					client.SendJSON("friend:update", map[string]interface{}{
						"status":   "pending",
						"friendId": payload.FriendID,
					})
				}
			}
		}
	}
}

func (h *Hub) broadcastToRoom(roomName, msgType string, payload interface{}) {
	h.mu.RLock()
	roomClients, exists := h.Rooms[roomName]
	if !exists {
		h.mu.RUnlock()
		return
	}
	clientsList := make([]*Client, 0, len(roomClients))
	for _, c := range roomClients {
		clientsList = append(clientsList, c)
	}
	h.mu.RUnlock()

	for _, c := range clientsList {
		c.SendJSON(msgType, payload)
	}
}

func (h *Hub) broadcastToRoomExcept(roomName, exceptUserID, msgType string, payload interface{}) {
	h.mu.RLock()
	roomClients, exists := h.Rooms[roomName]
	if !exists {
		h.mu.RUnlock()
		return
	}
	clientsList := make([]*Client, 0, len(roomClients))
	for uid, c := range roomClients {
		if uid != exceptUserID {
			clientsList = append(clientsList, c)
		}
	}
	h.mu.RUnlock()

	for _, c := range clientsList {
		c.SendJSON(msgType, payload)
	}
}

func (h *Hub) IsUserOnline(userID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.Clients[userID]
	return ok
}

func (h *Hub) GetOnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.Clients)
}

func (h *Hub) GetActiveRoomsCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.Rooms)
}

func (h *Hub) GetRoomParticipantCount(roomName string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if clients, exists := h.Rooms[roomName]; exists {
		return len(clients)
	}
	return 0
}

func (h *Hub) DisconnectUser(userID string) {
	h.mu.RLock()
	client := h.Clients[userID]
	h.mu.RUnlock()
	if client != nil {
		client.Conn.Close()
		h.removeClient(client)
	}
}

func (h *Hub) finalizeConversation(roomName string) {
	if roomName == "" || database.DB == nil {
		return
	}
	var conv models.Conversation
	if err := database.DB.First(&conv, "room_name = ?", roomName).Error; err == nil {
		if conv.EndedAt == nil {
			now := time.Now().UTC()
			duration := int(now.Sub(conv.CreatedAt).Seconds())
			if duration < 0 {
				duration = 0
			}
			database.DB.Model(&conv).Where("ended_at IS NULL").Updates(map[string]interface{}{
				"ended_at":         now,
				"duration_seconds": duration,
			})
		}
	}
}
