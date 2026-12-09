package uconnect

import (
	"context"
	"fmt"
	"time"
)

// Notification is one of the truck's notifications from Ram: a command's
// result, or a note about the truck. Ram's own wording (title and body) is
// left out on purpose: it's written around the owner's first name and the
// truck's nickname, and may name places. So is the notification's ID,
// which holds the account ID.
type Notification struct {
	Time time.Time
	// Kind is Ram's name for what happened, like S12_RO_DOOR_LOCK_SUCCESS.
	Kind string
	// CommandID is the ID of the command this is the result of, if any.
	CommandID string
	// State is how the command went, or "" for a note that isn't a
	// command's result.
	State CommandState
	// RamStatus is Ram's word: SUCCESS, or a refusal's reason like
	// ERR_ACV_SOC.
	RamStatus string
}

// Notifications reads the truck's newest notifications, newest first. One
// page is all the activity list shows, so older pages aren't asked for.
func (api *VehicleAPI) Notifications(ctx context.Context, access Access, vin string) ([]Notification, error) {
	var answer notificationsAnswer
	if err := api.get(ctx, access, vehiclePath("v1", access.UID, vin, "notifications/"), nil, &answer); err != nil {
		return nil, fmt.Errorf("reading the notifications: %w", err)
	}
	notifications := make([]Notification, 0, len(answer.Notifications.Items))
	for _, item := range answer.Notifications.Items {
		notifications = append(notifications, item.notification())
	}
	return notifications, nil
}

func (n commandNotification) notification() Notification {
	return Notification{
		Time:      noteTime(n.Timestamp),
		Kind:      n.Notification.Data.NotificationID,
		CommandID: n.CorrelationID,
		State:     n.state(),
		RamStatus: n.word(),
	}
}

// state is "" when Ram gave no word, which is how notes that aren't a
// command's result come.
func (n commandNotification) state() CommandState {
	if n.word() == "" {
		return ""
	}
	return commandStateFrom(n.word())
}

func noteTime(milliseconds int64) time.Time {
	if milliseconds == 0 {
		return time.Time{}
	}
	return time.UnixMilli(milliseconds).UTC()
}
