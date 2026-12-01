package analytics

import (
	"fmt"
	"sort"
	"time"
)

type DessertStockKind string

const (
	DessertProduced   DessertStockKind = "production"
	DessertWrittenOff DessertStockKind = "writeoff"
)

type DessertStockRow struct {
	Date, ProductID, Name, Unit string
	Groups                      []string
	Quantity                    Decimal
}
type DessertStockDataset struct {
	Rows     []DessertStockRow
	Warnings []string
}
type DessertStockItem struct {
	ProductID, Name, Unit string
	Quantity              Decimal
}
type DessertStockReport struct {
	Period   Period
	Kind     DessertStockKind
	Items    []DessertStockItem
	Warnings []string
}

// AggregateDessertStock preserves the source quantity and its sign. Production
// and write-off are separate sources; sales never estimate either quantity.
func AggregateDessertStock(period Period, kind DessertStockKind, dataset DessertStockDataset, rules DessertRules) (DessertStockReport, error) {
	if err := period.Validate(); err != nil {
		return DessertStockReport{}, err
	}
	if kind != DessertProduced && kind != DessertWrittenOff {
		return DessertStockReport{}, ErrInvalidDessertStockKind
	}
	from := period.From
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	end := period.To.In(from.Location())
	if !from.Equal(start) || end.Hour() != 0 || end.Minute() != 0 || end.Second() != 0 || end.Nanosecond() != 0 {
		return DessertStockReport{}, fmt.Errorf("dessert stock reports require calendar-date boundaries: %w", ErrInvalidPeriod)
	}
	type itemKey struct{ productID, unit string }
	items := map[itemKey]DessertStockItem{}
	groups, products := stringSet(rules.Groups), stringSet(rules.ProductIDs)
	for _, row := range dataset.Rows {
		if row.ProductID == "" || row.Name == "" || row.Unit == "" {
			return DessertStockReport{}, fmt.Errorf("missing dessert stock product identity, name or unit: %w", ErrInvalidDataset)
		}
		date, err := time.ParseInLocation("2006-01-02", row.Date, from.Location())
		if err != nil {
			return DessertStockReport{}, fmt.Errorf("invalid dessert stock row date: %w", ErrInvalidDataset)
		}
		if date.Before(from) || !date.Before(period.To) {
			return DessertStockReport{}, fmt.Errorf("dessert stock row date outside requested period: %w", ErrInvalidDataset)
		}
		// Ingredient outflow appears beside finished production in TRANSACTIONS;
		// its production inflow is zero and contributes no produced product.
		if row.Quantity.IsZero() {
			continue
		}
		if !matchesDessert(row.ProductID, row.Groups, groups, products) {
			continue
		}
		key := itemKey{productID: row.ProductID, unit: row.Unit}
		entry, exists := items[key]
		if exists && entry.Name != row.Name {
			return DessertStockReport{}, fmt.Errorf("conflicting dessert stock names for the same product and unit: %w", ErrInvalidDataset)
		}
		if !exists {
			entry = DessertStockItem{ProductID: row.ProductID, Name: row.Name, Unit: row.Unit}
		}
		entry.Quantity = entry.Quantity.Add(row.Quantity)
		items[key] = entry
	}
	report := DessertStockReport{Period: period, Kind: kind, Items: make([]DessertStockItem, 0, len(items)), Warnings: append([]string(nil), dataset.Warnings...)}
	for _, item := range items {
		report.Items = append(report.Items, item)
	}
	sort.Slice(report.Items, func(i, j int) bool {
		if report.Items[i].Name != report.Items[j].Name {
			return report.Items[i].Name < report.Items[j].Name
		}
		if report.Items[i].Unit != report.Items[j].Unit {
			return report.Items[i].Unit < report.Items[j].Unit
		}
		return report.Items[i].ProductID < report.Items[j].ProductID
	})
	return report, nil
}
