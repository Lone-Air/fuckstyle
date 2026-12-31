package render

import (
	"encoding/json"

	"example.com/billingapp/internal/domain"
)

// COMMENT_MARKER_GO_PROJ_RENDER: Render summary envelope using encoding/json
type ReportEnvelope struct {
	Banner string   `json:"banner"`
	Region string   `json:"region"`
	Total  int      `json:"total"`
	Labels []string `json:"labels"`
}

func BuildReportJSON(bannerText, regionName string, items []domain.Pricer, multiplier int) (string, error) {
	totalVal, labelList := domain.SummarizeOrders(items, multiplier)
	env := ReportEnvelope{
		Banner: bannerText,
		Region: regionName,
		Total:  totalVal,
		Labels: labelList,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
