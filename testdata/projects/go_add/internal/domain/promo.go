package domain

// COMMENT_MARKER_GO_ADD_PROMO: Newly added file in domain package calling unexported roundToTen
func ApplyPromoBonus(rawTotal int, bonusSteps int) int {
	adjusted := rawTotal + bonusSteps*15
	return roundToTen(adjusted)
}
