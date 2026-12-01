package iiko_test

import (
	"context"
	"encoding/json"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/analytics"
	"greenroom-ai/internal/iiko"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"
)

var _ = Describe("Comparable sales populations", func() {
	var client *iiko.Client
	var columns []iiko.Column
	var period analytics.Period
	var row map[string]any
	var requests []map[string]json.RawMessage
	BeforeEach(func() {
		loc, err := time.LoadLocation("Europe/Moscow")
		Expect(err).NotTo(HaveOccurred())
		period, err = analytics.NewPeriod("2026-11-01", "2026-11-30", loc)
		Expect(err).NotTo(HaveOccurred())
		payload, err := os.ReadFile("testdata/columns.json")
		Expect(err).NotTo(HaveOccurred())
		columns = nil
		Expect(json.Unmarshal(payload, &columns)).To(Succeed())
		columns = append(columns, iiko.Column{Name: "DishCategory", CanGroup: true}, iiko.Column{Name: "UniqOrderId.Id", DisplayName: "Order ID", Type: "ID", CanGroup: true})
		requests = nil
		row = map[string]any{"OpenDate.Typed": "2026-11-01", "DishGroup": "Завтраки", "DishCategory": "Кондитерские десерты", "DishName": "Пирог", "DishAmountInt": "1.25", "DishDiscountSumInt": "120.25", "UniqOrderId.Id": "one"}
		handler = func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/access_token":
				writeJSON(w, map[string]string{"token": token(time.Now().Add(time.Hour))})
			case "/api/1/organizations":
				writeJSON(w, map[string]any{"organizations": []any{map[string]string{"id": "org"}}})
			case "/api/reporting/v1/olap/columns/get":
				writeJSON(w, columns)
			case "/api/reporting/v1/olap/get":
				var request map[string]json.RawMessage
				Expect(json.NewDecoder(r.Body).Decode(&request)).To(Succeed())
				requests = append(requests, request)
				var aggregates []string
				Expect(json.Unmarshal(request["aggregateFields"], &aggregates)).To(Succeed())
				if len(aggregates) == 1 {
					writeJSON(w, map[string]any{"data": []any{map[string]any{"UniqOrderId": 1}}})
					return
				}
				writeJSON(w, map[string]any{"data": []any{row}})
			default:
				Fail("unexpected request " + r.URL.Path)
			}
		}
		client, err = iiko.New(iiko.Config{BaseURL: server.URL, AppID: "app", OrganizationID: "org", ClientSecret: "secret", APIKey: "key", Location: loc}, server.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)))
		Expect(err).NotTo(HaveOccurred())
	})
	When("the server supplies dish categories", func() {
		It("retains the category and exact post-discount amount with unchanged menu group", func() {
			dataset, err := client.Sales(context.Background(), period)
			Expect(err).NotTo(HaveOccurred())
			Expect(dataset.CategoriesAvailable).To(BeTrue())
			Expect(dataset.Rows[0].Category).To(Equal("Кондитерские десерты"))
			Expect(dataset.Rows[0].Group).To(Equal("Завтраки"))
			Expect(dataset.Rows[0].Revenue.String()).To(Equal("120.25"))
			var groups []string
			Expect(json.Unmarshal(requests[0]["groupByRowFields"], &groups)).To(Succeed())
			Expect(groups).To(ContainElement("DishCategory"))
		})
		It("uses identical month and deletion filters for item details and receipt totals", func() {
			_, err := client.Sales(context.Background(), period)
			Expect(err).NotTo(HaveOccurred())
			Expect(requests).To(HaveLen(2))
			for _, request := range requests {
				Expect(request["filters"]).To(MatchJSON(`[{"name":"OpenDate.Typed","filterType":"DateRange","periodType":"CUSTOM","from":"2026-11-01","to":"2026-12-01","includeLow":true,"includeHigh":false},{"name":"OrderDeleted","filterType":"IncludeValues","values":["NOT_DELETED"]},{"name":"DeletedWithWriteoff","filterType":"IncludeValues","values":["NOT_DELETED"]}]`))
			}
		})
	})

	When("cashier and cash-session sales are requested", func() {
		It("applies the same deletion filters as the sales item and receipt reports", func() {
			columns = workforceColumns()
			row = workforceRow()
			_, err := client.Workforce(context.Background(), period)
			Expect(err).NotTo(HaveOccurred())
			Expect(requests).To(HaveLen(1))
			var filters []struct {
				Name, FilterType string
				Values           []string
			}
			Expect(json.Unmarshal(requests[0]["filters"], &filters)).To(Succeed())
			Expect(filters).To(HaveLen(3))
			Expect(filters[1].Name).To(Equal("OrderDeleted"))
			Expect(filters[1].Values).To(Equal([]string{"NOT_DELETED"}))
			Expect(filters[2].Name).To(Equal("DeletedWithWriteoff"))
			Expect(filters[2].Values).To(Equal([]string{"NOT_DELETED"}))
		})
	})
	When("a returned category is null", func() {
		It("preserves an explicitly uncategorized row without fabricating a category", func() {
			row["DishCategory"] = nil
			dataset, err := client.Sales(context.Background(), period)
			Expect(err).NotTo(HaveOccurred())
			Expect(dataset.CategoriesAvailable).To(BeTrue())
			Expect(dataset.Rows[0].Category).To(BeEmpty())
		})
	})
	When("a requested category is missing or malformed", func() {
		DescribeTable("fails the complete dataset", func(missing bool) {
			if missing {
				delete(row, "DishCategory")
			} else {
				row["DishCategory"] = 3
			}
			dataset, err := client.Sales(context.Background(), period)
			Expect(err).To(MatchError(ContainSubstring(iiko.ErrInvalidResponse.Error())))
			Expect(dataset.Rows).To(BeEmpty())
		}, Entry("missing field", true), Entry("wrong type", false))
	})
	When("the server has no category grouping capability", func() {
		It("reports that capability as unavailable instead of silently claiming category support", func() {
			for index := range columns {
				if columns[index].Name == "DishCategory" {
					columns[index].CanGroup = false
				}
			}
			dataset, err := client.Sales(context.Background(), period)
			Expect(err).NotTo(HaveOccurred())
			Expect(dataset.CategoriesAvailable).To(BeFalse())
			_, err = analytics.Aggregate(period, dataset, analytics.DessertRules{SalesCategories: []string{"Кондитерские десерты"}})
			Expect(err).To(HaveOccurred())
		})
	})
	When("a required sales deletion filter is unavailable", func() {
		DescribeTable("rejects unsafe item and workforce reports before querying data", func(name string, workforce bool) {
			for index := range columns {
				if columns[index].Name == name {
					columns[index].CanFilter = false
				}
			}
			if workforce {
				// Workforce checks its own role fields before the shared population.
				columns = append(columns, workforceColumns()...)
				for index := range columns {
					if columns[index].Name == name {
						columns[index].CanFilter = false
					}
				}
				_, err := client.Workforce(context.Background(), period)
				Expect(err).To(MatchError(ContainSubstring(iiko.ErrMissingColumns.Error())))
			} else {
				_, err := client.Sales(context.Background(), period)
				Expect(err).To(MatchError(ContainSubstring(iiko.ErrMissingColumns.Error())))
			}
			Expect(requests).To(BeEmpty())
		}, Entry("deleted orders in sales", "OrderDeleted", false), Entry("deleted dishes in sales", "DeletedWithWriteoff", false), Entry("date in sales", "OpenDate.Typed", false), Entry("deleted orders in workforce", "OrderDeleted", true), Entry("deleted dishes in workforce", "DeletedWithWriteoff", true))
	})
})
