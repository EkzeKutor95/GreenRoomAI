package iiko_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/analytics"
	"greenroom-ai/internal/iiko"
)

func stockColumns() []iiko.Column {
	columns := []iiko.Column{}
	for _, name := range []string{"DateTime.DateTyped", "Product.Id", "Product.Name", "Product.MeasureUnit", "Product.TopParent", "Product.SecondParent", "Product.ThirdParent", "TransactionType", "Account.Type"} {
		columns = append(columns, iiko.Column{Name: name, Type: "STRING", CanGroup: true, CanFilter: true})
	}
	return append(columns, iiko.Column{Name: "Amount.In", CanAggregate: true}, iiko.Column{Name: "Amount.Out", CanAggregate: true})
}
func stockRow() map[string]any {
	return map[string]any{"DateTime.DateTyped": "2026-11-10T00:00:00", "Product.Id": "dessert-1", "Product.Name": "private-dessert-name", "Product.MeasureUnit": "шт", "Product.TopParent": "Меню", "Product.SecondParent": "Десерты", "Product.ThirdParent": "Десерты из кухни", "TransactionType": "PRODUCTION", "Account.Type": "INVENTORY_ASSETS", "Amount.In": "1.250", "Amount.Out": "99"}
}

type stockRequest struct {
	ReportType string   `json:"reportType"`
	Groups     []string `json:"groupByRowFields"`
	Aggregates []string `json:"aggregateFields"`
	Filters    []struct {
		Name, FilterType, PeriodType, From, To string
		IncludeLow, IncludeHigh                bool
		Values                                 []string
	} `json:"filters"`
}

// The observer signals after taking the first error snapshot, so the test can
// cancel a caller that has passed validation and is waiting for the report lock.
type observedStockContext struct {
	context.Context
	checked chan struct{}
	once    sync.Once
}

func (c *observedStockContext) Err() error {
	err := c.Context.Err()
	c.once.Do(func() { close(c.checked) })
	return err
}

