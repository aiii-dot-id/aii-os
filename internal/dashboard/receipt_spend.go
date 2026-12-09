package dashboard

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

type ReceiptSpend struct {
	Tokens   *int `json:"tokens"`
	Complete bool `json:"complete"`
}

func (s *Server) serveReceiptSpend(w http.ResponseWriter, r *http.Request) {
	h, done, ok := s.operatorRead(w, r)
	if !ok {
		return
	}
	defer done()
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	identity, source, incarnation := q.Get("identity"), q.Get("source"), q.Get("incarnation")
	ids := q["turn_id"]
	if identity == "" || len(identity) > 256 || incarnation == "" || len(incarnation) > 256 ||
		(source != "recorded" && source != "transient") || len(ids) == 0 || len(ids) > 50 {
		http.Error(w, "invalid work receipt", http.StatusBadRequest)
		return
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" || len(id) > 256 {
			http.Error(w, "invalid turn ID", http.StatusBadRequest)
			return
		}
	}
	if h == nil || h.ReceiptSpend == nil {
		http.Error(w, "turn usage unavailable", http.StatusServiceUnavailable)
		return
	}
	slices.Sort(ids)
	usage, matches, err := h.ReceiptSpend(r.Context(), identity, source, incarnation, slices.Compact(ids))
	if h != s.currentHandler() || !matches && err == nil {
		http.Error(w, "conversation source changed", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "turn usage unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(usage)
}
