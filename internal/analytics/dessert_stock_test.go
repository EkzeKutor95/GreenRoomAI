package analytics_test

import (
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/analytics"
)

func stockRow(id, name, unit, quantity string, groups ...string) analytics.DessertStockRow {
	return analytics.DessertStockRow{Date: "2026-11-10", ProductID: id, Name: name, Unit: unit, Groups: groups, Quantity: decimal(quantity)}
}

var _ = Describe("Dessert production and write-off quantities", func() {
	When("the source reports fractional production in different units", func() {
		It("sums exactly per product and unit and preserves the selected stock kind", func() {
			source := analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{
				stockRow("cake", "Чизкейк", "кг", "0.1", "Десерты"), stockRow("cake", "Чизкейк", "кг", "0.2", "Десерты"), stockRow("cake", "Чизкейк", "шт", "2", "Десерты"),
			}, Warnings: []string{"Источник: iiko OLAP TRANSACTIONS, PRODUCTION / Amount.In."}}
			report, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertProduced, source, analytics.DessertRules{Groups: []string{"Десерты"}})
			Expect(err).NotTo(HaveOccurred())
			Expect(report.Period).To(Equal(reportPeriod()))
			Expect(report.Kind).To(Equal(analytics.DessertProduced))
			Expect(report.Items).To(HaveLen(2))
			Expect(report.Items[0].Unit).To(Equal("кг"))
			Expect(report.Items[0].Quantity.String()).To(Equal("0.3"))
			Expect(report.Items[1].Unit).To(Equal("шт"))
			Expect(report.Items[1].Quantity.String()).To(Equal("2"))
			Expect(source.Rows[0].Quantity.String()).To(Equal("0.1"))
		})
	})
	When("desserts are marked at different hierarchy levels or explicitly by ID", func() {
		It("matches exact names or IDs once without counting repeated group levels twice", func() {
			rows := []analytics.DessertStockRow{
				stockRow("top", "Торт", "шт", "1", "Десерты", "Кухня", "Торты"),
				stockRow("second", "Пирог", "шт", "2", "Кухня", "Десерты из кухни", "Пироги"),
				stockRow("third", "Кекс", "шт", "3", "Кухня", "Выпечка", "Десерты"),
				stockRow("id-only", "Мусс", "шт", "4", "Прочее"),
				stockRow("repeat", "Эклер", "шт", "5", "Десерты", "Десерты"),
				stockRow("case-sensitive", "Не десерт", "шт", "100", "десерты"),
			}
			report, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertProduced, analytics.DessertStockDataset{Rows: rows}, analytics.DessertRules{Groups: []string{"Десерты", "Десерты из кухни"}, ProductIDs: []string{"id-only", "id-only"}})
			Expect(err).NotTo(HaveOccurred())
			Expect(report.Items).To(HaveLen(5))
			quantities := map[string]string{}
			for _, item := range report.Items {
				quantities[item.ProductID] = item.Quantity.String()
			}
			Expect(quantities).To(Equal(map[string]string{"top": "1", "second": "2", "third": "3", "id-only": "4", "repeat": "5"}))
		})
	})
	When("a production transaction includes zero inflow ingredient rows", func() {
		It("does not report ingredients or infer produced quantities from other movements", func() {
			rows := []analytics.DessertStockRow{stockRow("finished", "Торт", "шт", "7", "Десерты"), stockRow("ingredient", "Ингредиент", "кг", "0", "Десерты"), stockRow("unclassified", "Другое изделие", "шт", "200", "Кухня")}
			report, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertProduced, analytics.DessertStockDataset{Rows: rows}, analytics.DessertRules{Groups: []string{"Десерты"}})
			Expect(err).NotTo(HaveOccurred())
			Expect(report.Items).To(HaveLen(1))
			Expect(report.Items[0].ProductID).To(Equal("finished"))
			Expect(report.Items[0].Quantity.String()).To(Equal("7"))
		})
	})
	When("the source reports signed write-off corrections", func() {
		It("retains their sign instead of using absolute values or estimating from sales", func() {
			report, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertWrittenOff, analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{stockRow("cake", "Чизкейк", "шт", "-2.25")}}, analytics.DessertRules{ProductIDs: []string{"cake"}})
			Expect(err).NotTo(HaveOccurred())
			Expect(report.Kind).To(Equal(analytics.DessertWrittenOff))
			Expect(report.Items).To(HaveLen(1))
			Expect(report.Items[0].Quantity.String()).To(Equal("-2.25"))
		})
	})
	When("different products have the same display name", func() {
		It("keeps their identities separate and orders ties deterministically", func() {
			report, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertProduced, analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{stockRow("b", "Торт", "шт", "2", "Десерты"), stockRow("a", "Торт", "шт", "1", "Десерты")}}, analytics.DessertRules{Groups: []string{"Десерты"}})
			Expect(err).NotTo(HaveOccurred())
			Expect(report.Items).To(HaveLen(2))
			Expect(report.Items[0].ProductID).To(Equal("a"))
			Expect(report.Items[1].ProductID).To(Equal("b"))
		})
	})
	When("the source contains no matching nonzero movements", func() {
		It("returns an empty report without manufacturing production or write-offs", func() {
			for _, rows := range [][]analytics.DessertStockRow{nil, {stockRow("cake", "Торт", "шт", "0", "Десерты")}, {stockRow("bread", "Хлеб", "шт", "10", "Выпечка")}} {
				report, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertProduced, analytics.DessertStockDataset{Rows: rows}, analytics.DessertRules{Groups: []string{"Десерты"}})
				Expect(err).NotTo(HaveOccurred())
				Expect(report.Items).To(BeEmpty())
			}
		})
	})
	When("the data adapter supplies source limitations", func() {
		It("copies those warnings without changing or inventing provenance", func() {
			source := analytics.DessertStockDataset{Warnings: []string{"Источник: TRANSACTIONS; только проведённые операции."}}
			report, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertWrittenOff, source, analytics.DessertRules{})
			Expect(err).NotTo(HaveOccurred())
			source.Warnings[0] = "changed"
			Expect(report.Warnings).To(Equal([]string{"Источник: TRANSACTIONS; только проведённые операции."}))
		})
	})
	When("the period is invalid or does not use whole local calendar dates", func() {
		It("rejects it instead of widening it silently", func() {
			valid := reportPeriod()
			for _, period := range []analytics.Period{{}, {From: valid.To, To: valid.From}, {From: valid.From, To: valid.From.AddDate(0, 0, 367)}, {From: valid.From.Add(time.Hour), To: valid.To}, {From: valid.From, To: valid.To.Add(time.Hour)}} {
				_, err := analytics.AggregateDessertStock(period, analytics.DessertProduced, analytics.DessertStockDataset{}, analytics.DessertRules{})
				Expect(errors.Is(err, analytics.ErrInvalidPeriod)).To(BeTrue())
			}
		})
	})
	When("a report kind is not production or write-off", func() {
		It("rejects unknown kinds including sales", func() {
			for _, kind := range []analytics.DessertStockKind{"", "sales", "Production"} {
				_, err := analytics.AggregateDessertStock(reportPeriod(), kind, analytics.DessertStockDataset{}, analytics.DessertRules{})
				Expect(err).To(MatchError(analytics.ErrInvalidDessertStockKind))
			}
		})
	})
	When("a movement lacks identity, name, unit or a valid date", func() {
		It("rejects the incomplete source rather than presenting plausible zero quantities", func() {
			valid := stockRow("cake", "Торт", "шт", "1", "Десерты")
			for _, change := range []func(*analytics.DessertStockRow){func(row *analytics.DessertStockRow) { row.ProductID = "" }, func(row *analytics.DessertStockRow) { row.Name = "" }, func(row *analytics.DessertStockRow) { row.Unit = "" }, func(row *analytics.DessertStockRow) { row.Date = "" }, func(row *analytics.DessertStockRow) { row.Date = "2026-11-10junk" }, func(row *analytics.DessertStockRow) { row.Date = "2026-11-10T00:00:00" }, func(row *analytics.DessertStockRow) { row.Date = "2026-11-09" }, func(row *analytics.DessertStockRow) { row.Date = "2026-11-11" }} {
				row := valid
				change(&row)
				_, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertProduced, analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{row}}, analytics.DessertRules{Groups: []string{"Десерты"}})
				Expect(errors.Is(err, analytics.ErrInvalidDataset)).To(BeTrue())
			}
		})
	})
	When("the same product and unit appear with conflicting names", func() {
		It("rejects ambiguous metadata instead of choosing one historical name silently", func() {
			_, err := analytics.AggregateDessertStock(reportPeriod(), analytics.DessertProduced, analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{stockRow("cake", "Торт", "шт", "1", "Десерты"), stockRow("cake", "Другой торт", "шт", "1", "Десерты")}}, analytics.DessertRules{Groups: []string{"Десерты"}})
			Expect(err).To(MatchError(ContainSubstring("conflicting dessert stock names")))
		})
	})
	When("a local calendar day crosses a daylight saving transition", func() {
		It("accepts whole 23-hour and 25-hour dates without using a fixed duration", func() {
			location, err := time.LoadLocation("America/New_York")
			Expect(err).NotTo(HaveOccurred())
			for _, date := range []string{"2026-03-08", "2026-11-01"} {
				period, err := analytics.NewPeriod(date, date, location)
				Expect(err).NotTo(HaveOccurred())
				row := stockRow("cake", "Торт", "шт", "1", "Десерты")
				row.Date = date
				report, err := analytics.AggregateDessertStock(period, analytics.DessertProduced, analytics.DessertStockDataset{Rows: []analytics.DessertStockRow{row}}, analytics.DessertRules{Groups: []string{"Десерты"}})
				Expect(err).NotTo(HaveOccurred())
				Expect(report.Items).To(HaveLen(1))
			}
		})
	})
})
