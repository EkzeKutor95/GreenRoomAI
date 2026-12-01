package bot_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"greenroom-ai/internal/bot"
	"greenroom-ai/internal/iiko"
	"greenroom-ai/internal/telegram"
)

var _ = Describe("Complete workforce lists", func() {
	var app *bot.Bot
	var m *messenger
	var source *workforceSource
	BeforeEach(func() {
		m = &messenger{}
		source = &workforceSource{report: iiko.WorkforceReport{Role: "Кассир"}}
		for index := 0; index < 85; index++ {
			source.report.Employees = append(source.report.Employees, iiko.SalesEmployee{ID: fmt.Sprint(index), Name: fmt.Sprintf("Кассир %02d", index), Role: "Кассир"})
			source.report.CashShifts = append(source.report.CashShifts, iiko.CashShift{ID: fmt.Sprint(index), Number: fmt.Sprint(index)})
		}
		app = create(m, &data{}, &settings{}, bot.WithSalesWorkforce(source))
	})
	When("a complete list requires many detail buttons", func() {
		DescribeTable("delivers all text and all detail buttons automatically", func(section, prefix, lastLabel string) {
			Expect(app.Handle(context.Background(), callback(12, section))).To(Succeed())
			before := len(m.sent)
			Expect(app.Handle(context.Background(), callback(12, "p:yesterday"))).To(Succeed())
			messages := m.sent[before:]
			Expect(messages).To(HaveLen(4))
			Expect(messages[0].text).To(ContainSubstring(lastLabel))
			ids := map[string]bool{}
			for _, sent := range messages {
				Expect(sent.text).NotTo(ContainSubstring("Страница"))
				details := 0
				for _, action := range buttonData(sent.keyboard) {
					if len(action) >= len(prefix) && action[:len(prefix)] == prefix {
						ids[action] = true
						details++
					}
					Expect(action).NotTo(ContainSubstring(":page:"))
				}
				Expect(details).To(BeNumerically("<=", 40))
			}
			Expect(ids).To(HaveLen(85))
			Expect(source.calls).To(Equal(1))
		}, Entry("cashiers", "workforce:employees", "staff:employee:", "85. Кассир 84"), Entry("cash sessions", "workforce:shifts", "cash:shift:", "85. Кассовая смена №84"))
	})
	When("delivery fails after the complete text is sent", func() {
		It("returns the transport error and stops the remaining automatic messages", func() {
			Expect(app.Handle(context.Background(), callback(12, "workforce:employees"))).To(Succeed())
			before := len(m.sent)
			m.failSendAt = before + 2
			m.sendErr = telegram.ErrTransport
			err := app.Handle(context.Background(), callback(12, "p:yesterday"))
			Expect(err).To(MatchError(telegram.ErrTransport))
			Expect(m.sent).To(HaveLen(before + 2))
		})
	})
})
