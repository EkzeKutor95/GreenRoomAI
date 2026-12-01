package analytics_test

import (
	"bytes"
	"encoding/csv"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/analytics"
)

var _ = Describe("Dessert sales classification", func() {
	var source analytics.Dataset
	var rules analytics.DessertRules
	BeforeEach(func() {
		kitchen := row("one", "Торт", "Десерты из кухни", "2", "100.25")
		kitchen.Category = "Кондитерские десерты"
		breakfast := row("two", "Пирог", "Завтраки", "1", "250")
		breakfast.Category = "Кондитерские десерты"
		snack := row("one", "Закуска", "Десерты", "1", "75")
		snack.Category = "Закуски"
		source = analytics.Dataset{CategoriesAvailable: true, OrderIDsAvailable: true, Rows: []analytics.Row{kitchen, breakfast, snack}}
		rules = analytics.DessertRules{Groups: []string{"Десерты", "Десерты из кухни"}, SalesCategories: []string{"Кондитерские десерты"}}
	})
	When("the report selects a dish category", func() {
		It("includes that category across menu groups and excludes unrelated legacy groups", func() {
			report, err := analytics.Aggregate(reportPeriod(), source, rules)
			Expect(err).NotTo(HaveOccurred())
			Expect(report.DessertRevenue.String()).To(Equal("350.25"))
			Expect(report.DessertQuantity.String()).To(Equal("3"))
			Expect(*report.DessertReceipts).To(Equal(2))
			Expect(report.Revenue.String()).To(Equal("425.25"))
		})
	})
	When("category rules are explicitly disabled", func() {
		It("retains the configured group-based selection", func() {
			rules.SalesCategories = nil
			report, err := analytics.Aggregate(reportPeriod(), source, rules)
			Expect(err).NotTo(HaveOccurred())
			Expect(report.DessertRevenue.String()).To(Equal("175.25"))
		})
	})
	When("explicit product IDs supplement category rules", func() {
		It("counts matching products once without widening to their menu group", func() {
			source.Rows[2].ProductID = "included"
			source.Rows[0].ProductID = "included-too"
			source.Rows[1].ProductID = "another"
			rules.ProductIDs = []string{"included", "included-too", "included"}
			rules.SalesCategories = append(rules.SalesCategories, rules.SalesCategories...)
			report, err := analytics.Aggregate(reportPeriod(), source, rules)
			Expect(err).NotTo(HaveOccurred())
			Expect(report.DessertRevenue.String()).To(Equal("425.25"))
		})
	})
	When("a category is unknown for a row", func() {
		It("does not substitute the menu group for that category", func() {
			source.Rows[0].Category = ""
			report, err := analytics.Aggregate(reportPeriod(), source, rules)
			Expect(err).NotTo(HaveOccurred())
			Expect(report.DessertRevenue.String()).To(Equal("250"))
		})
	})
	When("the source cannot supply categories", func() {
		DescribeTable("refuses an apparently complete category report", func(empty bool) {
			source.CategoriesAvailable = false
			if empty {
				source.Rows = nil
			}
			report, err := analytics.Aggregate(reportPeriod(), source, rules)
			Expect(err).To(MatchError(ContainSubstring(analytics.ErrInvalidDataset.Error())))
			Expect(report.Items).To(BeEmpty())
		}, Entry("nonempty sales", false), Entry("empty sales", true))
	})
	When("a category sale is partly returned", func() {
		It("preserves signed discounted amounts without a price-based recalculation", func() {
			returned := source.Rows[0]
			returned.Quantity = decimal("-1")
			returned.Revenue = decimal("-50.125")
			source.Rows = append(source.Rows, returned)
			report, err := analytics.Aggregate(reportPeriod(), source, rules)
			Expect(err).NotTo(HaveOccurred())
			Expect(report.DessertRevenue.String()).To(Equal("300.125"))
			Expect(report.DessertQuantity.String()).To(Equal("2"))
		})
	})
	When("a sales CSV is exported", func() {
		It("includes the category and protects category text from spreadsheet formulas", func() {
			source.Rows[2].Category = "=unsafe"
			report, err := analytics.Aggregate(reportPeriod(), source, rules)
			Expect(err).NotTo(HaveOccurred())
			payload, err := analytics.CSV(report)
			Expect(err).NotTo(HaveOccurred())
			records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(payload, []byte{0xef, 0xbb, 0xbf}))).ReadAll()
			Expect(err).NotTo(HaveOccurred())
			Expect(records[0][7]).To(Equal("Категория"))
			Expect(records[1][7]).To(Equal("Кондитерские десерты"))
			Expect(records[3][7]).To(Equal("'=unsafe"))
		})
	})
})
