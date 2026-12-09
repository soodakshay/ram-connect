package truck

import "context"

// Who sent a command, so the activity list can say whether it came from
// the app or from the warm-up schedule.
const (
	SenderApp      = "app"
	SenderSchedule = "schedule"
)

type senderKey struct{}

// WithSender marks the commands sent with ctx as coming from sender.
func WithSender(ctx context.Context, sender string) context.Context {
	return context.WithValue(ctx, senderKey{}, sender)
}

// SenderOf says who is sending with ctx. Unmarked commands come from the
// app, since that's how every command was sent before the schedule.
func SenderOf(ctx context.Context) string {
	if sender, marked := ctx.Value(senderKey{}).(string); marked {
		return sender
	}
	return SenderApp
}
