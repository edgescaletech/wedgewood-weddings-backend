package main

import (
	"github.com/DATA-DOG/go-sqlmock"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRegisteredAnnualPlansRemainVenueScoped(t *testing.T) {
	mux, mock, session := venueRouteHarness(t)
	session()
	mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "labor_goals.view").WillReturnRows(sqlmock.NewRows([]string{"external_id"}).AddRow("venue-a"))
	mock.ExpectQuery("SELECT t.id").WithArgs(2026, "venue-a").WillReturnRows(sqlmock.NewRows([]string{"id", "venue_id", "name", "region", "venue_number", "year", "period_key", "foh_target", "boh_target"}).AddRow("t", "venue-a", "Venue A", "West", "1", 2026, "2026-01", 2.5, nil))
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery("SELECT p.id").WithArgs("venue-a", 2026).WillReturnRows(sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at", "guests", "events", "missing"}).AddRow("p", 2026, 1, "2026-01", "January", date, date.AddDate(0, 0, 31), 4.6, 32, date, 250, 2, 0))
	mock.ExpectQuery("SELECT id,name,COALESCE").WithArgs("venue-a").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "timezone"}).AddRow("venue-a", "Venue A", "America/Los_Angeles"))
	mock.ExpectQuery("SELECT DISTINCT year").WillReturnRows(sqlmock.NewRows([]string{"year"}).AddRow(2026).AddRow(2027))
	response := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/targets?year=2026&venueId=venue-a&includePlans=true", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"budgetHours":100`) || !strings.Contains(response.Body.String(), `"scheduledHours":null`) || !strings.Contains(response.Body.String(), `"availableYears":[2026,2027]`) {
		t.Fatalf("status=%d body=%s mock=%v", response.Code, response.Body, mock.ExpectationsWereMet())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	mux, mock, session = venueRouteHarness(t)
	session()
	mock.ExpectQuery("SELECT rr.external_id").WithArgs("local-route", "labor_goals.view").WillReturnRows(sqlmock.NewRows([]string{"external_id"}))
	denied := venueRouteRequest(mux, http.MethodGet, "/api/labor-goals/targets?year=2026&venueId=venue-a&includePlans=true", "")
	if denied.Code != 403 {
		t.Fatalf("unauthorized plan data exposed: %d", denied.Code)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
