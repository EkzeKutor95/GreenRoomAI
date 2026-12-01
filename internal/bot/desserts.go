package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"greenroom-ai/internal/analytics"
	"greenroom-ai/internal/iiko"
	"greenroom-ai/internal/telegram"
)

type DessertStockSource interface {
	DessertStock(context.Context, analytics.Period, analytics.DessertStockKind) (analytics.DessertStockDataset, error)
}

func WithDessertStock(source DessertStockSource) Option {
	return func(b *Bot) error {
		if source == nil {
			return ErrConfig
		}
		b.dessertStockSource = source
		return nil
	}
}

type RetailPriceSource interface {
	RetailPrices(context.Context, string, []string) (analytics.RetailPriceList, error)
}

func WithRetailPrices(source RetailPriceSource) Option {
	return func(b *Bot) error {
		if source == nil {
			return ErrConfig
		}
		b.retailPrices = source
		return nil
	}
}

func dessertMenuKeyboard() telegram.Keyboard {
	return telegram.Keyboard{{{Text: "Проданные", Data: "desserts:sales"}}, {{Text: "Произведённые", Data: "desserts:production"}}, {{Text: "Списанные", Data: "desserts:writeoff"}}, {{Text: "← Главное меню", Data: "home"}}}
}
func (b *Bot) dessertsHome(ctx context.Context, id int64, s *session) error {
	s.section = "desserts_home"
	s.start = ""
	s.first = nil
	s.report = nil
	s.dessertStock = nil
	s.workforce = nil
	s.clearDirectory()
	return b.messenger.Send(ctx, id, "Десерты", dessertMenuKeyboard())
}
func (b *Bot) dessertPeriods(ctx context.Context, id int64, s *session, section string) error {
	if section != "desserts" {
		if _, ok := dessertStockKind(section); !ok {
			return ErrSelection
		}
	}
	s.section = section
	s.start = ""
	s.first = nil
	s.report = nil
	s.dessertStock = nil
	s.workforce = nil
	s.clearDirectory()
	return b.periodMenu(ctx, id)
}
func dessertStockKind(section string) (analytics.DessertStockKind, bool) {
	switch section {
	case "dessert_production":
		return analytics.DessertProduced, true
	case "dessert_writeoff":
		return analytics.DessertWrittenOff, true
	default:
		return "", false
	}
}
func (b *Bot) dessertStockPeriod(ctx context.Context, id int64, s *session, p analytics.Period) error {
	s.report = nil
	s.dessertStock = nil
	kind, ok := dessertStockKind(s.section)
	if !ok {
		return ErrSelection
	}
	if err := validatePeriod(p); err != nil {
		return err
	}
	if b.dessertStockSource == nil {
		return b.messenger.Send(ctx, id, "Получение данных о производстве и списании десертов не подключено в этой конфигурации приложения. Продажи десертов доступны отдельно.", dessertMenuKeyboard())
	}
	data, err := b.dessertStockSource.DessertStock(ctx, p, kind)
	if err != nil {
		return fmt.Errorf("load dessert stock: %w", err)
	}
	report, err := analytics.AggregateDessertStock(p, kind, data, b.cfg.DessertRules)
	if err != nil {
		return fmt.Errorf("aggregate dessert stock: %w", err)
	}
	s.dessertStock = &report
	return b.sendDessertStock(ctx, id, s)
}
func (b *Bot) sendDessertStock(ctx context.Context, id int64, s *session) error {
	kind, ok := dessertStockKind(s.section)
	if !ok || s.dessertStock == nil || s.dessertStock.Kind != kind {
		return ErrSelection
	}
	report := s.dessertStock
	priceTime := time.Now().In(b.cfg.Location)
	date := priceTime.Format("2006-01-02")
	var prices *analytics.RetailPriceList
	priceIssue := "цены не подключены"
	if len(report.Items) > 0 && b.retailPrices != nil {
		ids := make([]string, 0, len(report.Items))
		for _, item := range report.Items {
			ids = append(ids, item.ProductID)
		}
		list, err := b.retailPrices.RetailPrices(ctx, date, ids)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			b.logger.Warn("dessert retail price lookup failed", "error", err)
			priceIssue = "цены iiko недоступны"
			var apiError *iiko.APIError
			if errors.As(err, &apiError) && apiError.Status != 0 {
				priceIssue = fmt.Sprintf("iiko HTTP %d", apiError.Status)
			}
		} else {
			if list.Date != date {
				return fmt.Errorf("retail price scope: %w", iiko.ErrInvalidResponse)
			}
			prices = &list
		}
	}
	valuation, err := analytics.ValueDessertStock(*report, prices)
	if err != nil {
		return fmt.Errorf("value dessert stock: %w", err)
	}
	if prices != nil && valuation.UnpricedItems > 0 {
		b.logger.Warn("dessert valuation has unpriced items", "date", date, "kind", kind, "unpriced_items", valuation.UnpricedItems)
	}
	title, quantityCaption := "Произведённые десерты", "Всего произведено"
	if kind == analytics.DessertWrittenOff {
		title, quantityCaption = "Списанные десерты", "Всего списано"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n%s\n", title, periodDates(report.Period))
	if len(valuation.Items) == 0 {
		text.WriteString("\nОпераций с десертами не найдено.\n")
	}
	for index, item := range valuation.Items {
		fmt.Fprintf(&text, "\n%d. %s — %s %s", index+1, item.Name, item.Quantity.String(), analytics.UnitLabel(item.Unit))
		if item.Price != nil {
			fmt.Fprintf(&text, " × %s ₽ = %s ₽", item.Price.String(), item.Amount.Fixed(2))
		} else {
			text.WriteString(" × цена недоступна")
		}
	}
	quantities := make([]string, 0, len(valuation.Quantities))
	for _, total := range valuation.Quantities {
		quantities = append(quantities, total.Quantity.String()+" "+total.Unit)
	}
	quantityText := strings.Join(quantities, "; ")
	if quantityText == "" {
		quantityText = "0"
	}
	fmt.Fprintf(&text, "\n\n%s: %s\n", quantityCaption, quantityText)
	if valuation.Total != nil {
		fmt.Fprintf(&text, "Итого: %s ₽", valuation.Total.Fixed(2))
		if prices != nil {
			fmt.Fprintf(&text, " (цены на %s)", priceTime.Format("02.01.2006"))
		}
	} else if prices == nil {
		fmt.Fprintf(&text, "Итого: недоступно (%s)", priceIssue)
	} else {
		fmt.Fprintf(&text, "Итого: недоступно — нет однозначной цены для %d позиций", valuation.UnpricedItems)
	}
	keyboard := telegram.Keyboard{{{Text: "Другой период", Data: "periods"}}, {{Text: "← Десерты", Data: "section:desserts"}, {Text: "Меню", Data: "home"}}}
	return b.messenger.Send(ctx, id, text.String(), keyboard)
}
