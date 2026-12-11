package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"ram-connect/internal/warmup/schedule"
)

// A plan is a handful of short fields.
const maxWarmupBodyBytes = 1 << 10

// planProblems are the codes for a plan that doesn't check out, one per
// field, so the app can say which.
var planProblems = []struct {
	problem error
	code    string
}{
	{schedule.ErrBadTime, "bad_warmup_time"},
	{schedule.ErrBadDays, "bad_warmup_days"},
	{schedule.ErrBadZone, "bad_warmup_zone"},
	{schedule.ErrBadThreshold, "bad_warmup_temperature"},
}

// warmup answers the morning warm-up plan, whether the server may send,
// when it next runs and how it last went.
func (a truckAPI) warmup(writer http.ResponseWriter, request *http.Request) {
	view, err := a.ramTruck.Warmup(request.Context())
	if err != nil {
		writeStorageError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, view)
}

func (a truckAPI) saveWarmup(writer http.ResponseWriter, request *http.Request) {
	// Requiring JSON stops other sites from setting the plan.
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return
	}

	var plan schedule.Plan
	body := http.MaxBytesReader(writer, request.Body, maxWarmupBodyBytes)
	if err := json.NewDecoder(body).Decode(&plan); err != nil {
		writeError(writer, http.StatusBadRequest, "bad_warmup_plan")
		return
	}

	view, err := a.ramTruck.SaveWarmup(request.Context(), plan)
	if code, bad := planProblem(err); bad {
		writeError(writer, http.StatusBadRequest, code)
		return
	}
	if err != nil {
		writeStorageError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, view)
}

func planProblem(err error) (string, bool) {
	for _, known := range planProblems {
		if errors.Is(err, known.problem) {
			return known.code, true
		}
	}
	return "", false
}
