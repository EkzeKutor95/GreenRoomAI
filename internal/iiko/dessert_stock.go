package iiko

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"greenroom-ai/internal/analytics"
)

const inventoryAccountType = "INVENTORY_ASSETS"

type cachedDessertStock struct {
	data  analytics.DessertStockDataset
	until time.Time
}

// DessertStock reads warehouse postings separately from sales and from the
// Inventory document API. Sales write-offs never stand in for write-off acts.
func (c *Client) DessertStock(ctx context.Context, p analytics.Period, kind analytics.DessertStockKind) (analytics.DessertStockDataset, error) {
	operation, amountField, err := dessertStockFields(kind)
	if err != nil {
		return analytics.DessertStockDataset{}, err
	}
	if err := p.Validate(); err != nil {
		return analytics.DessertStockDataset{}, err
	}
	// This changes only the representation, preserving the requested instants.
	p.From, p.To = p.From.In(c.config.Location), p.To.In(c.config.Location)
	if !calendarBoundary(p.From, c.config.Location) || !calendarBoundary(p.To, c.config.Location) {
		return analytics.DessertStockDataset{}, ErrUnsupportedInterval
	}
	if err := ctx.Err(); err != nil {
		return analytics.DessertStockDataset{}, err
	}
	c.stockMu.Lock()
	defer c.stockMu.Unlock()
	if err := ctx.Err(); err != nil {
		return analytics.DessertStockDataset{}, err
	}
	key := string(kind) + "/" + p.From.Format(time.RFC3339) + "/" + p.To.Format(time.RFC3339)
	if cached, ok := c.stockCache[key]; ok && time.Now().Before(cached.until) {
		return cloneDessertStock(cached.data), nil
	}
	if err := c.checkScope(ctx, false); err != nil {
		return analytics.DessertStockDataset{}, err
	}
	columns, err := c.transactionReportColumns(ctx)
	if err != nil {
		return analytics.DessertStockDataset{}, err
	}
	byName := make(map[string]Column, len(columns))
	for _, column := range columns {
		byName[column.Name] = column
	}
	groups := []string{"DateTime.DateTyped", "Product.Id", "Product.Name", "Product.MeasureUnit", "Product.TopParent", "Product.SecondParent", "Product.ThirdParent", "TransactionType", "Account.Type"}
	for _, name := range groups {
		if !byName[name].CanGroup {
			return analytics.DessertStockDataset{}, fmt.Errorf("stock grouping %s: %w", name, ErrMissingColumns)
		}
	}
	for _, name := range []string{"DateTime.DateTyped", "TransactionType", "Account.Type"} {
		if !byName[name].CanFilter {
			return analytics.DessertStockDataset{}, fmt.Errorf("stock filter %s: %w", name, ErrMissingColumns)
		}
	}
	if !byName[amountField].CanAggregate {
		return analytics.DessertStockDataset{}, fmt.Errorf("stock quantity %s: %w", amountField, ErrMissingColumns)
	}
	sourceWarning := "Источник — складские проводки iiko: приход готовых продуктов по актам приготовления. Расход ингредиентов и продажи исключены."
	if kind == analytics.DessertWrittenOff {
		sourceWarning = "Источник — складские проводки iiko: расход по актам списания. Продажи исключены."
	}
	dataset := analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{}, Warnings: []string{
		sourceWarning,
		"Период задан по учётной дате операции, а не фактическому времени приготовления или списания.",
		"Десерты определены настроенными группами номенклатуры или товарами.",
		"Единицы, дробные значения и знак источника сохранены; разные единицы не складываются.",
	}}
	for start := p.From; start.Before(p.To); {
		end := start.AddDate(0, 0, 30)
		if end.After(p.To) {
			end = p.To
		}
		chunk := analytics.Period{From: start, To: end}
		response, err := c.dessertStockReport(ctx, chunk, operation, amountField, groups, kind)
		if err != nil {
			return analytics.DessertStockDataset{}, err
		}
		if len(dataset.Rows)+len(response.Data) > 250000 {
			return analytics.DessertStockDataset{}, ErrResultLimit
		}
		rows, err := decodeDessertStockRows(response.Data, chunk, operation, amountField)
		if err != nil {
			return analytics.DessertStockDataset{}, err
		}
		dataset.Rows = append(dataset.Rows, rows...)
		start = end
	}
	now := time.Now()
	retainedRows := 0
	for cacheKey, cached := range c.stockCache {
		if now.After(cached.until) {
			delete(c.stockCache, cacheKey)
		} else {
			retainedRows += len(cached.data.Rows)
		}
	}
	const maxCachedStockRows = 50000
	if len(c.stockCache) >= 16 || retainedRows+len(dataset.Rows) > maxCachedStockRows {
		clear(c.stockCache)
	}
	if len(dataset.Rows) <= maxCachedStockRows {
		c.stockCache[key] = cachedDessertStock{data: cloneDessertStock(dataset), until: now.Add(2 * time.Minute)}
	}
	return dataset, nil
}

