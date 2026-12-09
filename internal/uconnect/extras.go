package uconnect

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// ErrNotOffered means Ram has no such thing for this truck: it answered
// 404, as it does for services a vehicle doesn't have.
var ErrNotOffered = errors.New("ram doesn't offer this for the truck")

// ErrUnreadable means Ram answered, but not in a shape we understand.
var ErrUnreadable = errors.New("ram's answer isn't one we can read")

// Recall is a recall campaign Ram lists for the truck, in the shape
// scripts/probe_extras.py showed on Dec 8.
type Recall struct {
	ID string `json:"id"`
	// RecallNumber is the safety agency's number, the one a dealer asks
	// for.
	RecallNumber     string     `json:"recallNumber,omitempty"`
	Kind             string     `json:"kind,omitempty"`
	Title            string     `json:"title,omitempty"`
	ConditionAndRisk string     `json:"conditionAndRisk,omitempty"`
	Repair           string     `json:"repair,omitempty"`
	StartedOn        *time.Time `json:"startedOn,omitempty"`
	// Status is Ram's word for where the recall stands, like "COMPLETE".
	Status string `json:"status,omitempty"`
	// Dismissed means someone hid it in Ram's app, which doesn't fix it.
	Dismissed bool `json:"dismissed"`
}

// Open says whether the recall still needs a repair.
func (r Recall) Open() bool {
	return !strings.EqualFold(strings.TrimSpace(r.Status), "COMPLETE")
}

// TheftAlarm says whether the theft alarm's alerts are paused. Ram can be
// told to hold them back for a while.
type TheftAlarm struct {
	AlertsPaused bool `json:"alertsPaused"`
	// PausedFor is Ram's word for how long, like "TWOHOURS".
	PausedFor   string     `json:"pausedFor,omitempty"`
	PausedSince *time.Time `json:"pausedSince,omitempty"`
}

// StolenVehicleTracking says whether Ram is tracking the truck as stolen
// (SVLA, the stolen vehicle locator).
type StolenVehicleTracking struct {
	Active bool       `json:"active"`
	Since  *time.Time `json:"since,omitempty"`
}

// HealthReport is what the app uses from Ram's vehicle health report.
type HealthReport struct {
	// CheckEngineLight is nil when the report doesn't mention it.
	CheckEngineLight *bool `json:"checkEngineLight,omitempty"`
	// ReportedAt is when the truck last sent what the report is made of.
	ReportedAt *time.Time `json:"reportedAt,omitempty"`
}

// The theft alarm's word for alerts that aren't paused (Dec 8).
const alertsNotPaused = "NOTSUPPRESSED"

// The health report says a lamp is lit with one of these; on Dec 8 an
// unlit check engine light read "0.0" or "null".
var lampOnWords = []string{"1", "1.0", "ON", "TRUE"}

type recallAnswer struct {
	FCACampaignID     flexibleText   `json:"fcaCampaignId"`
	AgencyCampaignID  flexibleText   `json:"agencyCampaignId"`
	CampaignType      flexibleText   `json:"campaignType"`
	CampaignDesc      flexibleText   `json:"campaignDesc"`
	ConditionAndRisk  flexibleText   `json:"conditionAndRisk"`
	RepairDescription flexibleText   `json:"repairDescription"`
	CampaignStartTime optionalNumber `json:"campaignStartTime"`
	CampaignStatus    flexibleText   `json:"campaignStatus"`
	DismissStatus     optionalBool   `json:"dismissStatus"`
}

// healthItem is one entry of the health report: a value, or a group of
// further items.
type healthItem struct {
	ItemKey string       `json:"itemKey"`
	Value   flexibleText `json:"value"`
	Items   []healthItem `json:"items"`
}

// Recalls reads the recall campaigns Ram lists for the truck, fixed ones
// included.
func (api *VehicleAPI) Recalls(ctx context.Context, access Access, vin string) ([]Recall, error) {
	var answer struct {
		RecallDetails []recallAnswer `json:"recallDetails"`
	}
	if err := api.readExtra(ctx, access, vin, "recall/", &answer); err != nil {
		return nil, fmt.Errorf("reading recalls: %w", err)
	}
	recalls := []Recall{}
	for _, recall := range answer.RecallDetails {
		recalls = append(recalls, recallFrom(recall))
	}
	return recalls, nil
}

// TheftAlarm reads whether the theft alarm's alerts are paused.
func (api *VehicleAPI) TheftAlarm(ctx context.Context, access Access, vin string) (TheftAlarm, error) {
	var answer struct {
		SuppressionStatus    flexibleText   `json:"suppressionStatus"`
		SuppressionDuration  flexibleText   `json:"suppressionDuration"`
		SuppressionTimestamp optionalNumber `json:"suppressionTimestamp"`
	}
	if err := api.readExtra(ctx, access, vin, "theft/status/", &answer); err != nil {
		return TheftAlarm{}, fmt.Errorf("reading the theft alarm: %w", err)
	}
	status := strings.TrimSpace(string(answer.SuppressionStatus))
	if !isKnownText(status) {
		return TheftAlarm{}, fmt.Errorf("reading the theft alarm: %w", ErrUnreadable)
	}
	if strings.EqualFold(status, alertsNotPaused) {
		return TheftAlarm{}, nil
	}
	return TheftAlarm{
		AlertsPaused: true,
		PausedFor:    strings.TrimSpace(string(answer.SuppressionDuration)),
		PausedSince:  timeIfSet(answer.SuppressionTimestamp),
	}, nil
}

