package server

import (
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"ram-connect/internal/receipt"
)

// The phone shrinks a photo to 1600 pixels before sending it, a few hundred
// kilobytes; this leaves room for a phone that couldn't.
const maxPhotoBytes = 8 << 20

// receiptIDPattern is a scan's ID: a database counter, digits only.
var receiptIDPattern = regexp.MustCompile(`^[0-9]{1,15}$`)

// scanReceipt queues a receipt's photo to be read, for the spotted fill-up
// in ?fillUp= when there is one. Reading takes a while, so it answers 202
// and the app checks back. The body must be a JPEG: a site can't send one
// to another without the browser asking first, which keeps other sites out.
func (a truckAPI) scanReceipt(writer http.ResponseWriter, request *http.Request) {
	if !isJPEG(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "photo_required")
		return
	}
	fillUpID, valid := askedFillUp(request.URL.Query().Get("fillUp"))
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_fill_up")
		return
	}
	photo, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, maxPhotoBytes))
	if err != nil {
		writePhotoTrouble(writer, err)
		return
	}
	view, err := a.ramTruck.ScanReceipt(request.Context(), photo, fillUpID)
	if err != nil {
		writeReceiptError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusAccepted, view)
}

// receipts lists the truck's scans, matched with fill-ups in the app's
// time zone, which receipts print their times in.
func (a truckAPI) receipts(writer http.ResponseWriter, request *http.Request) {
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	list, err := a.ramTruck.Receipts(request.Context(), time.Now().In(zone))
	if err != nil {
		writeReceiptError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, list)
}

// forgetReceipt deletes a scan the owner used or threw away.
func (a truckAPI) forgetReceipt(writer http.ResponseWriter, request *http.Request) {
	text := request.PathValue("id")
	if !receiptIDPattern.MatchString(text) {
		writeError(writer, http.StatusBadRequest, "bad_receipt")
		return
	}
	// The pattern lets only numbers that fit through.
	id, _ := strconv.ParseInt(text, 10, 64)
	if err := a.ramTruck.ForgetReceipt(request.Context(), id); err != nil {
		writeReceiptError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

func isJPEG(request *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	return err == nil && mediaType == "image/jpeg"
}

// askedFillUp is the fill-up a photo was taken for, nil when it wasn't
// taken for one.
func askedFillUp(text string) (*int64, bool) {
	if text == "" {
		return nil, true
	}
	id, valid := fillUpIDFrom(text)
	if !valid {
		return nil, false
	}
	return &id, true
}

func writePhotoTrouble(writer http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeError(writer, http.StatusRequestEntityTooLarge, "photo_too_big")
		return
	}
	writeError(writer, http.StatusBadRequest, "bad_photo")
}

func writeReceiptError(writer http.ResponseWriter, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, receipt.ErrUnavailable):
		writeError(writer, http.StatusServiceUnavailable, "receipts_unavailable")
	case errors.Is(err, receipt.ErrBadPhoto):
		writeError(writer, http.StatusBadRequest, "bad_photo")
	case errors.Is(err, receipt.ErrNoScan):
		writeError(writer, http.StatusNotFound, "no_receipt")
	default:
		writeRamError(writer, logger, err)
	}
}
