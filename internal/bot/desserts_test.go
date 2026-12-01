package bot_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/analytics"
	"greenroom-ai/internal/bot"
	"greenroom-ai/internal/iiko"
	"greenroom-ai/internal/telegram"
)

type dessertStockFake struct {
	calls   int
	periods []analytics.Period
	kinds   []analytics.DessertStockKind
	dataset analytics.DessertStockDataset
	err     error
}

func (s *dessertStockFake) DessertStock(_ context.Context, p analytics.Period, kind analytics.DessertStockKind) (analytics.DessertStockDataset, error) {
	s.calls++
	s.periods = append(s.periods, p)
	s.kinds = append(s.kinds, kind)
	dataset := s.dataset
	dataset.Rows = append([]analytics.DessertStockRow(nil), dataset.Rows...)
	for index := range dataset.Rows {
		if dataset.Rows[index].Date == "" {
			dataset.Rows[index].Date = p.From.Format("2006-01-02")
		}
	}
	return dataset, s.err
}

var _ = Describe("Dessert production and write-off navigation", func() {
	var m *messenger
	var d *data
	var source *dessertStockFake
	var app *bot.Bot
	var cfg bot.Config
	var logger *slog.Logger
	act := func(actions ...string) {
		for _, action := range actions {
			Expect(app.Handle(context.Background(), callback(12, action))).To(Succeed())
		}
	}
	BeforeEach(func() {
		loc, err := time.LoadLocation("Europe/Moscow")
		Expect(err).NotTo(HaveOccurred())
		cfg = bot.Config{AllowedUserIDs: []int64{12}, Location: loc, DessertRules: analytics.DessertRules{Groups: []string{"Десерты", "Десерты из кухни"}}}
		m = &messenger{}
		d = &data{}
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
		source = &dessertStockFake{dataset: analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{{ProductID: "cake-1", Name: "Чизкейк", Unit: "шт", Groups: []string{"Десерты"}, Quantity: analytics.DecimalFromInt(3)}}, Warnings: []string{"Оговорка источника первая", "Оговорка источника вторая"}}}
		app, err = bot.New(cfg, m, d, &settings{}, logger, bot.WithDessertStock(source))
		Expect(err).NotTo(HaveOccurred())
	})
	When("no dessert report has been selected", func() {
		It("opens three independent dessert views without fetching data at menu entry", func() {
			act("section:desserts")
			Expect(buttonData(m.sent[len(m.sent)-1].keyboard)).To(ContainElements("desserts:sales", "desserts:production", "desserts:writeoff"))
			Expect(source.calls).To(BeZero())
			Expect(d.calls).To(BeZero())
		})
	})
	When("the user selects dessert sales", func() {
		It("keeps existing dessert sales metrics on their separate data source", func() {
			act("section:desserts", "desserts:sales", "p:yesterday")
			Expect(d.calls).To(Equal(1))
			Expect(source.calls).To(BeZero())
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("Чеков с десертами:"))
		})
	})
	When("a stock report is requested using a calendar preset", func() {
		DescribeTable("routes calendar presets to one stock source request", func(view, preset string, kind analytics.DessertStockKind) {
			act(view, "p:"+preset)
			Expect(source.calls).To(Equal(1))
			Expect(source.kinds).To(Equal([]analytics.DessertStockKind{kind}))
			Expect(source.periods[0].Validate()).To(Succeed())
			Expect(source.periods[0].From.Hour()).To(BeZero())
			Expect(source.periods[0].To.Hour()).To(BeZero())
			Expect(source.periods[0].From.Location().String()).To(Equal("Europe/Moscow"))
			Expect(d.calls).To(BeZero())
		},
			Entry("today production", "desserts:production", "today", analytics.DessertProduced), Entry("yesterday production", "desserts:production", "yesterday", analytics.DessertProduced), Entry("seven days production", "desserts:production", "7d", analytics.DessertProduced), Entry("ten days production", "desserts:production", "10d", analytics.DessertProduced), Entry("thirty days production", "desserts:production", "30d", analytics.DessertProduced), Entry("current month production", "desserts:production", "month", analytics.DessertProduced), Entry("previous month production", "desserts:production", "previous_month", analytics.DessertProduced), Entry("write-off selection", "desserts:writeoff", "yesterday", analytics.DessertWrittenOff))
	})
	When("the user selects an inclusive custom date range", func() {
		It("uses the complete inclusive custom calendar range and accounting-date header", func() {
			act("desserts:writeoff", "custom", "date:2026-11-13", "date:2026-11-15")
			Expect(source.calls).To(Equal(1))
			Expect(source.periods[0].From.Format(time.RFC3339)).To(Equal("2026-11-13T00:00:00+03:00"))
			Expect(source.periods[0].To.Format(time.RFC3339)).To(Equal("2026-11-16T00:00:00+03:00"))
			text := m.sent[len(m.sent)-1].text
			Expect(text).To(ContainSubstring("Списанные десерты"))
			Expect(text).To(ContainSubstring("13.11.2026 — 15.11.2026"))
			Expect(text).To(ContainSubstring("По учётной дате складских проводок"))
			Expect(text).To(ContainSubstring("Расход при продаже не включён"))
		})
	})
	When("the user selects produced desserts", func() {
		It("labels production as finished-product inflow rather than ingredient consumption", func() {
			act("desserts:production", "p:yesterday")
			text := m.sent[len(m.sent)-1].text
			Expect(text).To(ContainSubstring("Произведённые десерты"))
			Expect(text).To(ContainSubstring("Приход готовых десертов"))
			Expect(text).To(ContainSubstring("Расход ингредиентов не включён"))
		})
	})
	When("the source reports corrections and different units for a dessert", func() {
		It("preserves signed decimal quantities and keeps units separate without a grand total", func() {
			signed, err := analytics.ParseDecimal("-0.125")
			Expect(err).NotTo(HaveOccurred())
			source.dataset.Rows = append(source.dataset.Rows, analytics.DessertStockRow{ProductID: "cake-1", Name: "Чизкейк", Unit: "кг", Groups: []string{"Десерты"}, Quantity: signed})
			act("desserts:production", "p:yesterday")
			text := m.sent[len(m.sent)-1].text
			Expect(text).To(ContainSubstring("Чизкейк — -0.125 кг"))
			Expect(text).To(ContainSubstring("Чизкейк — 3 шт"))
			Expect(text).NotTo(ContainSubstring("Итого:"))
			Expect(text).NotTo(ContainSubstring("Всего:"))
		})
	})
	When("the report contains more than two pages of desserts", func() {
		It("shows every long-report item through cached pages with date, source and warnings", func() {
			source.dataset.Rows = nil
			for index := 0; index < 23; index++ {
				source.dataset.Rows = append(source.dataset.Rows, analytics.DessertStockRow{ProductID: fmt.Sprintf("cake-%02d", index), Name: fmt.Sprintf("Десерт %02d", index), Unit: "шт", Groups: []string{"Десерты"}, Quantity: analytics.DecimalFromInt(int64(index + 1))})
			}
			act("desserts:production", "custom", "date:2026-11-13", "date:2026-11-15")
			first := m.sent[len(m.sent)-1]
			Expect(first.text).To(ContainSubstring("Страница 1/3"))
			Expect(first.text).To(ContainSubstring("10. Десерт 09"))
			Expect(first.text).NotTo(ContainSubstring("Десерт 10"))
			Expect(buttonData(first.keyboard)).To(ContainElement("stock:page:1"))
			act("stock:page:1")
			second := m.sent[len(m.sent)-1]
			Expect(second.text).To(ContainSubstring("Страница 2/3"))
			Expect(second.text).To(ContainSubstring("11. Десерт 10"))
			Expect(second.text).To(ContainSubstring("20. Десерт 19"))
			act("stock:page:2")
			third := m.sent[len(m.sent)-1]
			Expect(third.text).To(ContainSubstring("Страница 3/3"))
			Expect(third.text).To(ContainSubstring("23. Десерт 22"))
			Expect(buttonData(third.keyboard)).NotTo(ContainElement("stock:page:3"))
			for _, page := range []message{first, second, third} {
				Expect(page.text).To(ContainSubstring("13.11.2026 — 15.11.2026"))
				Expect(page.text).To(ContainSubstring("Приход готовых десертов"))
				Expect(page.text).To(ContainSubstring("единицах учёта iiko"))
				Expect(page.text).To(ContainSubstring("Оговорка источника первая"))
				Expect(page.text).To(ContainSubstring("Оговорка источника вторая"))
			}
			Expect(source.calls).To(Equal(1))
			Expect(d.calls).To(BeZero())
		})
	})
	When("a loaded report receives a malformed or out-of-range page callback", func() {
		DescribeTable("rejects unsafe page callbacks without another request", func(action string) {
			act("desserts:production", "p:yesterday", action)
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("устарел"))
			Expect(source.calls).To(Equal(1))
		}, Entry("negative", "stock:page:-1"), Entry("integer overflow boundary", "stock:page:9223372036854775807"), Entry("noninteger", "stock:page:not-a-page"), Entry("beyond last page", "stock:page:1"))
	})
	When("the user leaves a loaded stock report", func() {
		DescribeTable("invalidates stock pages after changing the current view", func(destination string) {
			act("desserts:production", "p:yesterday", destination, "stock:page:0")
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("устарел"))
			Expect(source.calls).To(Equal(1))
		}, Entry("dessert menu", "section:desserts"), Entry("dessert sales", "desserts:sales"), Entry("write-off period selection", "desserts:writeoff"), Entry("main menu", "home"), Entry("ordinary sales", "section:reports"), Entry("workforce menu", "workforce:employees"), Entry("cash shifts", "shifts"), Entry("another period", "periods"), Entry("custom calendar", "custom"))
	})
	When("old sales buttons are pressed after opening stock data", func() {
		It("does not route old sales CSV or top callbacks to stock data", func() {
			act("p:yesterday", "desserts:production", "p:yesterday", "csv", "top:10")
			Expect(d.calls).To(Equal(1))
			Expect(source.calls).To(Equal(1))
			Expect(m.documents).To(BeEmpty())
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("устарел"))
		})
	})
	When("an old period button is pressed before selecting a dessert view", func() {
		It("does not treat an unselected dessert submenu as a sales-report period", func() {
			act("section:desserts", "p:yesterday")
			Expect(d.calls).To(BeZero())
			Expect(source.calls).To(BeZero())
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("устарел"))
		})
	})
	When("the source successfully returns no stock movements", func() {
		It("shows a successful empty result without inventing production or write-off quantities", func() {
			source.dataset.Rows = nil
			act("desserts:writeoff", "p:yesterday")
			text := m.sent[len(m.sent)-1].text
			Expect(text).To(ContainSubstring("Операций с десертами за выбранный период не найдено"))
			Expect(text).To(ContainSubstring("Оговорка источника первая"))
			Expect(text).NotTo(ContainSubstring("0 шт"))
		})
	})
	When("the stock source rejects the request or is unavailable", func() {
		DescribeTable("does not replace classified source failures with empty success", func(cause error, expected string) {
			source.err = fmt.Errorf("private-source-detail: %w", cause)
			act("desserts:writeoff", "p:yesterday")
			last := m.sent[len(m.sent)-1]
			Expect(last.text).To(ContainSubstring(expected))
			Expect(last.text).NotTo(ContainSubstring("private-source-detail"))
			Expect(last.text).NotTo(ContainSubstring("не найдено"))
			Expect(last.text).NotTo(ContainSubstring("Чизкейк"))
			Expect(buttonData(last.keyboard)).To(ContainElements("desserts:production", "desserts:writeoff"))
		}, Entry("authorization", &iiko.APIError{Operation: "/api/reporting/v1/olap/get", Status: 401, Cause: iiko.ErrUnauthorized}, "HTTP 401"), Entry("access denied", iiko.ErrPermissionDenied, "отказала в доступе"), Entry("source service unavailable", &iiko.APIError{Operation: "/api/reporting/v1/olap/get", Status: 503, Cause: iiko.ErrUnavailable}, "HTTP 503"))
	})
	When("a new period fails after a successful stock report", func() {
		It("drops the previous stock result before a later source failure", func() {
			act("desserts:production", "p:yesterday")
			source.err = iiko.ErrUnavailable
			act("p:today", "stock:page:0")
			Expect(source.calls).To(Equal(2))
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("устарел"))
		})
	})
	When("the source contains an incomplete product row", func() {
		It("rejects incomplete source rows instead of presenting a partial product list", func() {
			source.dataset.Rows = append(source.dataset.Rows, analytics.DessertStockRow{ProductID: "invalid-unit", Name: "Десерт без единицы", Groups: []string{"Десерты"}, Quantity: analytics.DecimalFromInt(1)})
			act("desserts:production", "p:yesterday")
			text := m.sent[len(m.sent)-1].text
			Expect(text).NotTo(ContainSubstring("Чизкейк"))
			Expect(text).NotTo(ContainSubstring("не найдено"))
			act("stock:page:0")
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("устарел"))
		})
	})
	When("the sender is not allowed or uses a group chat", func() {
		It("checks allowed users and private chats before loading stock data", func() {
			Expect(app.Handle(context.Background(), callback(99, "desserts:production"))).To(Succeed())
			Expect(app.Handle(context.Background(), callback(99, "p:yesterday"))).To(Succeed())
			update := callback(12, "desserts:production")
			update.CallbackQuery.Message.Chat = telegram.Chat{ID: -100, Type: "supergroup"}
			Expect(app.Handle(context.Background(), update)).To(Succeed())
			Expect(source.calls).To(BeZero())
			Expect(d.calls).To(BeZero())
			Expect(m.sent).To(BeEmpty())
		})
	})
	When("the optional stock source is not configured", func() {
		It("reports an unconfigured optional source clearly without querying sales instead", func() {
			var err error
			app, err = bot.New(cfg, m, d, &settings{}, logger)
			Expect(err).NotTo(HaveOccurred())
			act("desserts:production", "p:yesterday")
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("не подключено"))
			Expect(d.calls).To(BeZero())
			Expect(source.calls).To(BeZero())
		})
	})
	When("the stock-source option is explicitly given nil", func() {
		It("rejects an explicitly nil stock dependency in the constructor option", func() {
			configured, err := bot.New(cfg, m, d, &settings{}, logger, bot.WithDessertStock(nil))
			Expect(err).To(MatchError(bot.ErrConfig))
			Expect(configured).To(BeNil())
		})
	})
	When("the user switches from production to write-off acts", func() {
		It("preserves the separate write-off kind after returning from production", func() {
			act("desserts:production", "p:yesterday", "section:desserts", "desserts:writeoff", "p:yesterday", "stock:page:0")
			Expect(source.kinds).To(Equal([]analytics.DessertStockKind{analytics.DessertProduced, analytics.DessertWrittenOff}))
			Expect(source.calls).To(Equal(2))
			Expect(m.sent[len(m.sent)-1].text).To(ContainSubstring("Списанные десерты"))
			Expect(strings.ToLower(m.sent[len(m.sent)-1].text)).NotTo(ContainSubstring("приход готовых"))
		})
	})

})
