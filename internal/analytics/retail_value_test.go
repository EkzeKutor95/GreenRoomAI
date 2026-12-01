package analytics_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/analytics"
)

func TestStockUnitsHaveReadableLabelsWithoutConversion(t *testing.T) {
	t.Parallel()
	for _, example := range []struct{ unit, label string }{
		{"serve", "порц."}, {"Serving", "порц."}, {"portion", "порц."}, {"шт", "шт."}, {"pcs", "шт."},
		{"kg", "кг"}, {"g", "г"}, {"l", "л"}, {"ml", "мл"}, {"Custom Unit", "Custom Unit"}, {"", ""},
	} {
		t.Run(example.unit, func(t *testing.T) {
			t.Parallel()
			if got := analytics.UnitLabel(example.unit); got != example.label {
				t.Fatalf("got %q, want %q", got, example.label)
			}
		})
	}
}

var _ = Describe("Dessert retail valuation", func() {
	var report analytics.DessertStockReport
	var prices *analytics.RetailPriceList
	BeforeEach(func() {
		report = analytics.DessertStockReport{Items: []analytics.DessertStockItem{
			{ProductID: "cake", Name: "Торт", Unit: "serve", Quantity: decimal("1.25")},
			{ProductID: "pie", Name: "Пирог", Unit: "порц.", Quantity: decimal("-0.125")},
		}}
		prices = &analytics.RetailPriceList{Date: "2026-12-01", Prices: map[string]analytics.Decimal{"cake": decimal("123.45"), "pie": decimal("80")}}
	})
	When("all current base-unit prices are known", func() {
		It("multiplies signed quantities exactly and totals compatible units", func() {
			value, err := analytics.ValueDessertStock(report, prices)
			Expect(err).NotTo(HaveOccurred())
			Expect(value.Items[0].Amount.String()).To(Equal("154.3125"))
			Expect(value.Items[1].Amount.String()).To(Equal("-10"))
			Expect(value.Total.String()).To(Equal("144.3125"))
			Expect(value.Quantities).To(HaveLen(1))
			Expect(value.Quantities[0].Unit).To(Equal("порц."))
			Expect(value.Quantities[0].Quantity.String()).To(Equal("1.125"))
		})
	})
	When("the product has an explicit zero retail price", func() {
		It("accepts zero as a price rather than treating it as missing", func() {
			prices.Prices["cake"] = analytics.Decimal{}
			value, err := analytics.ValueDessertStock(report, prices)
			Expect(err).NotTo(HaveOccurred())
			Expect(value.Items[0].Price).NotTo(BeNil())
			Expect(value.Total.String()).To(Equal("-10"))
		})
	})
	When("one product is absent from the price list", func() {
		It("retains quantities and priced lines but withholds the whole monetary total", func() {
			delete(prices.Prices, "pie")
			value, err := analytics.ValueDessertStock(report, prices)
			Expect(err).NotTo(HaveOccurred())
			Expect(value.Items).To(HaveLen(2))
			Expect(value.Items[0].Amount.String()).To(Equal("154.3125"))
			Expect(value.Items[1].Amount).To(BeNil())
			Expect(value.UnpricedItems).To(Equal(1))
			Expect(value.Total).To(BeNil())
		})
	})
	When("pricing is unavailable", func() {
		It("keeps actual quantities without inventing zero-priced lines", func() {
			value, err := analytics.ValueDessertStock(report, nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(value.UnpricedItems).To(Equal(2))
			Expect(value.Quantities[0].Quantity.String()).To(Equal("1.125"))
			Expect(value.Items[0].Price).To(BeNil())
			Expect(value.Total).To(BeNil())
		})
	})
	When("different products use incompatible units", func() {
		It("totals quantities separately while summing their retail values", func() {
			report.Items[1].Unit = "kg"
			value, err := analytics.ValueDessertStock(report, prices)
			Expect(err).NotTo(HaveOccurred())
			Expect(value.Quantities).To(HaveLen(2))
			Expect(value.Total.String()).To(Equal("144.3125"))
		})
	})
	When("the same product has conflicting source units", func() {
		It("withholds pricing rather than assuming an undocumented conversion factor", func() {
			report.Items[1].ProductID = "cake"
			report.Items[1].Unit = "kg"
			value, err := analytics.ValueDessertStock(report, prices)
			Expect(err).NotTo(HaveOccurred())
			Expect(value.Quantities).To(HaveLen(2))
			Expect(value.UnpricedItems).To(Equal(2))
			Expect(value.Total).To(BeNil())
		})
	})
	When("no stock movements exist", func() {
		It("returns an exact empty total without needing prices", func() {
			value, err := analytics.ValueDessertStock(analytics.DessertStockReport{}, nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(value.Items).To(BeEmpty())
			Expect(value.Total.String()).To(Equal("0"))
		})
	})
	When("the valuation input is invalid", func() {
		DescribeTable("rejects the entire valuation", func(change string) {
			switch change {
			case "date":
				prices.Date = "2026-02-30"
			case "negative":
				prices.Prices["cake"] = decimal("-1")
			case "identity":
				report.Items[0].ProductID = ""
			case "name":
				report.Items[0].Name = ""
			case "unit":
				report.Items[0].Unit = ""
			}
			value, err := analytics.ValueDessertStock(report, prices)
			Expect(err).To(MatchError(ContainSubstring(analytics.ErrInvalidDataset.Error())))
			Expect(value.Items).To(BeEmpty())
		}, Entry("invalid date", "date"), Entry("negative price", "negative"), Entry("missing product", "identity"), Entry("missing name", "name"), Entry("missing unit", "unit"))
	})
})
