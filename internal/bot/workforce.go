package bot

import (
	"context"
	"fmt"
	"greenroom-ai/internal/analytics"
	"greenroom-ai/internal/iiko"
	"greenroom-ai/internal/telegram"
	"strings"
	"time"
)

func (b *Bot) employeesHome(ctx context.Context, id int64, s *session) error {
	s.section = "employees_home"
	s.start = ""
	s.first = nil
	s.report = nil
	s.workforce = nil
	s.dessertStock = nil
	s.employee = nil
	s.employees = nil
	s.directoryLoaded = false
	return b.messenger.Send(ctx, id, "Сотрудники", employeeHomeKeyboard())
}
func employeeHomeKeyboard() telegram.Keyboard {
	return telegram.Keyboard{{{Text: "Кассиры по продажам", Data: "workforce:employees"}}, {{Text: "Кадровый справочник", Data: "employees:directory"}}, {{Text: "← Главное меню", Data: "home"}}}
}
func (b *Bot) shiftsHome(ctx context.Context, id int64, s *session) error {
	s.clearDirectory()
	s.section = "shifts_home"
	s.start = ""
	s.first = nil
	s.report = nil
	s.workforce = nil
	s.dessertStock = nil
	return b.messenger.Send(ctx, id, "Смены", telegram.Keyboard{{{Text: "Кассовые смены по продажам", Data: "workforce:shifts"}}, {{Text: "Личные смены и явки", Data: "shifts:personal"}}, {{Text: "← Главное меню", Data: "home"}}})
}
func (b *Bot) personalShiftInfo(ctx context.Context, id int64) error {
	return b.messenger.Send(ctx, id, "История личных смен недоступна.", telegram.Keyboard{{{Text: "Кадровый справочник и явки", Data: "employees:directory"}}, {{Text: "Кассовые смены по продажам", Data: "workforce:shifts"}}, {{Text: "← Смены", Data: "shifts"}}})
}
func (b *Bot) workforcePeriods(ctx context.Context, id int64, s *session, section string) error {
	s.clearDirectory()
	s.section = section
	s.start = ""
	s.first = nil
	s.report = nil
	s.workforce = nil
	s.dessertStock = nil
	s.employee = nil
	return b.periodMenu(ctx, id)
}
func (b *Bot) workforcePeriod(ctx context.Context, id int64, s *session, p analytics.Period) error {
	s.workforce = nil
	s.dessertStock = nil
	if err := validatePeriod(p); err != nil {
		return err
	}
	if b.workforceSource == nil {
		return b.messenger.Send(ctx, id, "Аналитика кассиров и кассовых смен не подключена в этой конфигурации приложения.", homeKeyboard())
	}
	report, err := b.workforceSource.Workforce(ctx, p)
	if err != nil {
		return fmt.Errorf("load workforce sales: %w", err)
	}
	if !report.Period.From.Equal(p.From) || !report.Period.To.Equal(p.To) || report.Role != "Кассир" {
		return fmt.Errorf("workforce scope or role: %w", iiko.ErrInvalidResponse)
	}
	for _, employee := range report.Employees {
		if employee.Role != report.Role {
			return fmt.Errorf("mixed workforce roles: %w", iiko.ErrInvalidResponse)
		}
	}
	s.workforce = &report
	if s.section == "sales_staff" {
		return b.salesStaff(ctx, id, s, 0)
	}
	return b.cashShifts(ctx, id, s, 0)
}

