package uconnect

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"time"
)

// commandCheckTimeout bounds one look at a command's progress. Ram's status
// endpoints sometimes sit on a request for half a minute; the app asks again
// a few seconds later anyway, so a slow place is better skipped than waited on.
const commandCheckTimeout = 12 * time.Second

// The places Ram reports a command's progress, named as they appear in logs.
const (
	sourceLastStatus    = "last-status"
	sourceStatus        = "status"
	sourceNotifications = "notifications"
)

// CommandProgress is what Ram last said about a sent command.
type CommandProgress struct {
	State CommandState
	// RamStatus is Ram's own word for it ("SUCCESS", "QUEUED", ...), kept
	// for logs and for the app to show when things go wrong. It's there
	// while the command is still going too, if Ram had a word for it.
	RamStatus string
	// Source is where the word came from: "last-status", "status" or
	// "notifications".
	Source string
}

type operationAnswer struct {
	Status         string `json:"status"`
	ResponseStatus string `json:"responseStatus"`
}

type notificationsAnswer struct {
	Notifications struct {
		Items []commandNotification `json:"items"`
	} `json:"notifications"`
}

type commandNotification struct {
	CorrelationID string `json:"correlationId"`
	// Timestamp is when Ram noted it, in milliseconds since 1970.
	Timestamp    int64 `json:"timestamp"`
	Notification struct {
		Data struct {
			Status         string `json:"status"`
			Response       string `json:"response"`
			NotificationID string `json:"notificationId"`
		} `json:"data"`
	} `json:"notification"`
}

// word is Ram's word for the command: its status, or for a failure, which
// comes without one, the reason in its response (ERR_ACV_SOC, Dec 8).
func (n commandNotification) word() string {
	return cmp.Or(n.Notification.Data.Status, n.Notification.Data.Response)
}

// commandStatusSource reads Ram's status word for a command from one place.
type commandStatusSource struct {
	name string
	read func(ctx context.Context, access Access, vin, commandID string) (string, error)
}

// sourceAnswer is one place's answer, with its position in py-uconnect's
// order so the pick between them doesn't depend on which came back first.
type sourceAnswer struct {
	order    int
	progress CommandProgress
	err      error
}

// CommandProgress asks Ram how a sent command is going. Like py-uconnect
// and the official apps, it asks three places, because not every vehicle
// reports in all of them: last-status (remote commands), the operation
// status (Locate) and the vehicle's notifications.
//
// The three are asked at once and given commandCheckTimeout between them.
// The first to say the command is done settles it. A place that fails or
// is too slow doesn't count; it's an error only when none of them answered.
func (api *VehicleAPI) CommandProgress(ctx context.Context, access Access, vin, commandID string) (CommandProgress, error) {
	checkCtx, stopChecking := context.WithTimeout(ctx, commandCheckTimeout)
	defer stopChecking()

	sources := api.commandStatusSources()
	answers := make(chan sourceAnswer, len(sources))
	for order, source := range sources {
		go func() {
			answers <- askSource(checkCtx, source, order, access, vin, commandID)
		}()
	}
	return settleProgress(answers, len(sources))
}

// commandStatusSources lists the places to ask, in py-uconnect's order.
func (api *VehicleAPI) commandStatusSources() []commandStatusSource {
	return []commandStatusSource{
		{name: sourceLastStatus, read: api.lastStatus},
		{name: sourceStatus, read: api.operationStatus},
		{name: sourceNotifications, read: api.notificationStatus},
	}
}

func askSource(ctx context.Context, source commandStatusSource, order int, access Access, vin, commandID string) sourceAnswer {
	word, err := source.read(ctx, access, vin, commandID)
	progress := CommandProgress{State: commandStateFrom(word), RamStatus: word, Source: source.name}
	return sourceAnswer{order: order, progress: progress, err: err}
}

// settleProgress waits for every place to answer or give up, but stops at
// the first one that says the command is done. Every place gives up by the
// deadline, because each request carries it.
func settleProgress(answers <-chan sourceAnswer, sourceCount int) (CommandProgress, error) {
	stillGoing := make([]*CommandProgress, sourceCount)
	failures := make([]error, sourceCount)
	for range sourceCount {
		answer := <-answers
		if answer.err != nil {
			failures[answer.order] = answer.err
			continue
		}
		if answer.progress.State != CommandPending {
			return answer.progress, nil
		}
		stillGoing[answer.order] = &answer.progress
	}
	return pendingProgress(stillGoing, failures)
}

// pendingProgress picks Ram's word for a command that's still going: the
// first place, in py-uconnect's order, that had one. With no answers at all,
// every place failed, and the first one's failure is reported.
func pendingProgress(stillGoing []*CommandProgress, failures []error) (CommandProgress, error) {
	answered := false
	for _, progress := range stillGoing {
		if progress != nil && progress.RamStatus != "" {
			return *progress, nil
		}
		answered = answered || progress != nil
	}
	if !answered {
		return CommandProgress{}, fmt.Errorf("checking on the command: %w", failures[0])
	}
	return CommandProgress{State: CommandPending}, nil
}

func (api *VehicleAPI) lastStatus(ctx context.Context, access Access, vin, commandID string) (string, error) {
	var answer operationAnswer
	err := api.get(ctx, access, operationPath(access.UID, vin, commandID, "last-status/"), nil, &answer)
	return cmp.Or(answer.Status, answer.ResponseStatus), err
}

func (api *VehicleAPI) operationStatus(ctx context.Context, access Access, vin, commandID string) (string, error) {
	var answer operationAnswer
	err := api.get(ctx, access, operationPath(access.UID, vin, commandID, "status/"), nil, &answer)
	return cmp.Or(answer.ResponseStatus, answer.Status), err
}

// notificationStatus finds the command among the vehicle's notifications.
// It's "" when the command isn't there yet.
func (api *VehicleAPI) notificationStatus(ctx context.Context, access Access, vin, commandID string) (string, error) {
	var answer notificationsAnswer
	if err := api.get(ctx, access, vehiclePath("v1", access.UID, vin, "notifications/"), nil, &answer); err != nil {
		return "", err
	}
	for _, item := range answer.Notifications.Items {
		if item.CorrelationID == commandID && item.word() != "" {
			return item.word(), nil
		}
	}
	return "", nil
}

func operationPath(uid, vin, commandID, suffix string) string {
	return vehiclePath("v1", uid, vin, "remote/"+url.PathEscape(commandID)+"/"+suffix)
}
