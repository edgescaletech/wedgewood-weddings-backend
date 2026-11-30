package services

import (
	"github.com/DATA-DOG/go-sqlmock"
	"testing"
	"time"
	"wedding-project/internal/models"
)

func TestLaborCalculations(t *testing.T) {
	// Test Allowed Budget Hours: Guests / Target LE
	// 540 guests / 2.10 FOH Target = 257.14 hours
	guests := 540
	fohTarget := 2.10
	budget := round2(float64(guests) / fohTarget)
	if budget != 257.14 {
		t.Fatalf("expected budget 257.14, got %.2f", budget)
	}

	// 540 guests / 3.50 BOH Target = 154.29 hours
	bohTarget := 3.50
	bohBudget := round2(float64(guests) / bohTarget)
	if bohBudget != 154.29 {
		t.Fatalf("expected BOH budget 154.29, got %.2f", bohBudget)
	}

	// Test Remaining Hours: Budget - Scheduled
	scheduled := 100.0
	remaining := round2(budget - scheduled)
	if remaining != 157.14 {
		t.Fatalf("expected remaining 157.14, got %.2f", remaining)
	}

	// Test Date Formatting helper
	start := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	formatted := formatDatesRange(start, end)
	if formatted != "Nov 23–Nov 29" {
		t.Fatalf("expected 'Nov 23–Nov 29', got %q", formatted)
	}
}

func TestSummaryUsesOnlyVerifiedInputs(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		period, target, complete bool
		foh                      any
	}{
		{"live", true, true, true, 2.3},
		{"missing guests", true, true, false, 2.3},
		{"missing department target", true, true, true, nil},
		{"missing target", true, false, true, nil},
		{"missing calendar", false, false, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, e := sqlmock.New()
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			monday := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
			rows := sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at"})
			if tc.period {
				rows.AddRow("p", 2026, 12, "2026-12", "December", monday, time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), 4.6, 32, monday)
			}
			mock.ExpectQuery("SELECT id, year").WithArgs("2026-11-30").WillReturnRows(rows)
			if tc.period {
				targets := sqlmock.NewRows([]string{"id", "venue_id", "venue_number", "year", "period_key", "foh_target", "boh_target"})
				if tc.target {
					targets.AddRow("t", "v", "1", 2026, "2026-12", tc.foh, 4.6)
				}
				mock.ExpectQuery("SELECT id, venue_id").WithArgs("v", "2026-12").WillReturnRows(targets)
			}
			missing := 0
			if !tc.complete {
				missing = 1
			}
			mock.ExpectQuery("SELECT COALESCE").WithArgs("v", "2026-11-30", "2026-12-06").WillReturnRows(sqlmock.NewRows([]string{"guests", "events", "missing"}).AddRow(230, 4, missing))
			if tc.period {
				var count any = 460
				if !tc.complete {
					count = nil
				}
				mock.ExpectQuery("SELECT id,name,event_date,guest_count").WithArgs("v", "2026-11-30", "2026-12-31").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "event_date", "guest_count"}).AddRow("event-a", "Live wedding", monday, count))
			}
			response, e := BuildLaborGoalsSummary(t.Context(), db, "v", monday)
			if e != nil {
				t.Fatal(e)
			}
			for _, m := range []models.DepartmentMetric{response.WeekPlan.FOH, response.WeekPlan.BOH, response.MonthPlan.FOH, response.MonthPlan.BOH} {
				if m.ScheduledHours != nil || m.CurrentLE != nil || m.RemainingHours != nil || m.EventsWithStaffing != nil {
					t.Fatalf("invented staffing: %+v", m)
				}
			}
			if tc.period && (len(response.IncludedEvents) != 1 || *response.MonthPlan.FOH.TotalEvents != len(response.IncludedEvents)) {
				t.Fatal("list and totals disagree")
			}
			if tc.name == "live" {
				if response.WeekPlan.FOH.BudgetHours == nil || *response.WeekPlan.FOH.BudgetHours != 100 {
					t.Fatalf("budget: %+v", response.WeekPlan.FOH)
				}
				if response.MonthPlan.Label != "This month · December" {
					t.Fatal(response.MonthPlan.Label)
				}
			} else if response.WeekPlan.FOH.BudgetHours != nil {
				t.Fatalf("invented budget: %+v", response.WeekPlan.FOH)
			}
			if !tc.complete && response.WeekPlan.FOH.TotalGuests != nil {
				t.Fatal("partial total shown as complete")
			}
			if e = mock.ExpectationsWereMet(); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestBudgetMetricZeroAndMissingAreDifferent(t *testing.T) {
	target := 2.5
	empty := budgetMetric(0, 0, true, &target)
	if empty.BudgetHours == nil || *empty.BudgetHours != 0 {
		t.Fatal("empty period should have zero budget")
	}
	missing := budgetMetric(0, 1, false, &target)
	if missing.BudgetHours != nil || missing.TotalGuests != nil {
		t.Fatal("missing guests treated as zero")
	}
}