func periodDates(p analytics.Period) string {
	return p.From.Format("02.01.2006") + " — " + p.To.AddDate(0, 0, -1).Format("02.01.2006")
}
func (b *Bot) salesStaff(ctx context.Context, id int64, s *session, page int) error {
	if page != 0 || s.section != "sales_staff" || s.workforce == nil {
		return ErrSelection
	}
	snapshot := s.workforce
	var text strings.Builder
	text.WriteString("Кассиры по продажам\n" + periodDates(snapshot.Period) + "\n")
	details := telegram.Keyboard{}
	if len(snapshot.Employees) == 0 {
		text.WriteString("\nПродаж по кассирам за период не найдено.")
	}
	for index, employee := range snapshot.Employees {
		label := employee.Name
		if employee.ID == "" {
			label = "Кассир не указан"
		}
		fmt.Fprintf(&text, "\n%d. %s — %s ₽; %s ед.; %d чеков", index+1, label, employee.Revenue.Fixed(2), employee.Quantity.String(), employee.Receipts)
		if employee.ID != "" {
			details = append(details, []telegram.Button{{Text: employee.Name, Data: "staff:employee:" + employee.ID}})
		}
	}
	navigation := telegram.Keyboard{{{Text: "Другой период", Data: "periods"}}, {{Text: "← Сотрудники", Data: "employees"}, {Text: "Меню", Data: "home"}}}
	return b.sendCompleteList(ctx, id, text.String(), details, navigation)
}
func averageReceipt(revenue analytics.Decimal, receipts int) (string, error) {
	if receipts < 0 {
		return "", iiko.ErrInvalidResponse
	}
	if receipts == 0 {
		return "недоступен: чеков нет", nil
	}
	average, err := revenue.Div(analytics.DecimalFromInt(int64(receipts)))
	if err != nil {
		return "", err
	}
	return average.Fixed(2) + " ₽", nil
}
func (b *Bot) salesEmployee(ctx context.Context, id int64, s *session, employeeID string) error {
	if s.section != "sales_staff" || s.workforce == nil || employeeID == "" {
		return ErrSelection
	}
	for _, employee := range s.workforce.Employees {
		if employee.ID != employeeID {
			continue
		}
		average, err := averageReceipt(employee.Revenue, employee.Receipts)
		if err != nil {
			return err
		}
		text := fmt.Sprintf("%s\nРоль в отчёте: %s\nПериод: %s\nПродажи, зарегистрированные кассиром: %s ₽\nПродано единиц: %s\nЧеков: %d\nСредний чек: %s", employee.Name, employee.Role, periodDates(s.workforce.Period), employee.Revenue.Fixed(2), employee.Quantity.String(), employee.Receipts, average)
		return b.messenger.Send(ctx, id, text, telegram.Keyboard{{{Text: "← Все кассиры", Data: "staff:page:0"}}, {{Text: "Другой период", Data: "periods"}}, {{Text: "← Сотрудники", Data: "employees"}}})
	}
	return ErrSelection
}
func (b *Bot) cashShifts(ctx context.Context, id int64, s *session, page int) error {
	if page != 0 || s.section != "cash_shifts" || s.workforce == nil {
		return ErrSelection
	}
	snapshot := s.workforce
	var text strings.Builder
	text.WriteString("Кассовые смены по продажам\n" + periodDates(snapshot.Period) + "\n")
	details := telegram.Keyboard{}
	if len(snapshot.CashShifts) == 0 {
		text.WriteString("\nПродаж по кассовым сменам за период не найдено.")
	}
	for index, shift := range snapshot.CashShifts {
		label := cashShiftLabel(shift)
		fmt.Fprintf(&text, "\n%d. %s — %s ₽; %s ед.; %d чеков", index+1, label, shift.Revenue.Fixed(2), shift.Quantity.String(), shift.Receipts)
		if shift.ID != "" {
			details = append(details, []telegram.Button{{Text: label, Data: "cash:shift:" + shift.ID}})
		}
	}
	navigation := telegram.Keyboard{{{Text: "Другой период", Data: "periods"}}, {{Text: "← Смены", Data: "shifts"}, {Text: "Меню", Data: "home"}}}
	return b.sendCompleteList(ctx, id, text.String(), details, navigation)
}
func cashShiftLabel(shift iiko.CashShift) string {
	if shift.Number != "" {
		return "Кассовая смена №" + shift.Number
	}
	if shift.ID == "" {
		return "Кассовая смена не указана"
	}
	return "Кассовая смена " + shift.ID
}
func (b *Bot) cashShift(ctx context.Context, id int64, s *session, shiftID string) error {
	if s.section != "cash_shifts" || s.workforce == nil || shiftID == "" {
		return ErrSelection
	}
	for _, shift := range s.workforce.CashShifts {
		if shift.ID != shiftID {
			continue
		}
		average, err := averageReceipt(shift.Revenue, shift.Receipts)
		if err != nil {
			return err
		}
		text := fmt.Sprintf("%s\nПериод: %s\nПродажи в выбранном периоде: %s ₽\nПродано единиц: %s\nЧеков: %d\nСредний чек: %s\n", cashShiftLabel(shift), periodDates(s.workforce.Period), shift.Revenue.Fixed(2), shift.Quantity.String(), shift.Receipts, average)
		text += "\nПервое открытие заказа в выборке: " + orderTime(shift.FirstOrderOpened, b.cfg.Location) + "\nПоследнее закрытие заказа в выборке: " + orderTime(shift.LastOrderClosed, b.cfg.Location)
		return b.messenger.Send(ctx, id, text, telegram.Keyboard{{{Text: "← Все кассовые смены", Data: "cash:page:0"}}, {{Text: "Другой период", Data: "periods"}}, {{Text: "← Смены", Data: "shifts"}}})
	}
	return ErrSelection
}
func orderTime(value *time.Time, loc *time.Location) string {
	if value == nil {
		return "не указано"
	}
	return value.In(loc).Format("02.01.2006 15:04")
}
func (b *Bot) errorKeyboard(s *session) telegram.Keyboard {
	switch s.section {
	case "desserts_home", "desserts", "dessert_production", "dessert_writeoff":
		return dessertMenuKeyboard()
	case "employees":
		return employeeHomeKeyboard()
	case "sales_staff":
		return telegram.Keyboard{{{Text: "Повторить выбор периода", Data: "workforce:employees"}}, {{Text: "← Сотрудники", Data: "employees"}, {Text: "Меню", Data: "home"}}}
	case "cash_shifts":
		return telegram.Keyboard{{{Text: "Повторить выбор периода", Data: "workforce:shifts"}}, {{Text: "← Смены", Data: "shifts"}, {Text: "Меню", Data: "home"}}}
	default:
		return homeKeyboard()
	}
}
