package services

import (
	"context"
	"database/sql"
	"wedding-project/internal/models"
	"wedding-project/internal/repositories"
)

type AnnualGoalPlan struct {
	Period models.AccountingPeriod `json:"period"`
	FOH    models.DepartmentMetric `json:"foh"`
	BOH    models.DepartmentMetric `json:"boh"`
}

func BuildAnnualGoalPlans(ctx context.Context, db *sql.DB, venueID string, year int, targets []models.LaborEfficiencyTarget) ([]AnnualGoalPlan, error) {
	rows, err := repositories.GetAnnualPeriodGuests(ctx, db, venueID, year)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]models.LaborEfficiencyTarget, len(targets))
	for _, target := range targets {
		if target.VenueID == venueID {
			byKey[target.PeriodKey] = target
		}
	}
	plans := make([]AnnualGoalPlan, 0, len(rows))
	for _, row := range rows {
		target := byKey[row.Period.PeriodKey]
		plans = append(plans, AnnualGoalPlan{Period: row.Period,
			FOH: budgetMetric(row.Guests, row.Events, row.Missing == 0, validTarget(target.FOHTarget)),
			BOH: budgetMetric(row.Guests, row.Events, row.Missing == 0, validTarget(target.BOHTarget))})
	}
	return plans, nil
}
