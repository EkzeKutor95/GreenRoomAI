package analytics

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// UnitLabel translates iiko unit codes for display only; it never rescales a quantity.
func UnitLabel(unit string) string {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "serve", "serving", "portion", "порц", "порц.":
		return "порц."
	case "piece", "pieces", "pcs", "шт", "шт.":
		return "шт."
	case "kg", "kilogram", "кг":
		return "кг"
	case "g", "gram", "г", "гр":
		return "г"
	case "l", "liter", "litre", "л":
		return "л"
	case "ml", "milliliter", "мл":
		return "мл"
	default:
		return unit
	}
}

type RetailPriceList struct {
	Date   string
	Prices map[string]Decimal
}

type ValuedDessertItem struct {
	DessertStockItem
	Price, Amount *Decimal
}

type UnitQuantity struct {
	Unit     string
	Quantity Decimal
}

type DessertValuation struct {
	Items         []ValuedDessertItem
	Quantities    []UnitQuantity
	Total         *Decimal
	UnpricedItems int
}

// ValueDessertStock prices the actual stock quantities using one current retail
// snapshot. A nil snapshot means pricing is unavailable. Any unpriced item makes
// the complete monetary total unavailable; it never contributes a fictitious zero.
func ValueDessertStock(report DessertStockReport, prices *RetailPriceList) (DessertValuation, error) {
	if prices != nil {
		if _, err := time.Parse("2006-01-02", prices.Date); err != nil {
			return DessertValuation{}, fmt.Errorf("retail price date: %w", ErrInvalidDataset)
		}
	}
	result := DessertValuation{Items: make([]ValuedDessertItem, 0, len(report.Items))}
	quantities := map[string]Decimal{}
	// A product price is per base unit. Conflicting source units cannot be
	// converted without a product conversion factor, so leave that price unknown.
	productUnits := map[string]string{}
	incompatibleUnits := map[string]bool{}
	for _, item := range report.Items {
		unit := UnitLabel(item.Unit)
		if previous, exists := productUnits[item.ProductID]; exists && previous != unit {
			incompatibleUnits[item.ProductID] = true
		}
		productUnits[item.ProductID] = unit
	}
	total := Decimal{}
	for _, item := range report.Items {
		if item.ProductID == "" || item.Name == "" || item.Unit == "" {
			return DessertValuation{}, fmt.Errorf("retail valuation product identity or unit: %w", ErrInvalidDataset)
		}
		unit := UnitLabel(item.Unit)
		quantities[unit] = quantities[unit].Add(item.Quantity)
		valued := ValuedDessertItem{DessertStockItem: item}
		if prices != nil && !incompatibleUnits[item.ProductID] {
			if price, found := prices.Prices[item.ProductID]; found {
				if price.Cmp(Decimal{}) < 0 {
					return DessertValuation{}, fmt.Errorf("negative retail price: %w", ErrInvalidDataset)
				}
				amount := item.Quantity.Mul(price)
				valued.Price, valued.Amount = &price, &amount
				total = total.Add(amount)
			}
		}
		if valued.Price == nil {
			result.UnpricedItems++
		}
		result.Items = append(result.Items, valued)
	}
	for unit, quantity := range quantities {
		result.Quantities = append(result.Quantities, UnitQuantity{Unit: unit, Quantity: quantity})
	}
	sort.Slice(result.Quantities, func(i, j int) bool { return result.Quantities[i].Unit < result.Quantities[j].Unit })
	if result.UnpricedItems == 0 {
		result.Total = &total
	}
	return result, nil
}
