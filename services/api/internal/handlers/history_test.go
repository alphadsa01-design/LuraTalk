package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"airtak/services/api/internal/config"
	"airtak/services/api/internal/database"
	"airtak/services/api/internal/middleware"
	"airtak/services/api/internal/models"
	"airtak/services/api/internal/realtime"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func TestHideHistoryKeepsOtherParticipantsHistory(t *testing.T) {
	previousDB := database.DB
	db, err := database.InitDB(&config.Config{DatabaseURL: filepath.Join(t.TempDir(), "history.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn, _ := db.DB()
		conn.Close()
		database.DB = previousDB
	})

	users := []models.User{{ID: uuid.New(), Username: "history-first"}, {ID: uuid.New(), Username: "history-second"}}
	call := models.Conversation{ID: uuid.New(), RoomName: "a-shared-call"}
	for _, value := range []interface{}{&users, &call, &[]models.ConversationParticipant{
		{ID: uuid.New(), ConversationID: call.ID, UserID: users[0].ID, JoinedAt: time.Now()},
		{ID: uuid.New(), ConversationID: call.ID, UserID: users[1].ID, JoinedAt: time.Now()},
	}} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}

	h := &Handler{Hub: &realtime.Hub{}}
	router := chi.NewRouter()
	router.Delete("/history/{id}", h.DeleteHistory)
	router.Get("/history", h.GetHistory)
	request := func(user *models.User, method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserContextKey, user))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}

	if res := request(&users[0], http.MethodDelete, "/history/"+call.ID.String()); res.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", res.Code, res.Body.String())
	}
	for i := range users {
		res := request(&users[i], http.MethodGet, "/history")
		var entries []json.RawMessage
		if err := json.Unmarshal(res.Body.Bytes(), &entries); err != nil || len(entries) != i {
			t.Fatalf("user %d history was %s: %v", i, res.Body.String(), err)
		}
	}
}
