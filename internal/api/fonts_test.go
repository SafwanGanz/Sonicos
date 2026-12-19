package api

import (
	"net/http/httptest"
	"testing"
)

func TestDashboardFonts(t *testing.T) {
	s, _, _ := newTestAPIServer(t)
	h := s.Handler()
	for _, name := range []string{"geist-latin", "geist-latin-ext", "geist-mono-latin", "geist-mono-latin-ext"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/fonts/"+name+".woff2", nil))
		if w.Code != 200 || w.Body.Len() < 4 || string(w.Body.Bytes()[:4]) != "wOF2" {
			t.Errorf("missing dashboard font %s (%d)", name, w.Code)
		}
	}
}