func dessertStockFields(kind analytics.DessertStockKind) (operation, amountField string, err error) {
	switch kind {
	case analytics.DessertProduced:
		return "PRODUCTION", "Amount.In", nil
	case analytics.DessertWrittenOff:
		return "WRITEOFF", "Amount.Out", nil
	default:
		return "", "", analytics.ErrInvalidDessertStockKind
	}
}

// TRANSACTIONS metadata never replaces the independent SALES column cache.
func (c *Client) transactionReportColumns(ctx context.Context) ([]Column, error) {
	c.transactionMetadataMu.Lock()
	defer c.transactionMetadataMu.Unlock()
	if time.Now().Before(c.transactionColumnsUntil) {
		return append([]Column(nil), c.transactionColumns...), nil
	}
	var columns []Column
	if err := c.post(ctx, "/api/reporting/v1/olap/columns/get", map[string]string{"reportType": "TRANSACTIONS"}, &columns); err != nil {
		return nil, fmt.Errorf("load transaction OLAP metadata: %w", err)
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("empty transaction metadata: %w", ErrMissingColumns)
	}
	c.transactionColumns = columns
	c.transactionColumnsUntil = time.Now().Add(time.Hour)
	return append([]Column(nil), columns...), nil
}

func (c *Client) dessertStockReport(ctx context.Context, p analytics.Period, operation, amountField string, groups []string, kind analytics.DessertStockKind) (olapResponse, error) {
	stage := "dessert_stock_" + string(kind)
	c.logOlapRequest(stage, p, groups, []string{amountField})
	request := map[string]any{"reportType": "TRANSACTIONS", "groupByRowFields": groups, "aggregateFields": []string{amountField}, "buildSummary": false, "filters": []any{
		map[string]any{"name": "DateTime.DateTyped", "filterType": "DateRange", "periodType": "CUSTOM", "from": p.From.Format("2006-01-02"), "to": p.To.Format("2006-01-02"), "includeLow": true, "includeHigh": false},
		map[string]any{"name": "TransactionType", "filterType": "IncludeValues", "values": []string{operation}},
		map[string]any{"name": "Account.Type", "filterType": "IncludeValues", "values": []string{inventoryAccountType}},
	}}
	var response olapResponse
	policy := normalRequestPolicy()
	policy.stage = stage
	if _, err := c.postWithPolicy(ctx, "/api/reporting/v1/olap/get", request, &response, policy); err != nil {
		return response, fmt.Errorf("read %s: %w", stage, err)
	}
	if response.Data == nil {
		return response, fmt.Errorf("missing stock OLAP data array: %w", ErrInvalidResponse)
	}
	return response, nil
}

func decodeDessertStockRows(data []map[string]json.RawMessage, p analytics.Period, operation, amountField string) ([]analytics.DessertStockRow, error) {
	rows := make([]analytics.DessertStockRow, 0, len(data))
	for _, raw := range data {
		actualOperation, err := stringField(raw, "TransactionType", true)
		if err != nil {
			return nil, err
		}
		accountType, err := stringField(raw, "Account.Type", true)
		if err != nil {
			return nil, err
		}
		if actualOperation != operation || accountType != inventoryAccountType {
			return nil, fmt.Errorf("unexpected stock transaction type or account: %w", ErrInvalidResponse)
		}
		dateText, err := stringField(raw, "DateTime.DateTyped", true)
		if err != nil {
			return nil, err
		}
		date, err := parseOlapDate(dateText, p.From.Location())
		if err != nil || date.Before(p.From) || !date.Before(p.To) {
			return nil, fmt.Errorf("stock posting accounting date: %w", ErrInvalidResponse)
		}
		row := analytics.DessertStockRow{Date: date.Format("2006-01-02"), Groups: []string{}}
		if row.ProductID, err = stringField(raw, "Product.Id", true); err != nil {
			return nil, err
		}
		if row.Name, err = stringField(raw, "Product.Name", true); err != nil {
			return nil, err
		}
		if row.Unit, err = stringField(raw, "Product.MeasureUnit", true); err != nil {
			return nil, err
		}
		for _, name := range []string{"Product.TopParent", "Product.SecondParent", "Product.ThirdParent"} {
			group, err := stringField(raw, name, false)
			if err != nil {
				return nil, err
			}
			if group != "" {
				row.Groups = append(row.Groups, group)
			}
		}
		if json.Unmarshal(raw[amountField], &row.Quantity) != nil {
			return nil, fmt.Errorf("stock posting quantity: %w", ErrInvalidResponse)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func cloneDessertStock(data analytics.DessertStockDataset) analytics.DessertStockDataset {
	data.Rows = append([]analytics.DessertStockRow{}, data.Rows...)
	for i := range data.Rows {
		data.Rows[i].Groups = append([]string{}, data.Rows[i].Groups...)
	}
	data.Warnings = append([]string{}, data.Warnings...)
	return data
}
