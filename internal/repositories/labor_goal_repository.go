package repositories

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/lib/pq"
	"strings"
	"time"

	"wedding-project/internal/models"
)

// GetAccountingPeriodForDate finds the 4-4-5 operational month containing the given date.
func GetAccountingPeriodForDate(ctx context.Context, db *sql.DB, targetDate time.Time) (*models.AccountingPeriod, error) {
	if db == nil {
		return nil, fmt.Errorf("database connection is nil")
	}

	dateStr := targetDate.Format("2006-01-02")
	query := `
		SELECT id, year, period_number, period_key, month_name, start_date, end_date, weeks_count, days_count, created_at
		FROM accounting_periods
		WHERE start_date <= $1::date AND end_date >= $1::date
		ORDER BY period_number ASC
		LIMIT 1;
	`

	var p models.AccountingPeriod
	var sDate, eDate time.Time
	err := db.QueryRowContext(ctx, query, dateStr).Scan(
		&p.ID,
		&p.Year,
		&p.PeriodNumber,
		&p.PeriodKey,
		&p.MonthName,
		&sDate,
		&eDate,
		&p.WeeksCount,
		&p.DaysCount,
		&p.CreatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get accounting period for date %s: %w", dateStr, err)
	}

	p.StartDate = sDate.Format("2006-01-02")
	p.EndDate = eDate.Format("2006-01-02")
	return &p, nil
}

// GetAccountingPeriodsByYear returns uploaded operational periods. Year zero
// discovers the calendar across years, bounded to 1201 so the handler can report overflow.
func GetAccountingPeriodsByYear(ctx context.Context, db *sql.DB, year int) ([]models.AccountingPeriod, error) {
	if db == nil {
		return nil, fmt.Errorf("database connection is nil")
	}

	query := `SELECT id, year, period_number, period_key, month_name, start_date, end_date, weeks_count, days_count, created_at FROM accounting_periods`
	var args []any
	if year != 0 {
		query += " WHERE year = $1"
		args = append(args, year)
	}
	query += " ORDER BY start_date, period_key LIMIT 1201"
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("get accounting periods by year %d: %w", year, err)
	}
	defer rows.Close()

	var periods []models.AccountingPeriod
	for rows.Next() {
		var p models.AccountingPeriod
		var sDate, eDate time.Time
		if err := rows.Scan(
			&p.ID,
			&p.Year,
			&p.PeriodNumber,
			&p.PeriodKey,
			&p.MonthName,
			&sDate,
			&eDate,
			&p.WeeksCount,
			&p.DaysCount,
			&p.CreatedAt,
		); err != nil {
			return nil, err
		}
		p.StartDate = sDate.Format("2006-01-02")
		p.EndDate = eDate.Format("2006-01-02")
		periods = append(periods, p)
	}

	return periods, rows.Err()
}

// GetLaborTarget retrieves target FOH/BOH values for a venue and period key.
func GetLaborTarget(ctx context.Context, db *sql.DB, venueID, periodKey string) (*models.LaborEfficiencyTarget, error) {
	if db == nil {
		return nil, fmt.Errorf("database connection is nil")
	}

	query := `
		SELECT id, venue_id, COALESCE(venue_number, ''), year, period_key, foh_target, boh_target
		FROM labor_efficiency_targets
		WHERE venue_id = $1 AND period_key = $2
		LIMIT 1;
	`

	var t models.LaborEfficiencyTarget
	err := db.QueryRowContext(ctx, query, venueID, periodKey).Scan(
		&t.ID,
		&t.VenueID,
		&t.VenueNumber,
		&t.Year,
		&t.PeriodKey,
		&t.FOHTarget,
		&t.BOHTarget,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get labor target (%s, %s): %w", venueID, periodKey, err)
	}

	return &t, nil
}

// GetLaborTargets returns targets with venue metadata, optionally filtered by venueID and region.
func GetLaborTargets(ctx context.Context, db *sql.DB, venueID, region string, year int) ([]models.LaborEfficiencyTarget, error) {
	return getLaborTargets(ctx, db, venueID, region, "t.year = $1", []any{year})
}

// GetLaborTargetsRange uses existing period/venue indexes and filters permitted
// venues in SQL. It performs one read without locks or a write transaction.
func GetLaborTargetsRange(ctx context.Context, db *sql.DB, venueID, region, from, through string, allowed []string) ([]models.LaborEfficiencyTarget, error) {
	if len(allowed) == 0 {
		return []models.LaborEfficiencyTarget{}, nil
	}
	return getLaborTargets(ctx, db, venueID, region,
		"t.period_key >= $1 AND t.period_key <= $2 AND t.period_key ~ '^[0-9]{4}-(0[1-9]|1[0-2])$' AND t.venue_id = ANY($3)",
		[]any{from, through, pq.Array(allowed)})
}

