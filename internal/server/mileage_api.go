package server

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
)

// A tag is a word and a short note; anything much bigger isn't one.
const maxTagBodyBytes = 1 << 10

// longestMileageRange is the most days one export covers: a tax year,
// with room for a leap day.
const longestMileageRange = 366

// dayLayout is how the app sends the export's first and last days.
const dayLayout = "2006-01-02"

// tripTags answers the owner's tags on the truck's trips, by trip number.
func (a truckAPI) tripTags(writer http.ResponseWriter, request *http.Request) {
	tags, err := a.ramTruck.TripTags(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]map[int]store.TripTag{"tags": tags})
}

// saveTripTag sets a trip's purpose and note; an empty one clears them.
func (a truckAPI) saveTripTag(writer http.ResponseWriter, request *http.Request) {
	// Requiring JSON stops other sites from tagging trips.
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return
	}
	tripNumber, valid := tripNumberFrom(request.PathValue("number"))
	if !valid || tripNumber == 0 {
		writeError(writer, http.StatusBadRequest, "bad_trip_number")
		return
	}
	var asked store.TripTag
	body := http.MaxBytesReader(writer, request.Body, maxTagBodyBytes)
	if err := json.NewDecoder(body).Decode(&asked); err != nil {
		writeError(writer, http.StatusBadRequest, "bad_tag")
		return
	}

	tag, err := a.ramTruck.SetTripTag(request.Context(), tripNumber, asked)
	switch {
	case errors.Is(err, truck.ErrBadTag):
		writeError(writer, http.StatusBadRequest, "bad_tag")
	case errors.Is(err, truck.ErrTagsNotKept):
		writeError(writer, http.StatusServiceUnavailable, "storage_unavailable")
	case err != nil:
		writeRamError(writer, a.logger, err)
	default:
		writeJSON(writer, http.StatusOK, tag)
	}
}

// mileageRange is the days an export covers, in the app's time zone, and
// whether it lists only work trips.
type mileageRange struct {
	zone     *time.Location
	firstDay time.Time
	lastDay  time.Time
	onlyWork bool
}

// mileageCSV sends the trips between two days as a logbook spreadsheet.
// It holds where the truck went, so it's made only when asked, from saved
// trips, never kept by the browser, and never logged.
func (a truckAPI) mileageCSV(writer http.ResponseWriter, request *http.Request) {
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	asked, valid := mileageRangeFrom(request, zone)
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_range")
		return
	}

	log, err := a.ramTruck.MileageLog(request.Context(), asked.firstDay, asked.lastDay.AddDate(0, 0, 1), asked.onlyWork)
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writer.Header().Set("Content-Type", "text/csv; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("Content-Disposition", `attachment; filename="`+mileageFileName(asked)+`"`)
	writeMileageCSV(writer, log, zone)
}

// mileageLog answers the logbook as JSON, with the work-use summary and a
// suggested purpose for trips that match places the owner has tagged before.
// It holds where the truck went, so it's never kept by the browser.
func (a truckAPI) mileageLog(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	asked, valid := mileageRangeFrom(request, zone)
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_range")
		return
	}

	log, err := a.ramTruck.MileageLog(request.Context(), asked.firstDay, asked.lastDay.AddDate(0, 0, 1), asked.onlyWork)
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, log)
}

// MileageLogHandler builds the JSON logbook endpoint's handler, so it can be
// tested on its own.
func MileageLogHandler(ramTruck Truck, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(truckAPI{ramTruck: ramTruck, logger: logger}.mileageLog)
}

// mileageRangeFrom reads from, to and only. Both days are needed, the last
// no earlier than the first and at most a year on; only is "work" or "all".
func mileageRangeFrom(request *http.Request, zone *time.Location) (mileageRange, bool) {
	query := request.URL.Query()
	firstDay, firstErr := time.ParseInLocation(dayLayout, query.Get("from"), zone)
	lastDay, lastErr := time.ParseInLocation(dayLayout, query.Get("to"), zone)
	only := query.Get("only")
	valid := firstErr == nil && lastErr == nil &&
		!lastDay.Before(firstDay) && !lastDay.After(firstDay.AddDate(0, 0, longestMileageRange-1)) &&
		(only == "" || only == "all" || only == "work")
	return mileageRange{zone: zone, firstDay: firstDay, lastDay: lastDay, onlyWork: only == "work"}, valid
}

// mileageFileName names the month for a whole month, else both days. It
// holds no VIN or plate. A range is at most 366 days, so first and last
// days in the same month are in the same year.
func mileageFileName(asked mileageRange) string {
	wholeMonth := asked.firstDay.Day() == 1 && asked.lastDay.AddDate(0, 0, 1).Day() == 1 &&
		asked.firstDay.Month() == asked.lastDay.Month()
	if wholeMonth {
		return "mileage-" + asked.firstDay.Format("2006-01") + ".csv"
	}
	return "mileage-" + asked.firstDay.Format(dayLayout) + "-to-" + asked.lastDay.Format(dayLayout) + ".csv"
}

// writeMileageCSV writes one line per trip, then the totals. It starts
// with a byte-order mark so spreadsheets read accents in places right.
func writeMileageCSV(writer http.ResponseWriter, log truck.MileageLog, zone *time.Location) {
	_, _ = writer.Write([]byte("\xef\xbb\xbf"))
	sheet := csv.NewWriter(writer)
	sheet.UseCRLF = true
	unit := log.DistanceUnit
	_ = sheet.Write([]string{"Date", "Set off", "Arrived", "From", "To", "Purpose", "Marked by", "Note", "Distance (" + unit + ")"})
	for _, entry := range log.Entries {
		_ = sheet.Write(mileageRow(entry, zone))
	}
	_ = sheet.Write([]string{})
	_ = sheet.Write(totalRow("Work total", log.WorkDistance))
	_ = sheet.Write(totalRow("Personal total", log.Personal))
	_ = sheet.Write(totalRow("Not marked total", log.Untagged))
	_ = sheet.Write(totalRow("All driving", log.WorkDistance+log.Personal+log.Untagged))
	sheet.Flush()
}

func mileageRow(entry truck.MileageEntry, zone *time.Location) []string {
	startedAt := entry.StartedAt.In(zone)
	return []string{
		startedAt.Format(dayLayout),
		startedAt.Format("15:04"),
		entry.EndedAt.In(zone).Format("15:04"),
		safeCell(entry.From),
		safeCell(entry.To),
		purposeWords[entry.Purpose],
		markedByWords[entry.TaggedBy],
		safeCell(entry.Note),
		distanceCell(entry.Distance),
	}
}

var purposeWords = map[string]string{truck.PurposeWork: "Work", truck.PurposePersonal: "Personal"}

var markedByWords = map[string]string{truck.TaggedByYou: "You", truck.TaggedByRam: "Ram's trip report"}

func totalRow(label string, distance float64) []string {
	return []string{label, "", "", "", "", "", "", "", distanceCell(&distance)}
}

func distanceCell(distance *float64) string {
	if distance == nil {
		return ""
	}
	return strconv.FormatFloat(*distance, 'f', 1, 64)
}

// safeCell keeps a spreadsheet from running a cell as a formula: text
// starting with =, +, -, @, a tab or a carriage return gets an apostrophe
// in front. Places and notes come from Ram and from typing, so any could.
func safeCell(text string) string {
	if text != "" && strings.ContainsRune("=+-@\t\r", rune(text[0])) {
		return "'" + text
	}
	return text
}
