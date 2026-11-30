package repositories

import (
	"context"
	"database/sql"
	"time"
	"wedding-project/internal/models"
)

type PeriodGuestTotals struct {
	Period  models.AccountingPeriod
	Guests  int
	Events  int
	Missing int
}

// GetAnnualPeriodGuests loads all periods and event aggregates in one bounded
// read, rather than one summary request per month. No employee data is assumed.
func GetAnnualPeriodGuests(ctx context.Context, db *sql.DB, venueID string, year int) ([]PeriodGuestTotals, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.id,p.year,p.period_number,p.period_key,p.month_name,p.start_date,p.end_date,p.weeks_count,p.days_count,p.created_at,
 COALESCE(SUM(e.guest_count),0),COUNT(e.id),COUNT(e.id) FILTER(WHERE e.guest_count IS NULL OR e.guest_count<=0)
 FROM accounting_periods p LEFT JOIN events e ON e.venue_id=$1 AND e.is_active IS NOT FALSE AND e.event_date BETWEEN p.start_date AND p.end_date
 WHERE p.year=$2 GROUP BY p.id ORDER BY p.period_number LIMIT 13`, venueID, year)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []PeriodGuestTotals{}
	for rows.Next() {
		var item PeriodGuestTotals
		var start, end time.Time
		p := &item.Period
		if err = rows.Scan(&p.ID, &p.Year, &p.PeriodNumber, &p.PeriodKey, &p.MonthName, &start, &end, &p.WeeksCount, &p.DaysCount, &p.CreatedAt, &item.Guests, &item.Events, &item.Missing); err != nil {
			return nil, err
		}
		p.StartDate = start.Format("2006-01-02")
		p.EndDate = end.Format("2006-01-02")
		result = append(result, item)
	}
	return result, rows.Err()
}

func GetAccountingYears(ctx context.Context, db *sql.DB) ([]int, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT year FROM accounting_periods ORDER BY year LIMIT 101`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	years := []int{}
	for rows.Next() {
		var year int
		if err = rows.Scan(&year); err != nil {
			return nil, err
		}
		years = append(years, year)
	}
	return years, rows.Err()
}

func GetGoalVenue(ctx context.Context, db *sql.DB, id string) (*models.Venue, error) {
	venue := &models.Venue{}
	err := db.QueryRowContext(ctx, `SELECT id,name,COALESCE(timezone,'') FROM venues WHERE id=$1 AND is_active`, id).Scan(&venue.ID, &venue.Name, &venue.Timezone)
	return venue, err
}
