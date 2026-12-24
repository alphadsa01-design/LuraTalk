package livekit

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"airtak/services/api/internal/config"

	"github.com/livekit/protocol/auth"
	lk "github.com/livekit/protocol/livekit"
	"github.com/twitchtv/twirp"
)

type TokenGenerator struct {
	cfg     *config.Config
	service lk.RoomService
}

func NewTokenGenerator(cfg *config.Config) *TokenGenerator {
	generator := &TokenGenerator{cfg: cfg}
	if endpoint, err := url.Parse(cfg.LiveKitInternalHost); err == nil && endpoint.Host != "" {
		if endpoint.Scheme == "ws" {
			endpoint.Scheme = "http"
		}
		if endpoint.Scheme == "wss" {
			endpoint.Scheme = "https"
		}
		generator.service = lk.NewRoomServiceProtobufClient(endpoint.String(), &http.Client{Timeout: 3 * time.Second})
	}
	return generator
}

func (tg *TokenGenerator) GenerateRoomToken(roomName, participantIdentity, participantName string, isPublisher bool) (string, error) {
	if tg.cfg.LiveKitHost == "" {
		return "", nil
	}
	at := auth.NewAccessToken(tg.cfg.LiveKitAPIKey, tg.cfg.LiveKitAPISecret)

	grant := &auth.VideoGrant{
		RoomJoin:       true,
		Room:           roomName,
		CanPublish:     &isPublisher,
		CanSubscribe:   new(true),
		CanPublishData: new(false),
	}

	if isPublisher {
		grant.CanPublishSources = []string{"microphone", "screen_share"}
	}
	at.AddGrant(grant).
		SetIdentity(participantIdentity).
		SetName(participantName).
		SetValidFor(5 * time.Minute)

	return at.ToJWT()
}

func (tg *TokenGenerator) GetLiveKitURL() string {
	return tg.cfg.LiveKitHost
}

// EnsureTopicRoom sets the participant limit at the media server, where it
// remains enforceable even when several users request join tokens concurrently.
func (tg *TokenGenerator) EnsureTopicRoom(ctx context.Context, roomName string, capacity int) (int, error) {
	if tg.service == nil || capacity < 1 {
		return 0, fmt.Errorf("topic-room media server is not configured")
	}
	token, err := auth.NewAccessToken(tg.cfg.LiveKitAPIKey, tg.cfg.LiveKitAPISecret).
		AddGrant(&auth.VideoGrant{RoomCreate: true}).SetValidFor(time.Minute).ToJWT()
	if err != nil {
		return 0, err
	}
	ctx, err = twirp.WithHTTPRequestHeaders(ctx, http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		return 0, err
	}
	room, err := tg.service.CreateRoom(ctx, &lk.CreateRoomRequest{
		Name: roomName, MaxParticipants: uint32(capacity), EmptyTimeout: 30, DepartureTimeout: 15,
	})
	if err != nil {
		return 0, err
	}
	return int(room.NumParticipants), nil
}
