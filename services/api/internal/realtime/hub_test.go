package realtime

import (
	"encoding/json"
	"testing"
	"time"

	"airtak/services/api/internal/ai"
	"airtak/services/api/internal/config"
	"airtak/services/api/internal/games"
	"airtak/services/api/internal/livekit"
	"airtak/services/api/internal/matchmaking"
	"airtak/services/api/internal/moderation"
	"airtak/services/api/internal/trust"
)

func createTestHub() *Hub {
	cfg := &config.Config{
		JWTSecret:          "test_secret_for_hub_tests_32_bytes!!",
		LiveKitAPIKey:      "devkey",
		LiveKitAPISecret:   "secret012345678901234567890123456789",
		LiveKitHost:        "ws://localhost:7880",
		Environment:        "test",
		CORSAllowedOrigins: "*",
	}

	matchEngine := matchmaking.NewEngine(nil)
	livekitGen := livekit.NewTokenGenerator(cfg)
	aiEngine := ai.NewAssistantEngine()
	gameManager := games.NewGameManager()
	trustEngine := trust.NewTrustEngine()
	modService := moderation.NewModerationService()

	return NewHub(cfg, matchEngine, livekitGen, aiEngine, gameManager, trustEngine, modService)
}

func TestClientChannelCloseSafety(t *testing.T) {
	client := &Client{
		UserID: "user_test_safety_123",
		Send:   make(chan []byte, 10),
	}

	// First CloseSend should succeed
	client.CloseSend()

	// Repeated CloseSend calls must be safe and never panic
	for i := 0; i < 5; i++ {
		client.CloseSend()
	}

	// SendJSON after close must safely return and not panic on closed channel
	client.SendJSON("test:event", map[string]string{"foo": "bar"})
}

func TestDirectCallInviteValidation(t *testing.T) {
	h := createTestHub()
	defer h.MatchEngine.Stop()
	caller := &Client{UserID: "caller", Send: make(chan []byte, 2)}
	callee := &Client{UserID: "callee", Send: make(chan []byte, 2)}
	other := &Client{UserID: "other", Send: make(chan []byte, 2)}
	for _, candidate := range []*Client{caller, callee, other} {
		h.Clients[candidate.UserID] = candidate
	}
	h.PendingInvites["invite"] = &DirectCallInvite{
		CallID: "invite", CallerID: caller.UserID, CalleeID: callee.UserID,
		ExpiresAt: time.Now().Add(time.Minute),
	}

	event := WSMessage{Type: "direct:call_reject", Payload: json.RawMessage(`{"callId":"invite"}`)}
	h.HandleClientMessage(other, event)
	if h.PendingInvites["invite"] == nil || len(caller.Send) != 0 {
		t.Fatal("unrelated client changed the invitation")
	}
	h.HandleClientMessage(callee, event)
	if h.PendingInvites["invite"] != nil || len(caller.Send) != 1 {
		t.Fatal("callee could not decline")
	}
}

func TestMissingSignalIsIgnored(t *testing.T) {
	h := createTestHub()
	defer h.MatchEngine.Stop()
	one := &Client{UserID: "one", ActiveRoom: "room", Send: make(chan []byte, 1)}
	two := &Client{UserID: "two", ActiveRoom: "room", Send: make(chan []byte, 1)}
	h.Clients[one.UserID] = one
	h.Rooms["room"] = map[string]*Client{one.UserID: one, two.UserID: two}
	h.HandleClientMessage(one, WSMessage{Type: "webrtc:signal", Payload: nil})
	h.HandleClientMessage(one, WSMessage{Type: "webrtc:signal", Payload: json.RawMessage("null")})
	if len(two.Send) != 0 {
		t.Fatal("empty signal was forwarded")
	}
}

func TestMysteryProfileRevealsOnlyTheCurrentStage(t *testing.T) {
	user := &Client{UserID: "account", publicID: "room-alias", MysteryLevel: 1,
		profile: matchProfile{Username: "Name", AvatarID: "avatar", CountryCode: "US", SharedInterests: []string{"reading"}},
	}
	view := user.publicProfile()
	if view.ID != "room-alias" || view.AccountID != "" || view.Username != "Stranger" || len(view.SharedInterests) != 0 {
		t.Fatalf("initial profile disclosed account details: %+v", view)
	}
	user.MysteryLevel = 2
	if view = user.publicProfile(); len(view.SharedInterests) != 1 || view.AccountID != "" || view.AvatarID != "" {
		t.Fatalf("interest stage returned the wrong profile: %+v", view)
	}
	user.MysteryLevel = 3
	if view = user.publicProfile(); view.AccountID != "account" || view.ID != "room-alias" {
		t.Fatalf("full profile failed to reveal the account: %+v", view)
	}
}
