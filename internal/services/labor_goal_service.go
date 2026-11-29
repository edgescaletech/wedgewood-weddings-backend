package services

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"

	"wedding-project/internal/models"
	"wedding-project/internal/repositories"
)

// round2 rounds float64 to two decimal places.
func round2(val float64) float64 {
	return math.Round(val*100) / 100
}

// formatDatesRange formats start and end dates as "Nov 23–Nov 29"
func formatDatesRange(start, end time.Time) string {
	if start.Month() == end.Month() {
		return fmt.Sprintf("%s %d–%s %d", start.Format("Jan"), start.Day(), end.Format("Jan"), end.Day())
	}
	return fmt.Sprintf("%s %d–%s %d", start.Format("Jan"), start.Day(), end.Format("Jan"), end.Day())
}

// BuildLaborGoalsSummary uses synced events and imported targets only. Staffing
// metrics stay nil until a verified schedule source is connected.
func BuildLaborGoalsSummary(ctx context.Context, db *sql.DB, venueID string, weekStart time.Time) (*models.LaborGoalsSummaryResponse, error) {
	wd := int(weekStart.Weekday())
	if wd == 0 {
		wd = 7
	}
	monday := weekStart.AddDate(0, 0, -(wd - 1))
	monday = time.Date(monday.Year(), monday.Month(), monday.Day(), 0, 0, 0, 0, time.UTC)
	sunday := monday.AddDate(0, 0, 6)
	period, err := repositories.GetAccountingPeriodForDate(ctx, db, monday)
	if err != nil {
		return nil, err
	}
	resp := &models.LaborGoalsSummaryResponse{VenueID: venueID, IncludedEvents: []models.BudgetEvent{}}
	resp.WeekPlan.Label = "This week’s plan"
	resp.WeekPlan.Dates = formatDatesRange(monday, sunday)
	resp.MonthPlan.Label = "Accounting month unavailable"
	resp.MonthPlan.Dates = "Upload the accounting calendar for this date."
	var foh, boh *float64
	var start, end time.Time
	if period != nil {
		start, err = time.Parse("2006-01-02", period.StartDate)
		if err != nil {
			return nil, err
		}
		end, err = time.Parse("2006-01-02", period.EndDate)
		if err != nil {
			return nil, err
		}
		resp.PeriodKey = period.PeriodKey
		resp.MonthPlan.Label = "This month · " + period.MonthName
		resp.MonthPlan.Dates = formatDatesRange(start, end)
		target, e := repositories.GetLaborTarget(ctx, db, venueID, period.PeriodKey)
		if e != nil {
			return nil, e
		}
		if target != nil {
			foh = validTarget(target.FOHTarget)
			boh = validTarget(target.BOHTarget)
			resp.HasLiveGoal = foh != nil || boh != nil
		}
	}
	guests, events, complete, err := repositories.GetEventBudgetCounts(ctx, db, venueID, monday, sunday)
	if err != nil {
		return nil, err
	}
	// At the calendar-year edge a Monday–Sunday week can span two target periods.
	// Do not apply one month's target to guests outside its accounting dates.
	weekFoh, weekBoh := foh, boh
	if period == nil || sunday.After(end) {
		weekFoh = nil
		weekBoh = nil
	}
	resp.WeekPlan.FOH = budgetMetric(guests, events, complete, weekFoh)
	resp.WeekPlan.BOH = budgetMetric(guests, events, complete, weekBoh)
	if period != nil {
		resp.IncludedEvents, err = repositories.GetBudgetEvents(ctx, db, venueID, start, end)
		if err != nil {
			return nil, err
		}
		guests, events, complete = 0, len(resp.IncludedEvents), true
		for _, event := range resp.IncludedEvents {
			if event.GuestCount == nil {
				complete = false
			} else {
				guests += *event.GuestCount
			}
		}
		resp.MonthPlan.FOH = budgetMetric(guests, events, complete, foh)
		resp.MonthPlan.BOH = budgetMetric(guests, events, complete, boh)
	}
	return resp, nil
}
func validTarget(value *float64) *float64 {
	if value == nil || *value <= 0 || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return nil
	}
	return value
}
func budgetMetric(guests, events int, complete bool, target *float64) models.DepartmentMetric {
	metric := models.DepartmentMetric{TargetLE: target, TotalEvents: &events}
	if complete {
		metric.TotalGuests = &guests
		if target != nil {
			budget := round2(float64(guests) / *target)
			metric.BudgetHours = &budget
		}
	}
	return metric
}
