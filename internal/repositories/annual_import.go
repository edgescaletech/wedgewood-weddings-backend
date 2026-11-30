package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"

	"github.com/lib/pq"
	"wedding-project/internal/auth"
	"wedding-project/internal/models"
)

var ErrYearImported = errors.New("this year already contains imported data; existing years cannot be changed")
var ErrImportBusy = errors.New("another import is busy; no data was saved, please retry shortly")

// ImportAnnual claims a single scope and copies all rows in one short transaction.
// PostgreSQL's unique constraint coordinates every backend instance. No app mutex
// or table-wide lock is needed. CSV validation must finish before calling this.
func ImportAnnual(ctx context.Context, db *sql.DB, kind string, year int, targets []models.LaborEfficiencyTarget, periods []models.AccountingPeriod) (err error) {
	if db == nil {
		return fmt.Errorf("database unavailable")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	defer func() {
		var pg *pq.Error
		if errors.As(err, &pg) {
			switch pg.Code {
			case "23505":
				err = ErrYearImported
			case "55P03", "40P01", "57014":
				err = ErrImportBusy
			}
		}
	}()
	if _, err = tx.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `SET LOCAL statement_timeout = '30s'`); err != nil {
		return err
	}
	var actor any
	if user, ok := auth.User(ctx); ok {
		actor = user.ID
	}
	// Claim every scope in ascending year order to avoid opposite-order deadlocks.
	counts := map[int]int{}
	table := "labor_efficiency_targets"
	if kind == "labor_targets" {
		counts[year] = len(targets)
	} else if kind == "accounting_periods" {
		table = "accounting_periods"
		for _, p := range periods {
			counts[p.Year]++
		}
	} else {
		return fmt.Errorf("invalid import type")
	}
	years := make([]int, 0, len(counts))
	for y := range counts {
		years = append(years, y)
	}
	sort.Ints(years)
	if len(years) == 0 {
		return fmt.Errorf("empty import")
	}
	var exists bool
	for _, y := range years {
		if _, err = tx.ExecContext(ctx, `INSERT INTO annual_imports(import_type,year,row_count,imported_by) VALUES($1,$2,$3,$4)`, kind, y, counts[y], actor); err != nil {
			var pg *pq.Error
			if errors.As(err, &pg) && pg.Code == "23505" {
				return fmt.Errorf("%d: %w", y, ErrYearImported)
			}
			return err
		}
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE year=$1)`, y).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%d: %w", y, ErrYearImported)
		}
	}

	if kind == "labor_targets" {
		sort.Slice(targets, func(i, j int) bool {
			if targets[i].VenueID == targets[j].VenueID {
				return targets[i].PeriodKey < targets[j].PeriodKey
			}
			return targets[i].VenueID < targets[j].VenueID
		})
		var stmt *sql.Stmt
		stmt, err = tx.PrepareContext(ctx, pq.CopyIn("labor_efficiency_targets", "venue_id", "venue_number", "year", "period_key", "foh_target", "boh_target"))
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, t := range targets {
			if _, err = stmt.ExecContext(ctx, t.VenueID, nilIfEmpty(t.VenueNumber), t.Year, t.PeriodKey, t.FOHTarget, t.BOHTarget); err != nil {
				return err
			}
		}
		if _, err = stmt.ExecContext(ctx); err != nil {
			return err
		}
		if err = stmt.Close(); err != nil {
			return err
		}
	} else {
		// Reject overlap with any already uploaded year, including malformed legacy calendars.
		sort.Slice(periods, func(i, j int) bool { return periods[i].PeriodKey < periods[j].PeriodKey })
		for _, y := range years {
			var start, end string
			for _, p := range periods {
				if p.Year == y {
					if start == "" {
						start = p.StartDate
					}
					end = p.EndDate
				}
			}
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM accounting_periods WHERE start_date <= $2::date AND end_date >= $1::date)`, start, end).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("accounting dates for %d overlap an existing year; no data was saved", y)
			}
		}

		stmt, e := tx.PrepareContext(ctx, pq.CopyIn("accounting_periods", "year", "period_number", "period_key", "month_name", "start_date", "end_date", "weeks_count", "days_count"))
		if e != nil {
			return e
		}
		defer stmt.Close()
		for _, p := range periods {
			if _, err = stmt.ExecContext(ctx, p.Year, p.PeriodNumber, p.PeriodKey, p.MonthName, p.StartDate, p.EndDate, p.WeeksCount, p.DaysCount); err != nil {
				return err
			}
		}
		if _, err = stmt.ExecContext(ctx); err != nil {
			return err
		}
		if err = stmt.Close(); err != nil {
			return err
		}
	}
	return tx.Commit()
}
