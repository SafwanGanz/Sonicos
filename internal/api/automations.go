package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/functions/automation"
	"github.com/SafwanGanz/Sonicos/internal/observability/audit"
)

func (s *Server) handleAutomations(w http.ResponseWriter, r *http.Request) {
	store, ok := s.modStore.(automation.Store)
	if !ok {
		s.writeError(w, 503, "Rule storage unavailable")
		return
	}
	ctx := r.Context()
	if r.Method == "GET" {
		rules, err := store.Rules(ctx, "")
		if err != nil {
			s.writeError(w, 500, "Could not load automations")
			return
		}
		s.json(w, 200, rules)
		return
	}
	if r.Method != "POST" && r.Method != "DELETE" {
		s.writeError(w, 405, "Method not allowed")
		return
	}
	var req struct {
		Rule    automation.Rule   `json:"rule"`
		Sample  automation.Sample `json:"sample"`
		Preview bool              `json:"preview"`
	}
	if s.readJSON(w, r, &req) != nil {
		s.writeError(w, 400, "Invalid rule")
		return
	}
	rule := req.Rule
	action := "automation_saved"
	if r.Method == "DELETE" {
		deleted, err := store.DeleteRule(ctx, rule.ID, rule.Revision)
		if err != nil {
			s.writeError(w, 500, "Could not remove rule")
			return
		}
		if !deleted {
			s.writeError(w, 409, automation.Conflict.Error())
			return
		}
		action = "automation_deleted"
	} else {
		if err := rule.Validate(); err != nil {
			s.writeError(w, 400, err.Error())
			return
		}
		if req.Preview {
			s.json(w, 200, map[string]any{"matched": rule.Trigger == "schedule" || rule.Match(req.Sample), "message": rule.Render(req.Sample)})
			return
		}
		if rule.Enabled && s.bot.GetGroup(rule.Group) == nil {
			s.writeError(w, 400, "Reconnect WhatsApp and choose a group the bot belongs to.")
			return
		}
		saved, err := store.SaveRule(ctx, rule)
		if errors.Is(err, automation.Conflict) {
			s.writeError(w, 409, err.Error())
			return
		}
		if err != nil {
			s.writeError(w, 500, "Could not save rule")
			return
		}
		rule = saved
	}
	s.audit.Record("administrative", "info", "admin", "automation:"+rule.ID, action, "success", audit.ClientIP(r), "Automation "+map[bool]string{true: "removed", false: "saved"}[r.Method == "DELETE"], nil)
	s.broadcast("activity", map[string]string{"type": "automation"})
	s.json(w, 200, map[string]any{"id": rule.ID})
}

func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		s.writeError(w, 405, "Method not allowed")
		return
	}
	store, ok := s.modStore.(interface {
		Traffic(context.Context, int64) ([]int64, error)
	})
	if !ok {
		s.writeError(w, 503, "Traffic unavailable")
		return
	}
	start := time.Now().Truncate(time.Hour).Add(-23 * time.Hour).UnixMilli()
	values, err := store.Traffic(r.Context(), start)
	if err != nil {
		s.writeError(w, 503, "Traffic unavailable")
		return
	}
	s.json(w, 200, map[string]any{"start": start, "values": values})
}
