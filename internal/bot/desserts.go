package bot

import (
	"context"
	"fmt"
	"strings"

	"greenroom-ai/internal/analytics"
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
	return b.messenger.Send(ctx, id, "Десерты\nВыберите продажи, производство или списание. Производство и списание определяются по складским проводкам iiko и не вычисляются из продаж.", dessertMenuKeyboard())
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
	return b.dessertStockPage(ctx, id, s, 0)
}
func (b *Bot) dessertStockPage(ctx context.Context, id int64, s *session, page int) error {
	kind, ok := dessertStockKind(s.section)
	if !ok || s.dessertStock == nil || s.dessertStock.Kind != kind {
		return ErrSelection
	}
	report := s.dessertStock
	start, end, err := pageBounds(len(report.Items), page)
	if err != nil {
		return err
	}
	title, source := "Произведённые десерты", "Приход готовых десертов по проводкам актов приготовления. Расход ингредиентов не включён."
	if kind == analytics.DessertWrittenOff {
		title = "Списанные десерты"
		source = "По проводкам актов списания. Расход при продаже не включён."
	}
	pages := 1
	if len(report.Items) > 0 {
		pages = (len(report.Items)-1)/menuPageSize + 1
	}
	var text strings.Builder
	fmt.Fprintf(&text, "%s\nПериод: %s\nПо учётной дате складских проводок.\n%s\nСтраница %d/%d\n", title, periodDates(report.Period), source, page+1, pages)
	if len(report.Items) == 0 {
		text.WriteString("\nОпераций с десертами за выбранный период не найдено.")
	}
	for index := start; index < end; index++ {
		item := report.Items[index]
		fmt.Fprintf(&text, "\n%d. %s — %s %s", index+1, item.Name, item.Quantity.String(), item.Unit)
	}
	text.WriteString("\n\nКоличество приведено в единицах учёта iiko; разные единицы не складываются.")
	keyboard := telegram.Keyboard{}
	if row := pageNavigation(page, len(report.Items), "stock:page:"); len(row) > 0 {
		keyboard = append(keyboard, row)
	}
	keyboard = append(keyboard, []telegram.Button{{Text: "Другой период", Data: "periods"}}, []telegram.Button{{Text: "← Десерты", Data: "section:desserts"}, {Text: "Меню", Data: "home"}})
	return b.messenger.Send(ctx, id, reportWarnings(text.String(), report.Warnings), keyboard)
}
