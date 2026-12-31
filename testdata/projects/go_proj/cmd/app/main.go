package main

import (
	"fmt"
	"os"

	"example.com/billingapp/internal/domain"
	"example.com/billingapp/internal/render"
)

// COMMENT_MARKER_GO_PROJ_MAIN: Entrypoint orchestrating unexported helper and internal packages
func main() {
	if len(os.Args) > 1 && os.Args[1] == "--fail" {
		fmt.Fprintln(os.Stderr, "ERR_GO_PROJ_FAIL: forced exit")
		os.Exit(14)
	}

	cfg, banner, err := loadRuntimeConfig("config.json", "assets/banner.txt")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	orders := []domain.Pricer{
		domain.OrderLine{
			AuditHeader: domain.AuditHeader{TenantCode: "acme", BatchID: 1},
			ItemSKU:     "SKU-10",
			UnitCents:   125,
			Quantity:    3,
		},
		domain.OrderLine{
			AuditHeader: domain.AuditHeader{TenantCode: "acme", BatchID: 2},
			ItemSKU:     "SKU-20",
			UnitCents:   240,
			Quantity:    2,
		},
	}

	effectiveMult := localMultiplier(cfg.Factor)
	jsonOut, err := render.BuildReportJSON(banner, cfg.Region, orders, effectiveMult)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("GO_PROJ_OUT:%s\n", jsonOut)
}
