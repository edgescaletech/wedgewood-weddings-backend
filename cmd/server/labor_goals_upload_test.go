package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestLaborGoalsUploadHandler_MethodValidation(t *testing.T) {
	handler := laborGoalsUploadHandler(nil)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/labor-goals/upload", nil)
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("laborGoalsUploadHandler non-POST: got status %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

func TestLaborGoalsUploadHandler_EmptyBody(t *testing.T) {
	handler := laborGoalsUploadHandler(nil)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/labor-goals/upload", bytes.NewBufferString(""))
	req.Header.Set("Content-Type", "text/csv")
	rec := httptest.NewRecorder()

	handler(rec, req)

	// An empty CSV fails validation before any database access.
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("expected 422 for empty csv body, got %d", rec.Code)
	}
}

func TestProcessLaborGoalsCSV_MissingHeaders(t *testing.T) {
	// Missing mandatory columns like FOH / BOH
	csvData := `Venue,Month
Clayton House,2026-01
`
	res, err := processLaborGoalsCSV(t.Context(), nil, strings.NewReader(csvData))
	if err == nil {
		t.Fatalf("expected error for missing FOH/BOH columns, got nil, result=%+v", res)
	}
	if !strings.Contains(strings.Join(err.(*csvValidationError).messages, " "), "CSV must have columns") {
		t.Errorf("expected 'CSV must have columns' error message, got: %v", err)
	}
}

func TestProcessLaborGoalsCSVRejectsInvalidFileWithoutWrites(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT id, name").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "venue_number", "region", "timezone"}).AddRow("venue-1", "Boulder Ridge", "101", "West", "America/Denver"))
	data := "Venue,Month,FOH,BOH\nBoulder Ridge,2027-01,2.5,3.5\nBoulder Ridge,2027-02,NaN,4\n"
	result, err := processLaborGoalsCSV(t.Context(), db, strings.NewReader(data))
	if err == nil || result.Imported != 0 || len(result.Errors) == 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAccountingInvalidRowsRejectWholeFile(t *testing.T) {
	for _, row := range []string{
		"2028,1,2028-01,January,2028-02-01,2028-01-01,4,28",
		"2028,1,2028-01,January,2028-01-01,2028-01-28,abc,28",
		"2028,1,2028-01,January,2028-01-01,2028-01-28,4,999",
	} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		result, err := processAccountingPeriodsCSV(t.Context(), db, strings.NewReader("Year,Period Number,Period Key,Month Name,Start Date,End Date,Weeks Count,Days Count\n"+row))
		if err == nil || result.Imported != 0 {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		if err = mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}

func TestProcessLaborGoalsCSVRejectsAbsentTargetCellsWithoutWrites(t *testing.T) {
	for _, row := range []string{"Boulder Ridge,2027-01", "Boulder Ridge,2027-01,", "Boulder Ridge,2027-01,2.5"} {
		t.Run(row, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			result, err := processLaborGoalsCSV(t.Context(), db, strings.NewReader("Venue,Month,FOH,BOH\n"+row+"\n"))
			if err == nil || result.Imported != 0 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "target cells") {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLaborGoalsTargetsRequiresExplicitYear(t *testing.T) {
	for _, year := range []string{"", "abc", "0", "-1", "2027.5", "10000"} {
		t.Run("invalid_"+year, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/labor-goals/targets?year="+year, nil)
			laborGoalsTargetsHandler(nil)(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
		})
	}
	for _, year := range []int{2026, 2027, 2028} {
		t.Run(strconv.Itoa(year), func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectQuery("SELECT t.id").WithArgs(year).WillReturnRows(sqlmock.NewRows([]string{"id", "venue_id", "name", "region", "venue_number", "year", "period_key", "foh_target", "boh_target"}))
			w := httptest.NewRecorder()
			laborGoalsTargetsHandler(db)(w, httptest.NewRequest(http.MethodGet, "/api/labor-goals/targets?year="+strconv.Itoa(year), nil))
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"year":`+strconv.Itoa(year)) {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
