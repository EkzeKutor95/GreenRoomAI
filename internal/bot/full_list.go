package bot

import (
	"context"
	"greenroom-ai/internal/telegram"
)

// Lists are delivered completely. Large detail keyboards are sent automatically
// in bounded groups, without asking the owner to open another report page.
func (b *Bot) sendCompleteList(ctx context.Context, id int64, text string, details, navigation telegram.Keyboard) error {
	const detailRowsPerMessage = 40
	if len(details) <= detailRowsPerMessage {
		keyboard := append(append(telegram.Keyboard{}, details...), navigation...)
		return b.messenger.Send(ctx, id, text, keyboard)
	}
	if err := b.messenger.Send(ctx, id, text, navigation); err != nil {
		return err
	}
	for start := 0; start < len(details); start += detailRowsPerMessage {
		end := start + detailRowsPerMessage
		if end > len(details) {
			end = len(details)
		}
		keyboard := append(telegram.Keyboard{}, details[start:end]...)
		if end == len(details) {
			keyboard = append(keyboard, navigation...)
		}
		if err := b.messenger.Send(ctx, id, "Открыть карточку:", keyboard); err != nil {
			return err
		}
	}
	return nil
}