func getLaborTargets(ctx context.Context, db *sql.DB, venueID, region, predicate string, args []any) ([]models.LaborEfficiencyTarget, error) {
	if db == nil {
		return nil, fmt.Errorf("database connection is nil")
	}

	query := `
		SELECT
			t.id, t.venue_id, COALESCE(v.name, ''), COALESCE(v.region, ''),
			COALESCE(t.venue_number, v.venue_number, ''), t.year, t.period_key,
			t.foh_target, t.boh_target
		FROM labor_efficiency_targets t
		LEFT JOIN venues v ON v.id = t.venue_id
 WHERE ` + predicate
	argIdx := len(args) + 1

	if venueID != "" && venueID != "all" {
		query += fmt.Sprintf(" AND t.venue_id = $%d", argIdx)
		args = append(args, venueID)
		argIdx++
	}

	cleanRegion := strings.TrimSpace(region)
	if cleanRegion != "" && !strings.EqualFold(cleanRegion, "all") && !strings.EqualFold(cleanRegion, "all regions") {
		if strings.EqualFold(cleanRegion, "ungrouped") {
			query += " AND (v.region IS NULL OR TRIM(v.region) = '')"
		} else {
			query += fmt.Sprintf(" AND TRIM(v.region) = $%d", argIdx)
			args = append(args, cleanRegion)
			argIdx++
		}
	}

	query += " ORDER BY v.region ASC, v.name ASC, t.period_key ASC;"

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("get labor targets: %w", err)
	}
	defer rows.Close()

	var targets []models.LaborEfficiencyTarget
	for rows.Next() {
		var t models.LaborEfficiencyTarget
		if err := rows.Scan(
			&t.ID,
			&t.VenueID,
			&t.VenueName,
			&t.Region,
			&t.VenueNumber,
			&t.Year,
			&t.PeriodKey,
			&t.FOHTarget,
			&t.BOHTarget,
		); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}

	return targets, rows.Err()
}

// GetAllActiveVenues returns a list of all active venues with region and venue number.
func GetAllActiveVenues(ctx context.Context, db *sql.DB) ([]models.Venue, error) {
	if db == nil {
		return nil, fmt.Errorf("database connection is nil")
	}

	rows, err := db.QueryContext(ctx, `
		SELECT id, name, COALESCE(venue_number, ''), COALESCE(region, ''), COALESCE(timezone, 'America/Denver')
		FROM venues
		WHERE is_active = true
		ORDER BY region ASC, name ASC;
	`)
	if err != nil {
		return nil, fmt.Errorf("get all active venues: %w", err)
	}
	defer rows.Close()

	var venues []models.Venue
	for rows.Next() {
		var v models.Venue
		if err := rows.Scan(&v.ID, &v.Name, &v.VenueNumber, &v.Region, &v.Timezone); err != nil {
			return nil, err
		}
		v.IsActive = true
		venues = append(venues, v)
	}
	return venues, rows.Err()
}

// GetEventGuestCountAndCount sums guest_count and counts total events in a date range.
func GetEventGuestCountAndCount(ctx context.Context, db *sql.DB, venueID string, startDate, endDate time.Time) (int, int, error) {
	if db == nil {
		return 0, 0, nil
	}

	sDateStr := startDate.Format("2006-01-02")
	eDateStr := endDate.Format("2006-01-02")

	query := `
		SELECT COALESCE(SUM(guest_count), 0), COUNT(*)
		FROM events
		WHERE venue_id = $1 AND is_active IS NOT FALSE
		  AND event_date >= $2::date AND event_date <= $3::date;
	`

	var totalGuests, totalEvents int
	err := db.QueryRowContext(ctx, query, venueID, sDateStr, eDateStr).Scan(&totalGuests, &totalEvents)
	if err != nil {
		return 0, 0, fmt.Errorf("get guests in range (%s to %s): %w", sDateStr, eDateStr, err)
	}

	return totalGuests, totalEvents, nil
}

func nilIfEmpty(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

// GetEventBudgetCounts refuses to treat missing/non-positive event guest values
// as a complete guest total. A successfully queried empty period is truly zero.
func GetEventBudgetCounts(ctx context.Context, db *sql.DB, venueID string, start, end time.Time) (guests, events int, complete bool, err error) {
	if db == nil {
		return 0, 0, false, fmt.Errorf("database unavailable")
	}
	var missing int
	err = db.QueryRowContext(ctx, `SELECT COALESCE(SUM(guest_count),0),COUNT(*),COUNT(*) FILTER (WHERE guest_count IS NULL OR guest_count <= 0) FROM events WHERE venue_id=$1 AND is_active IS NOT FALSE AND event_date >= $2::date AND event_date <= $3::date`, venueID, start.Format("2006-01-02"), end.Format("2006-01-02")).Scan(&guests, &events, &missing)
	return guests, events, missing == 0, err
}

// GetBudgetEvents is the single source for the monthly list and its totals.
// Scope and active-event filtering match the weekly aggregation.
func GetBudgetEvents(ctx context.Context, db *sql.DB, venueID string, start, end time.Time) ([]models.BudgetEvent, error) {
	if db == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	rows, err := db.QueryContext(ctx, `SELECT id,name,event_date,guest_count FROM events WHERE venue_id=$1 AND is_active IS NOT FALSE AND event_date >= $2::date AND event_date <= $3::date ORDER BY event_date,id`, venueID, start.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []models.BudgetEvent{}
	for rows.Next() {
		var event models.BudgetEvent
		var date time.Time
		if err = rows.Scan(&event.ID, &event.Name, &date, &event.GuestCount); err != nil {
			return nil, err
		}
		event.EventDate = date.Format("2006-01-02")
		if event.GuestCount != nil && *event.GuestCount <= 0 {
			event.GuestCount = nil
		}
		events = append(events, event)
	}
	return events, rows.Err()
}
