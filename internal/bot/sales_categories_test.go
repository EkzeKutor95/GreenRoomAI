package bot_test

import (
	"context"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/analytics"
	"greenroom-ai/internal/bot"
	"io"
	"log/slog"
	"time"
)

type categorySales struct {
	data
	available bool
}

func (s *categorySales) Sales(_ context.Context, p analytics.Period) (analytics.Dataset, error) {
	s.calls++
	s.periods = append(s.periods, p)
	return analytics.Dataset{CategoriesAvailable: s.available, Rows: []analytics.Row{
		{Date: p.From.Format("2006-01-02"), Name: "Торт", Group: "Десерты из кухни", Category: "Кондитерские десерты", Quantity: analytics.DecimalFromInt(2), Revenue: analytics.DecimalFromInt(100)},
		{Date: p.From.Format("2006-01-02"), Name: "Пирог", Group: "Завтраки", Category: "Кондитерские десерты", Quantity: analytics.DecimalFromInt(1), Revenue: analytics.DecimalFromInt(250)},
		{Date: p.From.Format("2006-01-02"), Name: "Закуска", Group: "Десерты", Category: "Закуски", Quantity: analytics.DecimalFromInt(1), Revenue: analytics.DecimalFromInt(75)},
	}}, nil
}

var _ = Describe("Monthly dessert sales in Telegram", func() {
	var app *bot.Bot
	var sent *messenger
	var source *categorySales
	BeforeEach(func() {
		sent = &messenger{}
		source = &categorySales{available: true}
		var err error
		app, err = bot.New(bot.Config{AllowedUserIDs: []int64{12}, Location: time.UTC, DessertRules: analytics.DessertRules{Groups: []string{"Десерты", "Десерты из кухни"}, SalesCategories: []string{"Кондитерские десерты"}}}, sent, source, &settings{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		Expect(err).NotTo(HaveOccurred())
	})
	When("a month is selected from its first through last date", func() {
		It("shows the category's post-discount sales for exactly that month", func() {
			for _, action := range []string{"desserts:sales", "custom", "date:2026-11-01", "date:2026-11-30"} {
				Expect(app.Handle(context.Background(), callback(12, action))).To(Succeed())
			}
			Expect(source.periods).To(HaveLen(1))
			Expect(source.periods[0].From.Format("2006-01-02")).To(Equal("2026-11-01"))
			Expect(source.periods[0].To.Format("2006-01-02")).To(Equal("2026-12-01"))
			text := sent.sent[len(sent.sent)-1].text
			Expect(text).To(ContainSubstring("01.11.2026 — 30.11.2026"))
			Expect(text).To(ContainSubstring("Выручка от десертов: 350.00 ₽ (со скидками)"))
			Expect(text).To(ContainSubstring("Продано десертов: 3"))
		})
	})
	When("iiko cannot supply the category needed by the selection", func() {
		It("does not show a group-based subtotal as the category result", func() {
			source.available = false
			for _, action := range []string{"desserts:sales", "p:yesterday"} {
				Expect(app.Handle(context.Background(), callback(12, action))).To(Succeed())
			}
			text := sent.sent[len(sent.sent)-1].text
			Expect(text).NotTo(ContainSubstring("Выручка от десертов:"))
			Expect(text).NotTo(ContainSubstring("175.00"))
		})
	})
})
