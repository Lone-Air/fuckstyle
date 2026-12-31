package main

import (
	"fmt"

	"example.com/billingapp/internal/domain"
)

// COMMENT_MARKER_GO_ADD_SUMMARY: Newly added main-package file calling unexported localMultiplier & ApplyPromoBonus
func formatExtendedSummary(baseFactor int, rawTotal int) string {
	mult := localMultiplier(baseFactor)
	promoTotal := domain.ApplyPromoBonus(rawTotal, mult)
	return fmt.Sprintf("mult=%d;promo_total=%d", mult, promoTotal)
}
