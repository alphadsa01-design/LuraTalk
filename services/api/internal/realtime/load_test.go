package realtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"airtak/services/api/internal/ai"
	"airtak/services/api/internal/auth"
	"airtak/services/api/internal/config"
	"airtak/services/api/internal/database"
	"airtak/services/api/internal/games"
	"airtak/services/api/internal/livekit"
	"airtak/services/api/internal/matchmaking"
	"airtak/services/api/internal/models"
	"airtak/services/api/internal/moderation"
	"airtak/services/api/internal/trust"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// This exercises authenticated connections, queueing, persisted matches and
// call-event delivery. The test does not open microphones or send media.
func TestRealtime1500Connections(t *testing.T) {
	if os.Getenv("AIRTAK_LOAD_TEST") != "1" {
		t.Skip("set AIRTAK_LOAD_TEST=1 to run the socket load test")
	}
	const count = 1500
	previousDB := database.DB
	cfg := &config.Config{
		DatabaseURL: os.Getenv("AIRTAK_TEST_DATABASE_URL"),
		JWTSecret:   "local-integration-test-key-at-least-32-bytes",
	}
	if cfg.DatabaseURL == "" {
		cfg.DatabaseURL = filepath.Join(t.TempDir(), "realtime.db")
	}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sqlDB.Close()
		database.DB = previousDB
	})

	var hub *Hub
	engine := matchmaking.NewEngine(func(pair *matchmaking.MatchedPair) { hub.HandleMatchFound(pair) })
	defer engine.Stop()
	hub = NewHub(cfg, engine, livekit.NewTokenGenerator(cfg), ai.NewAssistantEngine(),
		games.NewGameManager(), trust.NewTrustEngine(), moderation.NewModerationService())
	go hub.Run()
	defer hub.Stop()
	server := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
	defer server.Close()
	wsURL := strings.Replace(server.URL, "http:", "ws:", 1)

	users := make([]models.User, count)
	for i := range users {
		users[i] = models.User{ID: uuid.New(), IsAnonymous: true, Username: fmt.Sprintf("load_user_%d", i), TrustScore: 100}
	}
	if err := db.CreateInBatches(&users, 100).Error; err != nil {
		t.Fatal(err)
	}
	connections := make([]*websocket.Conn, count)
	errs := make(chan error, count)
	burst := make(chan struct{}, 48)
	var wg sync.WaitGroup
	opened := time.Now()
	for i, user := range users {
		wg.Go(func() {
			burst <- struct{}{}
			defer func() { <-burst }()
			token, err := auth.GenerateJWT(cfg, user.ID.String(), user.Username, true, time.Now().Add(time.Hour))
			if err != nil {
				errs <- err
				return
			}
			dialer := websocket.Dialer{
				HandshakeTimeout: 15 * time.Second,
				Subprotocols:     []string{"aura-auth", token},
			}
			conn, response, err := dialer.Dial(wsURL, nil)
			if err != nil {
				errs <- err
				return
			}
			connections[i] = conn
			protocols := response.Header.Values("Sec-WebSocket-Protocol")
			if len(protocols) != 1 || protocols[0] != "aura-auth" {
				errs <- fmt.Errorf("connection %d returned %d subprotocol headers", i, len(protocols))
				return
			}
			var msg WSMessage
			conn.SetReadDeadline(time.Now().Add(15 * time.Second))
			if err := conn.ReadJSON(&msg); err != nil || msg.Type != "system:connected" {
				errs <- fmt.Errorf("connection %d handshake event %q: %v", i, msg.Type, err)
			}
		})
	}
	wg.Wait()
	defer func() {
		for _, conn := range connections {
			if conn != nil {
				conn.Close()
			}
		}
		deadline := time.Now().Add(20 * time.Second)
		for hub.GetOnlineCount() != 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if len(errs) > 0 {
		t.Fatalf("%d connection errors, first: %v", len(errs), <-errs)
	}
	if online := hub.GetOnlineCount(); online != count {
		t.Fatalf("online = %d, want %d", online, count)
	}

	connected := time.Since(opened)
	started := time.Now()
	conversationIDs := make([]string, count)
	for i, conn := range connections {
		wg.Go(func() {
			conn.SetReadDeadline(time.Now().Add(30 * time.Second))
			if err := conn.WriteJSON(WSMessage{Type: "queue:join", Payload: json.RawMessage(`{"mode":"text","preferences":{"nativeLanguage":"en"}}`)}); err != nil {
				errs <- err
				return
			}
			for {
				var msg WSMessage
				if err := conn.ReadJSON(&msg); err != nil {
					errs <- fmt.Errorf("connection %d waiting for match: %w", i, err)
					return
				}
				if msg.Type == "match:found" {
					var payload struct {
						MatchID string `json:"matchId"`
					}
					if err := json.Unmarshal(msg.Payload, &payload); err != nil || payload.MatchID == "" {
						errs <- fmt.Errorf("connection %d received an invalid match", i)
						return
					}
					conversationIDs[i] = payload.MatchID
					return
				}
			}
		})
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("%d matchmaking errors, first: %v", len(errs), <-errs)
	}
	pairs := make(map[string]int, count/2)
	for _, id := range conversationIDs {
		pairs[id]++
	}
	if len(pairs) != count/2 {
		t.Fatalf("unique pairs = %d, want %d", len(pairs), count/2)
	}
	for id, users := range pairs {
		if users != 2 {
			t.Fatalf("match %s reached %d users", id, users)
		}
	}
	matchedDuration := time.Since(started)
	var persisted int64
	if err := db.Model(&models.ConversationParticipant{}).Count(&persisted).Error; err != nil || persisted != count {
		t.Fatalf("persisted %d participant rows, want %d: %v", persisted, count, err)
	}
	t.Logf("%d concurrent sockets connected in %v, all matched in %v", count, connected, matchedDuration)
}
