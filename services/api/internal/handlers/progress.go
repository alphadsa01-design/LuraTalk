package handlers

import (
	"encoding/json"
	"net/http"
	"time"
	_ "time/tzdata" // so ?tz= works on slim images without system zoneinfo

	"airtak/services/api/internal/database"
	"airtak/services/api/internal/middleware"
	"airtak/services/api/internal/progress"
)

// maxProgressCalls caps how much history is replayed for one request.
const maxProgressCalls = 5000

// GetMyProgress returns the caller's daily streak, totals and badges.
// The optional ?tz= query parameter is an IANA zone (e.g. Asia/Kolkata) used
// to decide where each day starts; it falls back to UTC.
func (h *Handler) GetMyProgress(w http.ResponseWriter, r *http.Request) {
	user := middleware.GetAuthenticatedUser(r)
	if user == nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	loc := time.UTC
	if tz := r.URL.Query().Get("tz"); tz != "" && len(tz) <= 64 {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}

	type row struct {
		CreatedAt       time.Time
		EndedAt         *time.Time
		DurationSeconds int
		PartnerID       *string
	}
	var rows []row
	err := database.DB.Table("conversation_participants AS p").
		Select("c.created_at, c.ended_at, c.duration_seconds, other.user_id AS partner_id").
		Joins("JOIN conversations c ON c.id = p.conversation_id").
		Joins("LEFT JOIN conversation_participants other ON other.conversation_id = p.conversation_id AND other.user_id <> p.user_id").
		Where("p.user_id = ? AND c.ended_at IS NOT NULL", user.ID).
		Order("c.created_at DESC").
		Limit(maxProgressCalls).
		Scan(&rows).Error
	if err != nil {
		http.Error(w, "Could not load progress", http.StatusInternalServerError)
		return
	}

	calls := make([]progress.Call, 0, len(rows))
	for _, rw := range rows {
		d := rw.DurationSeconds
		if d <= 0 && rw.EndedAt != nil {
			d = int(rw.EndedAt.Sub(rw.CreatedAt).Seconds())
		}
		c := progress.Call{StartedAt: rw.CreatedAt, DurationSeconds: d}
		if rw.PartnerID != nil {
			c.PartnerID = *rw.PartnerID
		}
		calls = append(calls, c)
	}

	var friendDates []time.Time
	database.DB.Table("friendships").
		Where("user_id = ? AND status = ?", user.ID, "accepted").
		Pluck("created_at", &friendDates)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(progress.Compute(calls, friendDates, time.Now(), loc))
}
