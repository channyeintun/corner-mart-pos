package server

import (
	"net/http"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/pricing"
	"github.com/channyeintun/pos/internal/store"
)

// The promotions screen is the shop owner's, not a merchandiser's. It lists
// every offer with its state worked out from the dates, shows what each one has
// given away this month, and lets one be paused mid-week without losing the
// dates it was set up with.

func (s *Server) promotionsData(r *http.Request) (map[string]any, error) {
	status := queryString(r, "status")
	promos, err := s.store.Promotions(r.Context(), store.PromotionFilter{Status: status})
	if err != nil {
		return nil, err
	}

	now := time.Now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	usage, err := s.store.PromotionUsage(r.Context(), monthStart, monthStart.AddDate(0, 1, 0))
	if err != nil {
		return nil, err
	}

	var running int
	for _, p := range promos {
		if p.IsRunning() {
			running++
		}
	}
	return map[string]any{
		"Promotions": promos,
		"Usage":      usage,
		"Status":     status,
		"Running":    running,
		"MonthLabel": s.tr(r).FormatTime(monthStart, "January"),
	}, nil
}

func (s *Server) getPromotions(w http.ResponseWriter, r *http.Request) {
	data, err := s.promotionsData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("promotions.promotions")
	data["Nav"] = "promotions"
	s.renderPage(w, r, "promotions", data)
}

func (s *Server) renderPromotionList(w http.ResponseWriter, r *http.Request) {
	data, err := s.promotionsData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "promotions", "promotion_list", data)
}

// getPromotionForm opens the create/edit dialog.
func (s *Server) getPromotionForm(w http.ResponseWriter, r *http.Request) {
	var promo models.Promotion
	if id := pathID(r, "id"); id != 0 {
		loaded, err := s.store.Promotion(r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		promo = loaded
	} else {
		// A new offer starts switched on, on a product, from today: the shape
		// nearly every promotion in a corner shop actually takes.
		promo = models.Promotion{Promotion: pricing.Promotion{
			Kind: pricing.SalePrice, Scope: pricing.ScopeProduct, IsActive: true,
		}}
		today := time.Now()
		promo.StartsOn = &today
	}

	products, err := s.store.Products(r.Context(), store.ProductFilter{Sort: "name"})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	categories, err := s.store.Categories(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "promotions", "promotion_form", map[string]any{
		"Promo":      promo,
		"Products":   products,
		"Categories": categories,
	})
}

func (s *Server) postPromotion(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}

	startsOn, err := store.ParseDate(formString(r, "starts_on"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	endsOn, err := store.ParseDate(formString(r, "ends_on"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	percent, err := store.ParsePercent(formString(r, "percent"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bundleQty, err := store.ParseQty(formString(r, "bundle_qty"))
	if err != nil {
		s.fail(w, r, err)
		return
	}

	promo := models.Promotion{
		Promotion: pricing.Promotion{
			ID:          pathID(r, "id"),
			Name:        formString(r, "name"),
			Kind:        formString(r, "kind"),
			Scope:       formString(r, "scope"),
			ProductID:   formInt(r, "product_id"),
			CategoryID:  formInt(r, "category_id"),
			Price:       formMoney(r, "price"),
			PercentBP:   percent,
			BundleQty:   bundleQty,
			BundlePrice: formMoney(r, "bundle_price"),
			StartsOn:    startsOn,
			EndsOn:      endsOn,
			Priority:    int(formInt(r, "priority")),
			IsActive:    formBool(r, "is_active"),
		},
		Notes: formString(r, "notes"),
	}

	id, err := s.store.SavePromotion(r.Context(), promo)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	action := "promotion created"
	if promo.ID != 0 {
		action = "promotion updated"
	}
	s.store.Audit(r.Context(), currentUser(r).ID, action, "promotion", id, promo.Name)
	s.toast(w, "success", s.tr(r).T("toast.promotion_saved", promo.Name))
	s.closeModal(w)
	s.renderPromotionList(w, r)
}

// postPromotionActive pauses or resumes an offer, leaving its dates alone.
func (s *Server) postPromotionActive(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	id := pathID(r, "id")
	active := formBool(r, "active")
	if err := s.store.SetPromotionActive(r.Context(), id, active); err != nil {
		s.fail(w, r, err)
		return
	}
	promo, _ := s.store.Promotion(r.Context(), id)
	if active {
		s.store.Audit(r.Context(), currentUser(r).ID, "promotion resumed", "promotion", id, promo.Name)
		s.toast(w, "success", s.tr(r).T("toast.promotion_resumed", promo.Name))
	} else {
		s.store.Audit(r.Context(), currentUser(r).ID, "promotion paused", "promotion", id, promo.Name)
		s.toast(w, "info", s.tr(r).T("toast.promotion_paused", promo.Name))
	}
	s.renderPromotionList(w, r)
}

func (s *Server) postDeletePromotion(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	id := pathID(r, "id")
	promo, _ := s.store.Promotion(r.Context(), id)
	if err := s.store.DeletePromotion(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "promotion deleted", "promotion", id, promo.Name)
	s.toast(w, "info", s.tr(r).T("toast.promotion_removed", promo.Name))
	s.renderPromotionList(w, r)
}
