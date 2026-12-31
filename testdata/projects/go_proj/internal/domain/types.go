package domain

import "fmt"

// COMMENT_MARKER_GO_PROJ_TYPES: Domain interfaces, embedded structs, and JSON tags
type Pricer interface {
	ComputeTotal(multiplier int) int
	Describe() string
}

type AuditHeader struct {
	TenantCode string `json:"tenant_code"`
	BatchID    int    `json:"batch_id"`
}

type OrderLine struct {
	AuditHeader
	ItemSKU   string `json:"item_sku"`
	UnitCents int    `json:"unit_cents"`
	Quantity  int    `json:"quantity"`
}

func (o OrderLine) ComputeTotal(multiplier int) int {
	return o.UnitCents * o.Quantity * multiplier
}

func (o OrderLine) Describe() string {
	return fmt.Sprintf("%s#%d:%s", o.TenantCode, o.BatchID, o.ItemSKU)
}
