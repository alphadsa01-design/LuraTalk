package handlers

import (
	"encoding/json"
	"net/http"
	"time"

	"airtak/services/api/internal/middleware"
)

// GetICEServers returns STUN/TURN servers for the caller's next call.
// It requires a session so relay credentials are not handed to anyone.
func (h *Handler) GetICEServers(w http.ResponseWriter, r *http.Request) {
	user := middleware.GetAuthenticatedUser(r)
	if user == nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	resp := h.ICE.ICEServers(r.Context(), user.ID.String(), time.Now())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	json.NewEncoder(w).Encode(resp)
}