// StolenVehicleTracking reads whether Ram is tracking the truck as stolen.
func (api *VehicleAPI) StolenVehicleTracking(ctx context.Context, access Access, vin string) (StolenVehicleTracking, error) {
	var answer struct {
		SVLAStatus          optionalBool   `json:"svlaStatus"`
		ActivationTimestamp optionalNumber `json:"activationTimestamp"`
	}
	if err := api.readExtra(ctx, access, vin, "svla/status/", &answer); err != nil {
		return StolenVehicleTracking{}, fmt.Errorf("reading stolen vehicle tracking: %w", err)
	}
	if !answer.SVLAStatus.present {
		return StolenVehicleTracking{}, fmt.Errorf("reading stolen vehicle tracking: %w", ErrUnreadable)
	}
	if !answer.SVLAStatus.value {
		return StolenVehicleTracking{}, nil
	}
	return StolenVehicleTracking{Active: true, Since: timeIfSet(answer.ActivationTimestamp)}, nil
}

// HealthReport reads Ram's vehicle health report: a tree of itemKey and
// value pairs, all text (Dec 8).
func (api *VehicleAPI) HealthReport(ctx context.Context, access Access, vin string) (HealthReport, error) {
	var answer struct {
		ReportCard struct {
			Items                []healthItem   `json:"items"`
			Timestamp            optionalNumber `json:"timestamp"`
			LatestVehicleUpdated optionalNumber `json:"latestVehicleUpdateTs"`
		} `json:"reportCard"`
	}
	if err := api.readExtra(ctx, access, vin, "vhr/", &answer); err != nil {
		return HealthReport{}, fmt.Errorf("reading the health report: %w", err)
	}
	card := answer.ReportCard
	values := flattenHealthItems(card.Items, map[string]string{})
	return HealthReport{
		CheckEngineLight: lampLit(values, "milLampStat"),
		ReportedAt:       firstTimeSet(card.LatestVehicleUpdated, card.Timestamp),
	}, nil
}

// readExtra reads one of the vehicle's v1 answers, telling a service the
// truck doesn't have (404) apart from trouble.
func (api *VehicleAPI) readExtra(ctx context.Context, access Access, vin, suffix string, answer any) error {
	err := api.get(ctx, access, vehiclePath("v1", access.UID, vin, suffix), nil, answer)
	if hasStatus(err, http.StatusNotFound) {
		return ErrNotOffered
	}
	return err
}

func recallFrom(answer recallAnswer) Recall {
	return Recall{
		ID:               knownText(answer.FCACampaignID),
		RecallNumber:     knownText(answer.AgencyCampaignID),
		Kind:             knownText(answer.CampaignType),
		Title:            knownText(answer.CampaignDesc),
		ConditionAndRisk: knownText(answer.ConditionAndRisk),
		Repair:           knownText(answer.RepairDescription),
		StartedOn:        timeIfSet(answer.CampaignStartTime),
		Status:           knownText(answer.CampaignStatus),
		Dismissed:        answer.DismissStatus.value,
	}
}

// flattenHealthItems collects every value in the tree by its itemKey. A
// key seen twice keeps its first value.
func flattenHealthItems(items []healthItem, values map[string]string) map[string]string {
	for _, item := range items {
		if _, seen := values[item.ItemKey]; !seen && len(item.Items) == 0 {
			values[item.ItemKey] = string(item.Value)
		}
		flattenHealthItems(item.Items, values)
	}
	return values
}

// lampLit is nil when the report doesn't have the lamp at all.
func lampLit(values map[string]string, key string) *bool {
	value, found := values[key]
	if !found {
		return nil
	}
	lit := slices.ContainsFunc(lampOnWords, func(word string) bool {
		return strings.EqualFold(strings.TrimSpace(value), word)
	})
	return &lit
}

func knownText(text flexibleText) string {
	if !isKnownText(string(text)) {
		return ""
	}
	return strings.TrimSpace(string(text))
}

func isKnownText(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "null", "na":
		return false
	}
	return true
}

// timeIfSet is nil for a missing time and for 0, which Ram sends when
// there's none (Dec 8).
func timeIfSet(milliseconds optionalNumber) *time.Time {
	if milliseconds.value <= 0 {
		return nil
	}
	return timeFromMillis(milliseconds)
}

func firstTimeSet(timestamps ...optionalNumber) *time.Time {
	for _, timestamp := range timestamps {
		if moment := timeIfSet(timestamp); moment != nil {
			return moment
		}
	}
	return nil
}
