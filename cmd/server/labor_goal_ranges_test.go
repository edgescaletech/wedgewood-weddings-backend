package main

import (
	"github.com/DATA-DOG/go-sqlmock"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRegisteredLaborTargetRanges(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		status     int
		query      bool
		allowed    bool
	}{
		{"cross year", "?fromPeriod=2026-11&throughPeriod=2027-02", 200, true, true},
		{"explicit permitted venue", "?fromPeriod=2026-11&throughPeriod=2027-02&venueId=venue-a", 200, true, true},
		{"unauthorized venue", "?fromPeriod=2026-11&throughPeriod=2027-02&venueId=venue-b", 403, false, true},
		{"no venue grants", "?fromPeriod=2026-11&throughPeriod=2027-02", 200, false, false},
		{"missing end", "?fromPeriod=2026-11", 400, false, true},
		{"inverted", "?fromPeriod=2027-02&throughPeriod=2026-11", 400, false, true},
		{"invalid month", "?fromPeriod=2026-13&throughPeriod=2027-02", 400, false, true},
		{"noncanonical", "?fromPeriod=2026-1&throughPeriod=2027-02", 400, false, true},
		{"mixed contracts", "?year=2026&fromPeriod=2026-11&throughPeriod=2027-02", 400, false, true},
		{"unbounded", "?fromPeriod=2000-01&throughPeriod=2027-02", 400, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux, mock, session := venueRouteHarness(t)
			session()
			grants := sqlmock.NewRows([]string{"external_id"})
			if tc.allowed {
				grants.AddRow("venue-a")
			}
			mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "labor_goals.view").WillReturnRows(grants)
			if tc.status == 200 {
				calendar := sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at"})
				for i := 0; i < 4; i++ {
					start := time.Date(2026, time.Month(11+i), 1, 0, 0, 0, 0, time.UTC)
					calendar.AddRow("p", start.Year(), int(start.Month()), start.Format("2006-01"), start.Format("January"), start, start.AddDate(0, 1, -1), 4, 28, start)
				}
				mock.ExpectQuery("SELECT id, year.*FROM accounting_periods ORDER BY start_date, period_key LIMIT 1201").WillReturnRows(calendar)
			}
			if tc.query {
				rows := sqlmock.NewRows([]string{"id", "venue_id", "name", "region", "venue_number", "year", "period_key", "foh_target", "boh_target"}).
					AddRow("a", "venue-a", "Visible", "West", "1", 2026, "2026-11", 2.5, nil).
					AddRow("b", "venue-a", "Visible", "West", "1", 2027, "2027-02", 3.5, 4.0)
				q := mock.ExpectQuery(`SELECT t.id.*t.period_key >= \$1.*t.venue_id = ANY\(\$3\)`)
				if strings.Contains(tc.path, "venueId=venue-a") {
					q.WithArgs("2026-11", "2027-02", `{"venue-a"}`, "venue-a")
				} else {
					q.WithArgs("2026-11", "2027-02", `{"venue-a"}`)
				}
				q.WillReturnRows(rows)
			}
			response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/targets"+tc.path, "")
			if response.Code != tc.status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body)
			}
			if tc.query && (!strings.Contains(response.Body.String(), "2027-02") || !strings.Contains(response.Body.String(), "2026-11")) {
				t.Fatal("cross-year data missing")
			}
			if !tc.allowed && !strings.Contains(response.Body.String(), `"targets":[]`) {
				t.Fatal("empty permission scope was not empty")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPeriodsAllRemovedAndYearPreserved(t *testing.T) {
	for _, path := range []string{"?all=true", "?all=false", "?all=true&year=2026"} {
		mux, mock, session := venueRouteHarness(t)
		session()
		response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/periods"+path, "")
		if response.Code != 400 {
			t.Fatalf("removed all filter accepted: %d", response.Code)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
	mux, mock, session := venueRouteHarness(t)
	session()
	rows := sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at"})
	mock.ExpectQuery(`SELECT id, year.*WHERE year = \$1`).WithArgs(2026).WillReturnRows(rows)
	response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/periods?year=2026", "")
	if response.Code != 200 {
		t.Fatalf("legacy period year broken: %d %s", response.Code, response.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCombinedPresetReturnsCalendarAndPreservesRecoveryMetadata(t *testing.T) {
	for _, zone := range []string{"America/Los_Angeles", "America/Denver", "Invalid/Timezone"} {
		t.Run(zone, func(t *testing.T) {
			t.Setenv("ACCOUNTING_PERIOD_REPORTING_TIMEZONE", zone)
			mux, mock, session := venueRouteHarness(t)
			session()
			mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "labor_goals.view").WillReturnRows(sqlmock.NewRows([]string{"external_id"}).AddRow("venue-a"))
			if zone != "Invalid/Timezone" {
				now := time.Now().UTC()
				start := now.AddDate(0, -2, 0)
				rows := sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at"}).AddRow("p", start.Year(), int(start.Month()), start.Format("2006-01"), start.Format("January"), start, start.AddDate(0, 0, 27), 4, 28, start)
				mock.ExpectQuery("SELECT id, year.*FROM accounting_periods ORDER BY start_date, period_key LIMIT 1201").WillReturnRows(rows)
				mock.ExpectQuery("SELECT t.id").WithArgs(start.Format("2006-01"), start.Format("2006-01"), `{"venue-a"}`).WillReturnRows(sqlmock.NewRows([]string{"id", "venue_id", "name", "region", "venue_number", "year", "period_key", "foh_target", "boh_target"}))
			}
			response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/targets?preset=last1", "")
			status := 200
			if zone == "Invalid/Timezone" {
				status = 500
			}
			if response.Code != status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body)
			}
			if status == 200 && (!strings.Contains(response.Body.String(), `"availablePeriods"`) || !strings.Contains(response.Body.String(), zone) || !strings.Contains(response.Body.String(), `"refreshAfterSeconds"`)) {
				t.Fatalf("metadata missing: %s", response.Body)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPresetValidationAndEmptyCalendarRecovery(t *testing.T) {
	for _, query := range []string{"preset=unknown", "preset=last1&year=2026", "preset=last3&fromPeriod=2026-01&throughPeriod=2026-02"} {
		mux, mock, session := venueRouteHarness(t)
		session()
		mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "labor_goals.view").WillReturnRows(sqlmock.NewRows([]string{"external_id"}).AddRow("venue-a"))
		response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/targets?"+query, "")
		if response.Code != 400 {
			t.Fatalf("invalid mode accepted: %s %d %s", query, response.Code, response.Body)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ACCOUNTING_PERIOD_REPORTING_TIMEZONE", "America/Los_Angeles")
	mux, mock, session := venueRouteHarness(t)
	session()
	mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "labor_goals.view").WillReturnRows(sqlmock.NewRows([]string{"external_id"}).AddRow("venue-a"))
	mock.ExpectQuery("SELECT id, year.*FROM accounting_periods ORDER BY start_date, period_key LIMIT 1201").WillReturnRows(sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at"}))
	response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/targets?preset=last12", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"availablePeriods":[]`) || !strings.Contains(response.Body.String(), `"targets":[]`) || !strings.Contains(response.Body.String(), "Upload the accounting calendar") {
		t.Fatalf("recovery metadata missing: %d %s", response.Code, response.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestYearPlansRequireExplicitVenueAndYear(t *testing.T) {
	for _, query := range []string{"includePlans=true&year=2026", "includePlans=false&venueId=a&year=2026", "includePlans=true&venueId=a&preset=last1", "includePlans=true&venueId=a"} {
		response := httptest.NewRecorder()
		laborGoalsTargetsHandler(nil)(response, httptest.NewRequest("GET", "/api/labor-goals/targets?"+query, nil))
		if response.Code != 400 {
			t.Fatalf("invalid plan query accepted: %s %d", query, response.Code)
		}
	}
}
