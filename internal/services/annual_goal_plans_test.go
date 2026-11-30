package services

import (
	"github.com/DATA-DOG/go-sqlmock"
	"testing"
	"time"
	"wedding-project/internal/models"
)

func TestAnnualPlansUseImportedTargetsAndSyncedGuests(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	rows := sqlmock.NewRows([]string{"id", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count", "created_at", "guests", "events", "missing"})
	rows.AddRow("jan", 2026, 1, "2026-01", "January", start, end, 4.6, 32, start, 250, 2, 0)
	rows.AddRow("feb", 2026, 2, "2026-02", "February", end.AddDate(0, 0, 1), end.AddDate(0, 0, 28), 4, 28, start, 100, 2, 1)
	mock.ExpectQuery("SELECT p.id").WithArgs("a", 2026).WillReturnRows(rows)
	target := 2.5
	private := 99.0
	plans, err := BuildAnnualGoalPlans(t.Context(), db, "a", 2026, []models.LaborEfficiencyTarget{
		{VenueID: "a", PeriodKey: "2026-01", FOHTarget: &target},
		{VenueID: "b", PeriodKey: "2026-01", FOHTarget: &private},
		{VenueID: "a", PeriodKey: "2026-FY", BOHTarget: &private},
		{VenueID: "a", PeriodKey: "2026-02", FOHTarget: &target},
	})
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans=%+v err=%v", plans, err)
	}
	if plans[0].FOH.BudgetHours == nil || *plans[0].FOH.BudgetHours != 100 || plans[0].BOH.TargetLE != nil {
		t.Fatal("wrong goal, annual fallback or budget")
	}
	if plans[1].FOH.TotalGuests != nil || plans[1].FOH.BudgetHours != nil {
		t.Fatal("partial guest counts produced a budget")
	}
	for _, plan := range plans {
		if plan.FOH.ScheduledHours != nil || plan.FOH.RemainingHours != nil || plan.BOH.CurrentLE != nil {
			t.Fatal("invented staffing metrics")
		}
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
