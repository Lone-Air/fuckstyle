package domain

// COMMENT_MARKER_GO_PROJ_CALC: Package-level summary calculation with unexported helper
func roundToTen(value int) int {
	rem := value % 10
	if rem == 0 {
		return value
	}
	return value + (10 - rem)
}

func SummarizeOrders(items []Pricer, multiplier int) (int, []string) {
	sumTotal := 0
	labels := make([]string, 0, len(items))
	for _, it := range items {
		sumTotal += it.ComputeTotal(multiplier)
		labels = append(labels, it.Describe())
	}
	return roundToTen(sumTotal), labels
}