var _ = Describe("Dessert production and write-off postings", func() {
	var client *iiko.Client
	var period analytics.Period
	var loc *time.Location
	var normal http.HandlerFunc
	var rows []map[string]any
	var columns []iiko.Column
	var requests []stockRequest
	var authCalls, salesMetadataCalls, transactionMetadataCalls int
	var logs bytes.Buffer
	BeforeEach(func() {
		var err error
		loc, err = time.LoadLocation("Europe/Moscow")
		Expect(err).NotTo(HaveOccurred())
		period, err = analytics.NewPeriod("2026-11-10", "2026-11-10", loc)
		Expect(err).NotTo(HaveOccurred())
		rows = []map[string]any{stockRow()}
		columns = stockColumns()
		requests = nil
		authCalls = 0
		salesMetadataCalls = 0
		transactionMetadataCalls = 0
		logs.Reset()
		normal = func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/access_token":
				authCalls++
				writeJSON(w, map[string]string{"token": token(time.Now().Add(time.Hour))})
			case "/api/1/organizations":
				writeJSON(w, map[string]any{"organizations": []any{map[string]string{"id": "org"}}})
			case "/api/reporting/v1/olap/columns/get":
				var req struct{ ReportType string }
				Expect(json.NewDecoder(r.Body).Decode(&req)).To(Succeed())
				switch req.ReportType {
				case "TRANSACTIONS":
					transactionMetadataCalls++
					writeJSON(w, columns)
				case "SALES":
					salesMetadataCalls++
					fixture(w, "columns.json")
				default:
					Fail("unexpected report type")
				}
			case "/api/reporting/v1/olap/get":
				var req stockRequest
				Expect(json.NewDecoder(r.Body).Decode(&req)).To(Succeed())
				requests = append(requests, req)
				writeJSON(w, map[string]any{"data": rows})
			default:
				Fail("unexpected Inventory, per-product, or writable API operation " + r.URL.Path)
			}
		}
		handler = normal
		client, err = iiko.New(iiko.Config{BaseURL: server.URL, AppID: "app", OrganizationID: "org", ClientSecret: "test-secret", APIKey: "test-key", Location: loc}, server.Client(), slog.New(slog.NewTextHandler(&logs, nil)))
		Expect(err).NotTo(HaveOccurred())
	})
	When("production contains both finished output and ingredient consumption", func() {
		It("requests only PRODUCTION stock receipts and retains exact units and hierarchy", func() {
			data, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.Rows).To(HaveLen(1))
			Expect(data.Rows[0].Quantity.String()).To(Equal("1.25"))
			Expect(data.Rows[0].Unit).To(Equal("шт"))
			Expect(data.Rows[0].Date).To(Equal("2026-11-10"))
			Expect(data.Rows[0].Groups).To(Equal([]string{"Меню", "Десерты", "Десерты из кухни"}))
			Expect(data.Warnings).NotTo(BeEmpty())
			Expect(requests).To(HaveLen(1))
			req := requests[0]
			Expect(req.ReportType).To(Equal("TRANSACTIONS"))
			Expect(req.Aggregates).To(Equal([]string{"Amount.In"}))
			Expect(req.Groups).To(ContainElements("DateTime.DateTyped", "Product.Id", "Product.Name", "Product.MeasureUnit", "Product.TopParent", "Product.SecondParent", "Product.ThirdParent", "TransactionType", "Account.Type"))
			Expect(req.Groups).NotTo(ContainElement("TransactionType.Code"))
			Expect(req.Filters).To(HaveLen(3))
			Expect(req.Filters[0].Name).To(Equal("DateTime.DateTyped"))
			Expect(req.Filters[0].From).To(Equal("2026-11-10"))
			Expect(req.Filters[0].To).To(Equal("2026-11-11"))
			Expect(req.Filters[0].IncludeLow).To(BeTrue())
			Expect(req.Filters[0].IncludeHigh).To(BeFalse())
			Expect(req.Filters[1].Name).To(Equal("TransactionType"))
			Expect(req.Filters[1].Values).To(Equal([]string{"PRODUCTION"}))
			Expect(req.Filters[2].Name).To(Equal("Account.Type"))
			Expect(req.Filters[2].Values).To(Equal([]string{"INVENTORY_ASSETS"}))
			Expect(logs.String()).NotTo(ContainSubstring("private-dessert-name"))
		})
	})
	When("the requested report is write-off acts", func() {
		It("requests WRITEOFF Amount.Out independently and preserves the source sign", func() {
			rows[0]["TransactionType"] = "WRITEOFF"
			rows[0]["Amount.Out"] = "-0.125"
			data, err := client.DessertStock(context.Background(), period, analytics.DessertWrittenOff)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.Rows[0].Quantity.String()).To(Equal("-0.125"))
			Expect(requests[0].Aggregates).To(Equal([]string{"Amount.Out"}))
			Expect(requests[0].Filters[1].Values).To(Equal([]string{"WRITEOFF"}))
		})
	})
	When("the caller opens the same period twice", func() {
		It("reuses cached data while isolating rows, warnings, and nested group slices", func() {
			first, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			first.Rows[0].Name = "changed"
			first.Rows[0].Groups[0] = "changed"
			first.Warnings[0] = "changed"
			second, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			Expect(requests).To(HaveLen(1))
			Expect(second.Rows[0].Name).To(Equal("private-dessert-name"))
			Expect(second.Rows[0].Groups[0]).To(Equal("Меню"))
			Expect(second.Warnings[0]).NotTo(Equal("changed"))
		})
	})
	When("both stock report kinds are opened for one period", func() {
		It("keeps independent report cache entries but shares transaction metadata", func() {
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			rows[0]["TransactionType"] = "WRITEOFF"
			rows[0]["Amount.Out"] = "2.75"
			data, err := client.DessertStock(context.Background(), period, analytics.DessertWrittenOff)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.Rows[0].Quantity.String()).To(Equal("2.75"))
			Expect(requests).To(HaveLen(2))
			Expect(transactionMetadataCalls).To(Equal(1))
		})
	})
	When("sales and transactions metadata are used in one process", func() {
		It("never overwrites the SALES metadata cache with transaction fields", func() {
			before, err := client.Columns(context.Background())
			Expect(err).NotTo(HaveOccurred())
			_, err = client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			after, err := client.Columns(context.Background())
			Expect(err).NotTo(HaveOccurred())
			Expect(after).To(Equal(before))
			Expect(salesMetadataCalls).To(Equal(1))
			Expect(transactionMetadataCalls).To(Equal(1))
		})
	})
	When("two handlers request the same report concurrently", func() {
		It("issues one OLAP batch request", func() {
			var wg sync.WaitGroup
			results := make(chan error, 2)
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
					results <- err
				}()
			}
			wg.Wait()
			close(results)
			for err := range results {
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(requests).To(HaveLen(1))
		})
	})

	When("a caller is cancelled while waiting for the same report", func() {
		It("returns cancellation instead of reading data cached by the first caller", func() {
			entered, release := make(chan struct{}), make(chan struct{})
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/reporting/v1/olap/get" {
					close(entered)
					<-release
				}
				normal(w, r)
			}
			first := make(chan error, 1)
			go func() {
				_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
				first <- err
			}()
			<-entered
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			observed := &observedStockContext{Context: ctx, checked: make(chan struct{})}
			second := make(chan error, 1)
			go func() {
				_, err := client.DessertStock(observed, period, analytics.DessertProduced)
				second <- err
			}()
			<-observed.checked
			cancel()
			close(release)
			Expect(<-first).NotTo(HaveOccurred())
			Expect(errors.Is(<-second, context.Canceled)).To(BeTrue())
			Expect(requests).To(HaveLen(1))
		})
	})

	When("the date range exceeds one OLAP window", func() {
		It("uses nonoverlapping calendar chunks no longer than thirty days", func() {
			period.To = period.From.AddDate(0, 0, 35)
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/reporting/v1/olap/get" {
					normal(w, r)
					return
				}
				var req stockRequest
				Expect(json.NewDecoder(r.Body).Decode(&req)).To(Succeed())
				requests = append(requests, req)
				row := stockRow()
				row["DateTime.DateTyped"] = req.Filters[0].From
				writeJSON(w, map[string]any{"data": []any{row}})
			}
			data, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.Rows).To(HaveLen(2))
			Expect(requests).To(HaveLen(2))
			Expect(requests[0].Filters[0].To).To(Equal(requests[1].Filters[0].From))
			for _, req := range requests {
				from, err := time.ParseInLocation("2006-01-02", req.Filters[0].From, loc)
				Expect(err).NotTo(HaveOccurred())
				to, err := time.ParseInLocation("2006-01-02", req.Filters[0].To, loc)
				Expect(err).NotTo(HaveOccurred())
				Expect(to.After(from.AddDate(0, 0, 30))).To(BeFalse())
			}
		})
	})
	When("a later date chunk fails", func() {
		It("returns an error without exposing an incomplete first chunk", func() {
			period.To = period.From.AddDate(0, 0, 35)
			calls := 0
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/reporting/v1/olap/get" {
					normal(w, r)
					return
				}
				calls++
				if calls == 2 {
					w.WriteHeader(403)
					return
				}
				writeJSON(w, map[string]any{"data": rows})
			}
			data, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(errors.Is(err, iiko.ErrPermissionDenied)).To(BeTrue())
			Expect(data.Rows).To(BeNil())
			Expect(calls).To(Equal(2))
		})
	})
	When("the API returns a sales write-off despite the requested act type", func() {
		It("rejects SESSION_WRITEOFF instead of calling it a write-off act", func() {
			rows[0]["TransactionType"] = "SESSION_WRITEOFF"
			data, err := client.DessertStock(context.Background(), period, analytics.DessertWrittenOff)
			Expect(errors.Is(err, iiko.ErrInvalidResponse)).To(BeTrue())
			Expect(data.Rows).To(BeNil())
		})
	})
	When("a ledger counter-account leaks into the response", func() {
		It("rejects noninventory account rows instead of doubling stock quantities", func() {
			rows[0]["Account.Type"] = "EXPENSES"
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(errors.Is(err, iiko.ErrInvalidResponse)).To(BeTrue())
		})
	})
	When("the response omits an identity, unit, hierarchy field, or exact quantity", func() {
		It("rejects each incomplete row instead of inventing a unit or zero quantity", func() {
			for _, field := range []string{"Product.Id", "Product.Name", "Product.MeasureUnit", "Product.SecondParent", "Amount.In"} {
				row := stockRow()
				delete(row, field)
				rows = []map[string]any{row}
				_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
				Expect(errors.Is(err, iiko.ErrInvalidResponse)).To(BeTrue(), field)
			}
		})
	})
	When("the quantity is not a decimal number", func() {
		It("rejects nonnumeric and null amounts", func() {
			for _, value := range []any{"not-a-number", nil, map[string]int{"invalid": 1}} {
				rows[0]["Amount.In"] = value
				_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
				Expect(errors.Is(err, iiko.ErrInvalidResponse)).To(BeTrue())
			}
		})
	})
	When("the source date is outside the requested range or malformed", func() {
		It("rejects those rows instead of silently shifting dates or trimming suffixes", func() {
			for _, value := range []string{"2026-11-11", "2026-11-10garbage", "2026-11-10T12:00:00"} {
				rows[0]["DateTime.DateTyped"] = value
				_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
				Expect(errors.Is(err, iiko.ErrInvalidResponse)).To(BeTrue())
			}
		})
	})
	When("a hierarchy level is explicitly empty", func() {
		It("retains the available group levels without a fabricated category", func() {
			rows[0]["Product.TopParent"] = nil
			rows[0]["Product.ThirdParent"] = ""
			data, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.Rows[0].Groups).To(Equal([]string{"Десерты"}))
		})
	})
	When("no matching movements exist", func() {
		It("returns an empty dataset with the accounting-source explanation", func() {
			rows = []map[string]any{}
			data, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.Rows).To(BeEmpty())
			Expect(data.Warnings).NotTo(BeEmpty())
		})
	})
	When("a 200 response omits the data array", func() {
		It("returns an error instead of reporting zero production", func() {
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/reporting/v1/olap/get" {
					writeJSON(w, map[string]any{})
					return
				}
				normal(w, r)
			}
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(errors.Is(err, iiko.ErrInvalidResponse)).To(BeTrue())
		})
	})
	When("a metadata capability required by the report is absent", func() {
		It("refuses the report before issuing OLAP queries", func() {
			for i := range columns {
				if columns[i].Name == "TransactionType" {
					columns[i].CanFilter = false
				}
			}
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(errors.Is(err, iiko.ErrMissingColumns)).To(BeTrue())
			Expect(requests).To(BeEmpty())
		})
	})
	When("the token expires before reading movements", func() {
		It("refreshes the token once and retries the same report", func() {
			calls := 0
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/reporting/v1/olap/get" {
					calls++
					if calls == 1 {
						w.WriteHeader(401)
						return
					}
				}
				normal(w, r)
			}
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			Expect(authCalls).To(Equal(2))
			Expect(calls).To(Equal(2))
		})
	})
	When("authorization is still rejected after refresh", func() {
		It("propagates the error without querying the blocked Inventory API or another source", func() {
			calls := 0
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/reporting/v1/olap/get" {
					calls++
					w.WriteHeader(401)
					return
				}
				normal(w, r)
			}
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(errors.Is(err, iiko.ErrUnauthorized)).To(BeTrue())
			Expect(calls).To(Equal(2))
		})
	})
	When("a temporary report failure recovers", func() {
		It("uses the existing bounded retry transport", func() {
			calls := 0
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/reporting/v1/olap/get" {
					calls++
					if calls == 1 {
						w.WriteHeader(503)
						return
					}
				}
				normal(w, r)
			}
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(err).NotTo(HaveOccurred())
			Expect(calls).To(Equal(2))
		})
	})
	When("the key can access multiple organizations", func() {
		It("refuses unscoped transaction reports", func() {
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/1/organizations" {
					writeJSON(w, map[string]any{"organizations": []any{map[string]string{"id": "org"}, map[string]string{"id": "other"}}})
					return
				}
				normal(w, r)
			}
			_, err := client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(errors.Is(err, iiko.ErrOrganizationScope)).To(BeTrue())
			Expect(requests).To(BeEmpty())
		})
	})
	When("the kind or period is invalid", func() {
		It("rejects unknown kinds and intraday intervals before any API call", func() {
			_, err := client.DessertStock(context.Background(), period, analytics.DessertStockKind("sales"))
			Expect(errors.Is(err, analytics.ErrInvalidDessertStockKind)).To(BeTrue())
			period.From = period.From.Add(time.Hour)
			_, err = client.DessertStock(context.Background(), period, analytics.DessertProduced)
			Expect(errors.Is(err, iiko.ErrUnsupportedInterval)).To(BeTrue())
			Expect(authCalls).To(BeZero())
		})
	})
})
