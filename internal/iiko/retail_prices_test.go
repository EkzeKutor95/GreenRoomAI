package iiko_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/iiko"
)

type retailRequest struct {
	OrganizationID, TargetDate           string
	KnownRevision                        int
	IncludeNextPrices, ReturnFullDetails bool
	ProductIDs, ScheduleIDs              []string
}

var _ = Describe("Current base retail prices", func() {
	var client *iiko.Client
	var rows []map[string]any
	var response map[string]any
	var requests []retailRequest
	var status, authCalls int
	BeforeEach(func() {
		rows = []map[string]any{{"productId": "cake", "price": json.Number("123.45"), "dateFrom": "2026-11-01T04:00:00+03:00", "dateTo": nil, "scheduleId": nil, "productSizeId": nil}}
		response = map[string]any{"targetDate": "2026-12-01", "updateType": "FULL", "items": rows}
		requests = nil
		status, authCalls = 200, 0
		handler = func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/access_token":
				authCalls++
				writeJSON(w, map[string]string{"token": token(time.Now().Add(time.Hour))})
			case "/api/pricing/v1/price-list/list":
				var req retailRequest
				Expect(json.NewDecoder(r.Body).Decode(&req)).To(Succeed())
				requests = append(requests, req)
				if status != 200 {
					w.WriteHeader(status)
					return
				}
				writeJSON(w, response)
			default:
				Fail("unexpected per-product or write request " + r.URL.Path)
			}
		}
		var err error
		loc, err := time.LoadLocation("Europe/Moscow")
		Expect(err).NotTo(HaveOccurred())
		client, err = iiko.New(iiko.Config{BaseURL: server.URL, AppID: "app", OrganizationID: "org", ClientSecret: "test-secret", APIKey: "test-key", Location: loc}, server.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)))
		Expect(err).NotTo(HaveOccurred())
	})
	When("several requested IDs repeat", func() {
		It("reads one exact full snapshot with deduplicated IDs and the configured organization", func() {
			result, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake", "pie", "cake"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Date).To(Equal("2026-12-01"))
			Expect(result.Prices["cake"].String()).To(Equal("123.45"))
			Expect(result.Prices).NotTo(HaveKey("pie"))
			Expect(requests).To(HaveLen(1))
			Expect(requests[0]).To(Equal(retailRequest{OrganizationID: "org", TargetDate: "2026-12-01", KnownRevision: -1, ProductIDs: []string{"cake", "pie"}, ScheduleIDs: []string{"00000000-0000-0000-0000-000000000000"}}))
		})
	})
	When("a caller changes a returned map", func() {
		It("keeps the cached snapshot isolated and reuses it for the same ID set", func() {
			first, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"pie", "cake"})
			Expect(err).NotTo(HaveOccurred())
			delete(first.Prices, "cake")
			second, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake", "pie", "cake"})
			Expect(err).NotTo(HaveOccurred())
			Expect(second.Prices["cake"].String()).To(Equal("123.45"))
			Expect(requests).To(HaveLen(1))
		})
	})
	When("stores have the same or different base prices", func() {
		DescribeTable("accepts only a unique base price", func(other string, available bool) {
			response["items"] = append(rows, map[string]any{"productId": "cake", "price": other, "dateFrom": "2026-12-01"})
			result, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Prices).To(HaveLen(map[bool]int{true: 1, false: 0}[available]))
		}, Entry("same price", "123.450", true), Entry("different price", "124", false))
	})
	When("a price belongs to another day or a product size", func() {
		DescribeTable("leaves the product unpriced", func(field string, value any) {
			rows[0][field] = value
			result, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Prices).To(BeEmpty())
		}, Entry("expired end is exclusive", "dateTo", "2026-12-01T04:00:00"), Entry("future start", "dateFrom", "2026-12-02T00:00:00Z"), Entry("size price", "productSizeId", "size-large"))
	})
	When("the base price is explicitly zero", func() {
		It("preserves that price", func() {
			rows[0]["price"] = 0
			result, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Prices).To(HaveKey("cake"))
			Expect(result.Prices["cake"].String()).To(Equal("0"))
		})
	})
	When("the source returns an invalid snapshot", func() {
		DescribeTable("returns an error with no partial price map", func(field string, value any, topLevel bool) {
			if topLevel {
				response[field] = value
			} else {
				rows[0][field] = value
			}
			result, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).To(MatchError(ContainSubstring(iiko.ErrInvalidResponse.Error())))
			Expect(result.Prices).To(BeEmpty())
		}, Entry("different date", "targetDate", "2026-11-30", true), Entry("delta instead of full", "updateType", "DIFF", true), Entry("missing items", "items", nil, true), Entry("missing price", "price", nil, false), Entry("negative price", "price", -1, false), Entry("foreign product", "productId", "foreign", false), Entry("foreign schedule", "scheduleId", "special", false), Entry("bad start", "dateFrom", "invalid", false), Entry("bad end", "dateTo", "invalid", false))
	})
	When("iiko keeps rejecting authorization", func() {
		It("refreshes the token once and returns the refusal without caching empty success", func() {
			status = 401
			result, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).To(MatchError(ContainSubstring(iiko.ErrUnauthorized.Error())))
			Expect(result.Prices).To(BeEmpty())
			Expect(authCalls).To(Equal(2))
			Expect(requests).To(HaveLen(2))
			status = 200
			result, err = client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Prices).To(HaveKey("cake"))
		})
	})
	When("more products require another batch", func() {
		It("discards all prices if a later batch fails", func() {
			original := handler
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/pricing/v1/price-list/list" && len(requests) > 0 {
					w.WriteHeader(403)
					return
				}
				original(w, r)
			}
			ids := []string{"cake"}
			for index := 0; index < 500; index++ {
				ids = append(ids, fmt.Sprintf("z-%03d", index))
			}
			result, err := client.RetailPrices(context.Background(), "2026-12-01", ids)
			Expect(err).To(MatchError(ContainSubstring(iiko.ErrPermissionDenied.Error())))
			Expect(result.Prices).To(BeEmpty())
			Expect(requests[0].ProductIDs).To(HaveLen(500))
		})
	})
	When("input is invalid or absent", func() {
		DescribeTable("validates before any HTTP request", func(date string, ids []string, expected error) {
			result, err := client.RetailPrices(context.Background(), date, ids)
			if expected == nil {
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Prices).To(BeEmpty())
			} else {
				Expect(err).To(MatchError(ContainSubstring(expected.Error())))
			}
			Expect(requests).To(BeEmpty())
			Expect(authCalls).To(BeZero())
		}, Entry("bad date", "2026-02-30", []string{"cake"}, iiko.ErrValidation), Entry("empty ID", "2026-12-01", []string{""}, iiko.ErrValidation), Entry("empty selection", "2026-12-01", []string{}, nil))
		It("rejects an oversized product set before allocating HTTP batches", func() {
			ids := make([]string, 10001)
			for index := range ids {
				ids[index] = fmt.Sprint(index)
			}
			_, err := client.RetailPrices(context.Background(), "2026-12-01", ids)
			Expect(err).To(MatchError(iiko.ErrResultLimit))
			Expect(requests).To(BeEmpty())
		})
	})

	When("the requested set reaches the supported limit", func() {
		It("reads every unique product in bounded batches without per-item requests", func() {
			ids := make([]string, 10000)
			for index := range ids {
				ids[index] = fmt.Sprintf("cake-%05d", index)
			}
			original := handler
			handler = func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/pricing/v1/price-list/list" {
					original(w, r)
					return
				}
				var request retailRequest
				Expect(json.NewDecoder(r.Body).Decode(&request)).To(Succeed())
				requests = append(requests, request)
				items := make([]map[string]any, 0, len(request.ProductIDs))
				for _, id := range request.ProductIDs {
					items = append(items, map[string]any{"productId": id, "price": 1, "dateFrom": "2026-01-01"})
				}
				writeJSON(w, map[string]any{"targetDate": "2026-12-01", "updateType": "FULL", "items": items})
			}
			result, err := client.RetailPrices(context.Background(), "2026-12-01", append(ids, ids...))
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Prices).To(HaveLen(10000))
			Expect(requests).To(HaveLen(20))
			for _, request := range requests {
				Expect(request.ProductIDs).To(HaveLen(500))
			}
		})
	})
	When("a source response exceeds the protected row limit", func() {
		It("fails rather than silently truncating prices", func() {
			tooMany := make([]map[string]any, 50001)
			for index := range tooMany {
				tooMany[index] = rows[0]
			}
			response["items"] = tooMany
			result, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).To(MatchError(iiko.ErrResultLimit))
			Expect(result.Prices).To(BeEmpty())
		})
	})
	When("a cached caller is canceled", func() {
		It("returns cancellation rather than cached success", func() {
			_, err := client.RetailPrices(context.Background(), "2026-12-01", []string{"cake"})
			Expect(err).NotTo(HaveOccurred())
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err = client.RetailPrices(ctx, "2026-12-01", []string{"cake"})
			Expect(err).To(MatchError(context.Canceled))
			Expect(requests).To(HaveLen(1))
		})
	})
})
