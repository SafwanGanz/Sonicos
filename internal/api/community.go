package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/community"
)

// Only aggregate display data is returned, never player identifiers or answers.
func (s *Server) handleCommunity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeError(w, 405, "Method not allowed")
		return
	}
	store, ok := s.modStore.(community.Store)
	if !ok {
		s.writeError(w, 503, "Community storage unavailable")
		return
	}
	group := r.URL.Query().Get("group")
	if !strings.HasSuffix(group, "@g.us") {
		s.writeError(w, 400, "Choose a group")
		return
	}
	cfg, err := s.modStore.GetGroupConfig(r.Context(), group)
	if err != nil {
		s.writeError(w, 500, "Cannot read group settings")
		return
	}
	players := []community.Player{}
	if cfg.CommunityEnabled {
		players, err = store.Standings(r.Context(), group, r.URL.Query().Get("period") != "all", time.Now())
		if err != nil {
			s.writeError(w, 500, "Cannot load standings")
			return
		}
	}
	s.json(w, 200, map[string]any{"enabled": cfg.CommunityEnabled, "players": players})
}
