package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"wedding-project/internal/models"
)

func TestAnnualImportPostgres(t *testing.T) {
	dsn := os.Getenv("RBAC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("RBAC_TEST_DATABASE_URL not configured")
	}
	base, e := sql.Open("postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer base.Close()
	schema := "annual_import_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, e = base.Exec("CREATE SCHEMA " + schema); e != nil {
		t.Fatal(e)
	}
	defer base.Exec("DROP SCHEMA " + schema + " CASCADE")
	u, e := url.Parse(dsn)
	if e != nil {
		t.Fatal(e)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, e := sql.Open("postgres", u.String())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, name := range []string{"001_phase1_tables.up.sql", "004_accounting_and_labor_goals.up.sql", "005_venue_number_and_region.up.sql", "012_annual_imports.up.sql"} {
		data, e := os.ReadFile(filepath.Join("..", "migrations", name))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(data)); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = db.Exec(`INSERT INTO venues(id,name) VALUES('v','Venue')`); e != nil {
		t.Fatal(e)
	}
	rows := func(year int) []models.LaborEfficiencyTarget {
		out := []models.LaborEfficiencyTarget{}
		for month := 1; month <= 12; month++ {
			value := 2.5
			out = append(out, models.LaborEfficiencyTarget{VenueID: "v", Year: year, PeriodKey: fmt.Sprintf("%d-%02d", year, month), FOHTarget: &value})
		}
		return out
	}
	ctx := context.Background()
	// Two independent database pools model separate backend instances.
	db2, e := sql.Open("postgres", u.String())
	if e != nil {
		t.Fatal(e)
	}
	defer db2.Close()
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, pool := range []*sql.DB{db, db2} {
		wg.Add(1)
		go func(pool *sql.DB) {
			defer wg.Done()
			<-start
			results <- ImportAnnual(ctx, pool, "labor_targets", 2028, rows(2028), nil)
		}(pool)
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for e := range results {
		if e == nil {
			success++
		} else if errors.Is(e, ErrYearImported) {
			conflict++
		} else {
			t.Fatal(e)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflict)
	}
	var count int
	if e = db.QueryRow(`SELECT count(*) FROM labor_efficiency_targets WHERE year=2028`).Scan(&count); e != nil || count != 12 {
		t.Fatalf("count=%d err=%v", count, e)
	}
	// A failed COPY must release both the marker and every target row.
	broken := rows(2029)
	broken[11].VenueID = "missing"
	if e = ImportAnnual(ctx, db, "labor_targets", 2029, broken, nil); e == nil {
		t.Fatal("foreign key failure accepted")
	}
	if e = db.QueryRow(`SELECT count(*) FROM annual_imports WHERE year=2029`).Scan(&count); e != nil || count != 0 {
		t.Fatalf("failed import locked year: %d %v", count, e)
	}
	if e = ImportAnnual(ctx, db, "labor_targets", 2029, rows(2029), nil); e != nil {
		t.Fatal(e)
	}
	// A held claim for one year does not block another year, but competing claims time out.
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`INSERT INTO annual_imports(import_type,year,row_count) VALUES('labor_targets',2030,12)`); e != nil {
		t.Fatal(e)
	}
	if e = ImportAnnual(ctx, db2, "labor_targets", 2031, rows(2031), nil); e != nil {
		t.Fatal(e)
	}
	before := time.Now()
	e = ImportAnnual(ctx, db2, "labor_targets", 2030, rows(2030), nil)
	if !errors.Is(e, ErrImportBusy) || time.Since(before) > 6*time.Second {
		t.Fatalf("expected bounded conflict wait: %v", e)
	}
	tx.Rollback()
	if e = ImportAnnual(ctx, db2, "labor_targets", 2030, rows(2030), nil); e != nil {
		t.Fatal(e)
	}
	// Legacy data without markers must never be overwritten.
	if _, e = db.Exec(`INSERT INTO labor_efficiency_targets(venue_id,year,period_key) VALUES('v',2032,'2032-01')`); e != nil {
		t.Fatal(e)
	}
	if e = ImportAnnual(ctx, db, "labor_targets", 2032, rows(2032), nil); !errors.Is(e, ErrYearImported) {
		t.Fatalf("legacy overwrite: %v", e)
	}
	// Calendar COPY uses the same guard, and a new year remains independently importable.
	calendar := func(year int) []models.AccountingPeriod {
		var out []models.AccountingPeriod
		for month := 1; month <= 12; month++ {
			start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
			end := start.AddDate(0, 1, -1)
			out = append(out, models.AccountingPeriod{Year: year, PeriodNumber: month, PeriodKey: start.Format("2006-01"), MonthName: start.Month().String(), StartDate: start.Format("2006-01-02"), EndDate: end.Format("2006-01-02"), WeeksCount: math.Round(float64(end.Day())/7*10) / 10, DaysCount: end.Day()})
		}
		return out
	}
	for _, year := range []int{2028, 2029} {
		if e = ImportAnnual(ctx, db, "accounting_periods", year, nil, calendar(year)); e != nil {
			t.Fatal(e)
		}
	}
	if e = ImportAnnual(ctx, db2, "accounting_periods", 2028, nil, calendar(2028)); !errors.Is(e, ErrYearImported) {
		t.Fatalf("calendar overwrite: %v", e)
	}
	// Earlier new claims roll back when a later year is already imported.
	mixed := append(calendar(2027), calendar(2028)...)
	if e = ImportAnnual(ctx, db, "accounting_periods", 0, nil, mixed); !errors.Is(e, ErrYearImported) {
		t.Fatalf("mixed upload accepted: %v", e)
	}
	if e = db.QueryRow(`SELECT count(*) FROM annual_imports WHERE import_type='accounting_periods' AND year=2027`).Scan(&count); e != nil || count != 0 {
		t.Fatalf("partial claim: %d %v", count, e)
	}
	if e = db.QueryRow(`SELECT count(*) FROM accounting_periods WHERE year=2027`).Scan(&count); e != nil || count != 0 {
		t.Fatalf("partial calendar: %d %v", count, e)
	}
	// Opposite input order across instances still claims years in one order.
	start = make(chan struct{})
	results = make(chan error, 2)
	for i, pool := range []*sql.DB{db, db2} {
		wg.Add(1)
		go func(i int, pool *sql.DB) {
			defer wg.Done()
			<-start
			batch := append(calendar(2033), calendar(2034)...)
			if i == 1 {
				batch = append(calendar(2034), calendar(2033)...)
			}
			results <- ImportAnnual(ctx, pool, "accounting_periods", 0, nil, batch)
		}(i, pool)
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict = 0, 0
	for e := range results {
		if e == nil {
			success++
		} else if errors.Is(e, ErrYearImported) {
			conflict++
		} else {
			t.Fatal(e)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("multi-year concurrency: success=%d conflict=%d", success, conflict)
	}

}
