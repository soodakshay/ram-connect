package uconnect

import (
	"slices"
	"strings"
	"time"
)

// Vehicle is one vehicle on the account.
type Vehicle struct {
	VIN      string
	Nickname string
	Make     string
	Model    string
	Year     int
	SDP      string
	ImageURL string
}

// DisplayName is the nickname if there is one, else make and model.
func (v Vehicle) DisplayName() string {
	if v.Nickname != "" {
		return v.Nickname
	}
	return strings.TrimSpace(v.Make + " " + v.Model)
}

// pinPlatform is the service delivery platform in the PIN check's path.
// The list says "IGNITE"; earlier py-uconnect versions always sent "ignite"
// and that's known to work, so it's lowercased, with "ignite" as the
// fallback.
func (v Vehicle) pinPlatform() string {
	if v.SDP == "" {
		return "ignite"
	}
	return strings.ToLower(v.SDP)
}

// Measurement is a value in the unit the API reported it in.
type Measurement struct {
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

type Door struct {
	Name   string `json:"name"`
	Locked bool   `json:"locked"`
}

type Tire struct {
	Position string       `json:"position"`
	Pressure *Measurement `json:"pressure,omitempty"`
	Warning  bool         `json:"warning"`
	// Status is the sensor's own word, like "NORMAL".
	Status string `json:"status,omitempty"`
}

type Fuel struct {
	Percent *float64     `json:"percent,omitempty"`
	Low     bool         `json:"low"`
	Range   *Measurement `json:"range,omitempty"`
	Amount  *Measurement `json:"amount,omitempty"`
	// ReportedAt is when the truck measured the tank: its last full report,
	// which can be hours older than the doors.
	ReportedAt *time.Time `json:"reportedAt,omitempty"`
}

// Health is what the truck says about itself beyond doors, fuel and tires.
// It's as old as the truck's last full report (ReportedAt), which can be
// hours older than the doors: the truck doesn't send one after a command.
//
// Ram sends no units for the temperatures and oil pressure. They read as
// Celsius and kPa: oil 82 and coolant 88 with the engine warm, and oil
// pressure 144 with it running (Dec 8).
type Health struct {
	// BatteryCharge is the 12-volt battery's state of charge in percent,
	// from the battery sensor.
	BatteryCharge           *float64      `json:"batteryCharge,omitempty"`
	BatteryVolts            *float64      `json:"batteryVolts,omitempty"`
	OilLevel                *float64      `json:"oilLevel,omitempty"`
	OilPressure             *Measurement  `json:"oilPressure,omitempty"`
	OilTemperature          *Measurement  `json:"oilTemperature,omitempty"`
	CoolantTemperature      *Measurement  `json:"coolantTemperature,omitempty"`
	TransmissionTemperature *Measurement  `json:"transmissionTemperature,omitempty"`
	ServiceInDays           *float64      `json:"serviceInDays,omitempty"`
	ServiceIn               *Measurement  `json:"serviceIn,omitempty"`
	Checks                  []SystemCheck `json:"checks,omitempty"`
	ReportedAt              *time.Time    `json:"reportedAt,omitempty"`
}

// SystemCheck is one of the truck's warning lights as Ram reports it:
// "abs", "brakeFluid", "powerSteering" or "transmission".
type SystemCheck struct {
	Name    string `json:"name"`
	Warning bool   `json:"warning"`
}

type Location struct {
	Latitude    float64    `json:"latitude"`
	Longitude   float64    `json:"longitude"`
	Approximate bool       `json:"approximate"`
	UpdatedAt   *time.Time `json:"updatedAt,omitempty"`
}

// Status is what the truck last reported. Anything it didn't report is
// left out.
type Status struct {
	Doors []Door `json:"doors"`
	// DoorsReportedAt is when the truck said how its doors were. Commands
	// don't bring a new report, so a lock sent since can be newer.
	DoorsReportedAt *time.Time `json:"doorsReportedAt,omitempty"`
	EngineOn        *bool      `json:"engineOn,omitempty"`
	// EngineReportedAt is when the truck said whether its engine was on.
	// A remote start stops on its own without a new report, so an old
	// "on" says little about now.
	EngineReportedAt *time.Time   `json:"engineReportedAt,omitempty"`
	Fuel             Fuel         `json:"fuel"`
	Tires            []Tire       `json:"tires"`
	TrailerTires     []Tire       `json:"trailerTires,omitempty"`
	Odometer         *Measurement `json:"odometer,omitempty"`
	Location         *Location    `json:"location,omitempty"`
	Health           *Health      `json:"health,omitempty"`
	UpdatedAt        *time.Time   `json:"updatedAt,omitempty"`
}

type vehicleListAnswer struct {
	Vehicles []struct {
		VIN              string         `json:"vin"`
		Nickname         string         `json:"nickname"`
		Make             string         `json:"make"`
		ModelDescription string         `json:"modelDescription"`
		Model            string         `json:"model"`
		Year             optionalNumber `json:"year"`
		SDP              string         `json:"sdp"`
		ImageURL         string         `json:"vehicleImageURL"`
	} `json:"vehicles"`
}

func (a vehicleListAnswer) vehicles() []Vehicle {
	vehicles := []Vehicle{}
	for _, item := range a.Vehicles {
		if item.VIN == "" {
			continue
		}
		model := item.ModelDescription
		if model == "" {
			model = item.Model
		}
		vehicles = append(vehicles, Vehicle{
			VIN:      item.VIN,
			Nickname: item.Nickname,
			Make:     item.Make,
			Model:    model,
			Year:     int(item.Year.value),
			SDP:      item.SDP,
			ImageURL: item.ImageURL,
		})
	}
	return vehicles
}

type measurementAnswer struct {
	Value optionalNumber `json:"value"`
	Unit  string         `json:"unit"`
}

func (m measurementAnswer) measurement() *Measurement {
	if !m.Value.present {
		return nil
	}
	return &Measurement{Value: m.Value.value, Unit: m.Unit}
}

type vehicleInfoAnswer struct {
	VehicleInfo struct {
		Odometer struct {
			Odometer measurementAnswer `json:"odometer"`
		} `json:"odometer"`
		Fuel struct {
			AmountLevel     optionalNumber    `json:"fuelAmountLevel"`
			IsLow           optionalBool      `json:"isFuelLevelLow"`
			DistanceToEmpty measurementAnswer `json:"distanceToEmpty"`
			Amount          measurementAnswer `json:"fuelAmount"`
		} `json:"fuel"`
		TyrePressure []struct {
			Type     string            `json:"type"`
			Pressure measurementAnswer `json:"pressure"`
			Warning  optionalBool      `json:"warning"`
			Status   string            `json:"status"`
		} `json:"tyrePressure"`
		healthAnswer
	} `json:"vehicleInfo"`
	Timestamp optionalNumber `json:"timestamp"`
}

// healthAnswer holds the parts of vehicleInfo that become Health. The ibs3
// fields are the battery sensor (IBS); batteryInfo has a second voltage.
type healthAnswer struct {
	BatterySensorCharge  optionalNumber `json:"ibs3_soc"`
	BatterySensorVoltage optionalNumber `json:"ibs3_vbatt"`
	BatteryInfo          struct {
		StateOfCharge optionalNumber    `json:"batteryStateOfCharge"`
		Voltage       measurementAnswer `json:"batteryVoltage"`
	} `json:"batteryInfo"`
	OilLevel struct {
		OilLevel optionalNumber `json:"oilLevel"`
	} `json:"oilLevel"`
	OilPressure             optionalNumber `json:"oilPressure"`
	OilTemperature          optionalNumber `json:"engineoiltemperature"`
	CoolantTemperature      optionalNumber `json:"enginewatertemp"`
	TransmissionTemperature optionalNumber `json:"transmissiontemperature"`
	DaysToService           optionalNumber `json:"daysToService"`
	DistanceToService       struct {
		DistanceToService measurementAnswer `json:"distanceToService"`
	} `json:"distanceToService"`
	ABSFailure          optionalNumber `json:"absfailsts"`
	BrakeFluidLevel     optionalNumber `json:"brakefluidlevelsts"`
	PowerSteering       optionalNumber `json:"eps_stat"`
	TransmissionFailure optionalNumber `json:"transmissionfailsts"`
}

type remoteStatusAnswer struct {
	Doors map[string]struct {
		Status string `json:"status"`
	} `json:"doors"`
	Engine struct {
		Status string `json:"status"`
	} `json:"engine"`
	Timestamp optionalNumber `json:"timestamp"`
}

type locationAnswer struct {
	Latitude         optionalNumber `json:"latitude"`
	Longitude        optionalNumber `json:"longitude"`
	IsLocationApprox optionalBool   `json:"isLocationApprox"`
	TimeStamp        optionalNumber `json:"timeStamp"`
}

// The order the app shows doors and tires in.
var (
	doorNames     = []string{"driver", "passenger", "leftRear", "rightRear"}
	tirePositions = []struct{ apiType, position string }{
		{"FL", "frontLeft"}, {"FR", "frontRight"}, {"RL", "rearLeft"}, {"RR", "rearRight"},
	}
)

func buildStatus(info vehicleInfoAnswer, remote remoteStatusAnswer, location locationAnswer) Status {
	fuel := info.VehicleInfo.Fuel
	return Status{
		Doors:            doorsFrom(remote),
		DoorsReportedAt:  doorsReportedAt(remote),
		EngineOn:         statusIs(remote.Engine.Status, "ON"),
		EngineReportedAt: engineReportedAt(remote),
		Fuel: Fuel{
			Percent:    fuel.AmountLevel.pointer(),
			Low:        fuel.IsLow.value,
			Range:      fuel.DistanceToEmpty.measurement(),
			Amount:     fuel.Amount.measurement(),
			ReportedAt: timeFromMillis(info.Timestamp),
		},
		Tires:        tiresFrom(info),
		TrailerTires: trailerTiresFrom(info),
		Odometer:     info.VehicleInfo.Odometer.Odometer.measurement(),
		Location:     locationFrom(location),
		Health:       healthFrom(info.VehicleInfo.healthAnswer, info.Timestamp),
		UpdatedAt:    latestTime(info.Timestamp, remote.Timestamp),
	}
}

func doorsFrom(remote remoteStatusAnswer) []Door {
	doors := []Door{}
	for _, name := range doorNames {
		locked := statusIs(remote.Doors[name].Status, "LOCKED")
		if locked != nil {
			doors = append(doors, Door{Name: name, Locked: *locked})
		}
	}
	return doors
}

// doorsReportedAt is the remote status's own time, which is when the truck
// reported (hours before Ram is asked, on Dec 8). It's only given when the
// report said how the doors were.
func doorsReportedAt(remote remoteStatusAnswer) *time.Time {
	if len(doorsFrom(remote)) == 0 {
		return nil
	}
	return timeFromMillis(remote.Timestamp)
}

// engineReportedAt is the remote status's own time, given only when the
// report said whether the engine was on.
func engineReportedAt(remote remoteStatusAnswer) *time.Time {
	if statusIs(remote.Engine.Status, "ON") == nil {
		return nil
	}
	return timeFromMillis(remote.Timestamp)
}

func tiresFrom(info vehicleInfoAnswer) []Tire {
	reported := map[string]Tire{}
	for _, tyre := range info.VehicleInfo.TyrePressure {
		reported[tyre.Type] = Tire{Pressure: tyre.Pressure.measurement(), Warning: tyre.Warning.value, Status: tyre.Status}
	}

	tires := []Tire{}
	for _, wheel := range tirePositions {
		if tire, found := reported[wheel.apiType]; found {
			tire.Position = wheel.position
			tires = append(tires, tire)
		}
	}
	return tires
}

// healthFrom is nil when the truck reported none of it.
func healthFrom(answer healthAnswer, reportedAt optionalNumber) *Health {
	health := Health{
		BatteryCharge:           firstReported(answer.BatterySensorCharge, answer.BatteryInfo.StateOfCharge),
		BatteryVolts:            firstReported(answer.BatterySensorVoltage, answer.BatteryInfo.Voltage.Value),
		OilLevel:                answer.OilLevel.OilLevel.pointer(),
		OilPressure:             measurementIn(answer.OilPressure, "kPa"),
		OilTemperature:          measurementIn(answer.OilTemperature, "°C"),
		CoolantTemperature:      measurementIn(answer.CoolantTemperature, "°C"),
		TransmissionTemperature: measurementIn(answer.TransmissionTemperature, "°C"),
		ServiceInDays:           answer.DaysToService.pointer(),
		ServiceIn:               answer.DistanceToService.DistanceToService.measurement(),
		Checks:                  systemChecks(answer),
	}
	if !health.reportsSomething() {
		return nil
	}
	health.ReportedAt = timeFromMillis(reportedAt)
	return &health
}

func (h Health) reportsSomething() bool {
	numbers := []*float64{h.BatteryCharge, h.BatteryVolts, h.OilLevel, h.ServiceInDays}
	measurements := []*Measurement{h.OilPressure, h.OilTemperature, h.CoolantTemperature, h.TransmissionTemperature, h.ServiceIn}
	return len(h.Checks) > 0 || slices.ContainsFunc(numbers, isSet) || slices.ContainsFunc(measurements, isSet)
}

func isSet[T any](value *T) bool {
	return value != nil
}

// systemChecks lists the warning lights Ram reported; 0 means it's off.
func systemChecks(answer healthAnswer) []SystemCheck {
	lights := []struct {
		name  string
		state optionalNumber
	}{
		{"abs", answer.ABSFailure},
		{"brakeFluid", answer.BrakeFluidLevel},
		{"powerSteering", answer.PowerSteering},
		{"transmission", answer.TransmissionFailure},
	}
	var checks []SystemCheck
	for _, light := range lights {
		if light.state.present {
			checks = append(checks, SystemCheck{Name: light.name, Warning: light.state.value != 0})
		}
	}
	return checks
}

func firstReported(numbers ...optionalNumber) *float64 {
	for _, number := range numbers {
		if number.present {
			return number.pointer()
		}
	}
	return nil
}

func measurementIn(number optionalNumber, unit string) *Measurement {
	if !number.present {
		return nil
	}
	return &Measurement{Value: number.value, Unit: unit}
}

func locationFrom(location locationAnswer) *Location {
	if !location.Latitude.present || !location.Longitude.present {
		return nil
	}
	return &Location{
		Latitude:    location.Latitude.value,
		Longitude:   location.Longitude.value,
		Approximate: location.IsLocationApprox.value,
		UpdatedAt:   timeFromMillis(location.TimeStamp),
	}
}

// latestTime returns the most recent of the millisecond timestamps given.
func latestTime(timestamps ...optionalNumber) *time.Time {
	var latest *time.Time
	for _, timestamp := range timestamps {
		moment := timeFromMillis(timestamp)
		if moment != nil && (latest == nil || moment.After(*latest)) {
			latest = moment
		}
	}
	return latest
}

func timeFromMillis(milliseconds optionalNumber) *time.Time {
	if !milliseconds.present {
		return nil
	}
	moment := time.UnixMilli(int64(milliseconds.value)).UTC()
	return &moment
}
