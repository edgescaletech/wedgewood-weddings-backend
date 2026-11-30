package main

import (
	"github.com/DATA-DOG/go-sqlmock"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestIncludedEventNamesRetainSchedulePermission(t *testing.T) {
	for _, canRead := range []bool{true, false} {
		mux, mock, session := venueRouteHarness(t)
		session()
		mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "labor_goals.view").WillReturnRows(sqlmock.NewRows([]string{"external_id"}).AddRow("venue-a"))
		start := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
		end := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
		mock.ExpectQuery("SELECT id, year").WithArgs("2026-11-23").WillReturnRows(sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at"}).AddRow("p", 2026, 11, "2026-11", "November", start, end, 4, 28, start))
		mock.ExpectQuery("SELECT id, venue_id").WithArgs("venue-a", "2026-11").WillReturnRows(sqlmock.NewRows([]string{"id", "venue_id", "venue_number", "year", "period_key", "foh_target", "boh_target"}))
		mock.ExpectQuery("SELECT COALESCE").WithArgs("venue-a", "2026-11-23", "2026-11-29").WillReturnRows(sqlmock.NewRows([]string{"guests", "events", "missing"}).AddRow(60, 1, 0))
		mock.ExpectQuery("SELECT id,name,event_date,guest_count").WithArgs("venue-a", "2026-11-02", "2026-11-29").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "event_date", "guest_count"}).AddRow("e", "Protected wedding", start, 60))
		grants := sqlmock.NewRows([]string{"external_id"})
		if canRead {
			grants.AddRow("venue-a")
		}
		mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "schedules.view").WillReturnRows(grants)
		response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/summary?venueId=venue-a&week=2026-11-23", "")
		if response.Code != 200 || strings.Contains(response.Body.String(), "Protected wedding") != canRead {
			t.Fatalf("permission=%v status=%d body=%s", canRead, response.Code, response.Body)
		}
		if !canRead && !strings.Contains(response.Body.String(), `"includedEvents":null`) {
			t.Fatal("restricted event list not null")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}
