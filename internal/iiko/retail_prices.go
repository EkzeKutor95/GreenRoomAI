package iiko

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"greenroom-ai/internal/analytics"
)

const basePriceSchedule = "00000000-0000-0000-0000-000000000000"

type cachedRetailPrices struct {
	data  analytics.RetailPriceList
	until time.Time
}

type retailPriceResponse struct {
	Date       string `json:"targetDate"`
	UpdateType string `json:"updateType"`
	Items      []struct {
		ProductID  string             `json:"productId"`
		Price      *analytics.Decimal `json:"price"`
		ScheduleID *string            `json:"scheduleId"`
		SizeID     *string            `json:"productSizeId"`
		DateFrom   string             `json:"dateFrom"`
		DateTo     *string            `json:"dateTo"`
	} `json:"items"`
}

// RetailPrices reads a full base sales-price snapshot for the requested business
// day. Size prices are excluded; conflicting base prices across stores make a
// product unavailable. Average selling prices are never substituted.
func (c *Client) RetailPrices(ctx context.Context, date string, productIDs []string) (analytics.RetailPriceList, error) {
	day, err := time.ParseInLocation("2006-01-02", date, c.config.Location)
	if err != nil {
		return analytics.RetailPriceList{}, fmt.Errorf("retail price business date: %w", ErrValidation)
	}
	if err := ctx.Err(); err != nil {
		return analytics.RetailPriceList{}, err
	}
	ids := make([]string, 0, len(productIDs))
	wanted := make(map[string]bool, len(productIDs))
	for _, id := range productIDs {
		if id == "" {
			return analytics.RetailPriceList{}, fmt.Errorf("retail price product identity: %w", ErrValidation)
		}
		if !wanted[id] {
			wanted[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > 10000 {
		return analytics.RetailPriceList{}, ErrResultLimit
	}
	sort.Strings(ids)
	result := analytics.RetailPriceList{Date: date, Prices: map[string]analytics.Decimal{}}
	if len(ids) == 0 {
		return result, nil
	}
	c.retailMu.Lock()
	defer c.retailMu.Unlock()
	if err := ctx.Err(); err != nil {
		return analytics.RetailPriceList{}, err
	}
	key := date + "/" + strings.Join(ids, ",")
	if entry, ok := c.retailCache[key]; ok && time.Now().Before(entry.until) {
		return cloneRetailPrices(entry.data), nil
	}
	ambiguous := map[string]bool{}
	for start := 0; start < len(ids); start += 500 {
		end := start + 500
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		batchIDs := make(map[string]bool, len(batch))
		for _, id := range batch {
			batchIDs[id] = true
		}
		var response retailPriceResponse
		request := map[string]any{"organizationId": c.config.OrganizationID, "targetDate": date, "knownRevision": -1, "includeNextPrices": false, "scheduleIds": []string{basePriceSchedule}, "productIds": batch, "returnFullDetails": false}
		if err := c.post(ctx, "/api/pricing/v1/price-list/list", request, &response); err != nil {
			return analytics.RetailPriceList{}, fmt.Errorf("read current retail prices: %w", err)
		}
		if response.Date != date || response.UpdateType != "FULL" || response.Items == nil {
			return analytics.RetailPriceList{}, fmt.Errorf("incomplete retail price snapshot: %w", ErrInvalidResponse)
		}
		if len(response.Items) > 50000 {
			return analytics.RetailPriceList{}, ErrResultLimit
		}
		for _, item := range response.Items {
			if !batchIDs[item.ProductID] || item.Price == nil || item.Price.Cmp(analytics.Decimal{}) < 0 {
				return analytics.RetailPriceList{}, fmt.Errorf("retail price product or amount: %w", ErrInvalidResponse)
			}
			if item.ScheduleID != nil && *item.ScheduleID != basePriceSchedule {
				return analytics.RetailPriceList{}, fmt.Errorf("unexpected retail price schedule: %w", ErrInvalidResponse)
			}
			// Size-specific prices cannot value a base-unit stock quantity.
			if item.SizeID != nil && *item.SizeID != basePriceSchedule {
				continue
			}
			from, err := retailBusinessDate(item.DateFrom, c.config.Location)
			if err != nil {
				return analytics.RetailPriceList{}, fmt.Errorf("retail price start date: %w", ErrInvalidResponse)
			}
			if from.After(day) {
				continue // Future prices are not active on the requested business day.
			}
			if item.DateTo != nil {
				to, err := retailBusinessDate(*item.DateTo, c.config.Location)
				if err != nil {
					return analytics.RetailPriceList{}, fmt.Errorf("retail price end date: %w", ErrInvalidResponse)
				}
				if !day.Before(to) {
					continue // The full export may contain expired items (source contract).
				}
			}
			if previous, exists := result.Prices[item.ProductID]; exists && previous.Cmp(*item.Price) != 0 {
				ambiguous[item.ProductID] = true
			}
			result.Prices[item.ProductID] = *item.Price
		}
	}
	for id := range ambiguous {
		delete(result.Prices, id)
	}
	if len(c.retailCache) >= 16 {
		clear(c.retailCache)
	}
	c.retailCache[key] = cachedRetailPrices{data: cloneRetailPrices(result), until: time.Now().Add(2 * time.Minute)}
	return result, nil
}

func cloneRetailPrices(data analytics.RetailPriceList) analytics.RetailPriceList {
	prices := make(map[string]analytics.Decimal, len(data.Prices))
	for id, price := range data.Prices {
		prices[id] = price
	}
	data.Prices = prices
	return data
}

// Price validity is expressed in business days; a business day may start after
// midnight. Keep the date label supplied by iiko rather than shifting it by UTC.
func retailBusinessDate(value string, loc *time.Location) (time.Time, error) {
	for _, layout := range []string{"2006-01-02", time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		parsed, err := time.Parse(layout, value)
		if err == nil {
			return time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, loc), nil
		}
	}
	return time.Time{}, ErrInvalidResponse
}
