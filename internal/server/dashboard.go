package server

import (
	"net/http"

	"github.com/channyeintun/pos/internal/store"
)

func (s *Server) getDashboard(w http.ResponseWriter, r *http.Request) {
	board, err := s.store.Dashboard(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, "dashboard", map[string]any{
		"Title":     s.tr(r).T("dashboard.dashboard"),
		"Nav":       "dashboard",
		"Board":     board,
		"MaxHourly": maxSeries(board.Hourly),
	})
}

// getDashboardLive refreshes just the headline figures. The dashboard polls it
// so the shop owner can leave it open on a back-office screen.
func (s *Server) getDashboardLive(w http.ResponseWriter, r *http.Request) {
	board, err := s.store.Dashboard(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "dashboard", "live_stats", map[string]any{
		"Board":     board,
		"MaxHourly": maxSeries(board.Hourly),
	})
}

func maxSeries(points []store.SeriesPoint) int64 {
	var max int64
	for _, p := range points {
		if int64(p.Value) > max {
			max = int64(p.Value)
		}
	}
	if max == 0 {
		max = 1
	}
	return max
}
