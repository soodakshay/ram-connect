package uconnect

import (
	"encoding/json"
	"time"
)

// TripDriving is how a drive went, as the trip report scores it: time
// spent idling, the hard brakes, launches and corners it counted, and how
// much of the drive was after dark. Each figure is nil when the report
// doesn't have it, so a missing count isn't read as a clean zero. Trips
// saved before Dec 8's insights have no TripDriving at all.
type TripDriving struct {
	IdleSeconds      *float64     `json:"idleSeconds,omitempty"`
	HardBraking      *int         `json:"hardBraking,omitempty"`
	HardAcceleration *int         `json:"hardAcceleration,omitempty"`
	HardCornering    *int         `json:"hardCornering,omitempty"`
	DayPercent       *float64     `json:"dayPercent,omitempty"`
	NightPercent     *float64     `json:"nightPercent,omitempty"`
	Styles           []DriveStyle `json:"styles,omitempty"`
}

// DriveStyle is how long the report says the drive was in one style, like
// "Normal".
type DriveStyle struct {
	Style   string  `json:"style"`
	Seconds float64 `json:"seconds"`
}

// drivingData is the trip report's scoring fields. Times are in ms and the
// day and night shares in percent; -1 means not known.
type drivingData struct {
	IdleTime            optionalNumber  `json:"idleTime"`
	NumHardBraking      optionalNumber  `json:"numHardBraking"`
	NumHardAcceleration optionalNumber  `json:"numHardAcceleration"`
	NumHardCornering    optionalNumber  `json:"numHardCornering"`
	DayDrive            optionalNumber  `json:"dayDrive"`
	NightDrive          optionalNumber  `json:"nightDrive"`
	DriveStyles         driveStylesData `json:"driveStyles"`
}

// driveStylesData is the list of styles; anything that isn't a list of
// them reads as none, so one odd field can't lose the whole trip.
type driveStylesData []driveStyleData

func (s *driveStylesData) UnmarshalJSON(data []byte) error {
	var styles []driveStyleData
	_ = json.Unmarshal(data, &styles)
	*s = styles
	return nil
}

type driveStyleData struct {
	Style    flexibleText   `json:"style"`
	Duration optionalNumber `json:"duration"`
}

// tripDriving is nil when the report scored nothing at all.
func tripDriving(data drivingData) *TripDriving {
	driving := TripDriving{
		IdleSeconds:      secondsFromMillis(data.IdleTime),
		HardBraking:      tripCount(data.NumHardBraking),
		HardAcceleration: tripCount(data.NumHardAcceleration),
		HardCornering:    tripCount(data.NumHardCornering),
		DayPercent:       tripPercent(data.DayDrive),
		NightPercent:     tripPercent(data.NightDrive),
		Styles:           driveStyles(data.DriveStyles),
	}
	if driving.isEmpty() {
		return nil
	}
	return &driving
}

func (d TripDriving) isEmpty() bool {
	return d.IdleSeconds == nil && d.HardBraking == nil && d.HardAcceleration == nil &&
		d.HardCornering == nil && d.DayPercent == nil && d.NightPercent == nil && len(d.Styles) == 0
}

func secondsFromMillis(milliseconds optionalNumber) *float64 {
	if !milliseconds.present || milliseconds.value < 0 {
		return nil
	}
	seconds := (time.Duration(milliseconds.value) * time.Millisecond).Seconds()
	return &seconds
}

// tripCount is a count the report gave as a whole, non-negative number.
func tripCount(number optionalNumber) *int {
	if !number.present || number.value < 0 || number.value != float64(int(number.value)) {
		return nil
	}
	count := int(number.value)
	return &count
}

func tripPercent(number optionalNumber) *float64 {
	if !number.present || number.value < 0 || number.value > 100 {
		return nil
	}
	return number.pointer()
}

// driveStyles keeps the styles that are named and have a time.
func driveStyles(styles driveStylesData) []DriveStyle {
	kept := []DriveStyle{}
	for _, style := range styles {
		seconds := secondsFromMillis(style.Duration)
		if style.Style == "" || seconds == nil {
			continue
		}
		kept = append(kept, DriveStyle{Style: string(style.Style), Seconds: *seconds})
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}
