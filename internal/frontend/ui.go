package frontend

import (
	"embed"
	"net/http"
)

//go:embed ui/index.html
var uiFS embed.FS

func (s *Server) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	raw, err := uiFS.ReadFile("ui/index.html")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "dashboard asset unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
