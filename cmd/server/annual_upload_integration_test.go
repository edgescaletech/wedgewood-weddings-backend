package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"wedding-project/internal/repositories"
)

func TestAnnualCSVValidationAndCommitPostgres(t *testing.T) {
	dsn := os.Getenv("RBAC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("RBAC_TEST_DATABASE_URL not configured")
	}
	base, e := sql.Open("postgres", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer base.Close()
	schema := "annual_csv_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
		data, e := os.ReadFile(filepath.Join("..", "..", "internal", "migrations", name))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(data)); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = db.Exec(`INSERT INTO venues(id,name,venue_number) VALUES('v','Venue','101')`); e != nil {
		t.Fatal(e)
	}
	var csv strings.Builder
	csv.WriteString("Venue,Month,FOH,BOH\n")
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&csv, "Venue,2027-%02d,2.5,\n", i)
	}
	valid := csv.String()
	for _, bad := range []string{
		strings.Replace(valid, "2027-02,2.5", "2027-02,abc", 1),
		valid + "Venue,2027-01,2.5,3\n",
		strings.Replace(valid, "2027-02", "2028-02", 1),
		strings.Replace(valid, "Venue,2027-03", "Missing venue,2027-03", 1),
		strings.Replace(valid, "Venue,2027-12,2.5,\n", "", 1),
	} {
		result, err := processLaborGoalsCSV(t.Context(), db, strings.NewReader(bad))
		if err == nil || result.Imported != 0 {
			t.Fatalf("invalid accepted: %+v %v", result, err)
		}
		var count int
		if e = db.QueryRow(`SELECT count(*) FROM labor_efficiency_targets`).Scan(&count); e != nil || count != 0 {
			t.Fatalf("partial save: %d %v", count, e)
		}
	}
	result, e := processLaborGoalsCSV(t.Context(), db, strings.NewReader(valid))
	if e != nil || result.Imported != 12 {
		t.Fatalf("valid rejected: %+v %v", result, e)
	}
	if _, e = processLaborGoalsCSV(t.Context(), db, strings.NewReader(valid)); !errors.Is(e, repositories.ErrYearImported) {
		t.Fatalf("reupload accepted: %v", e)
	}
	// Representative client calendar: year-edge months are clipped to Jan 1 / Dec 31.
	starts := []string{"2026-01-01", "2026-02-02", "2026-03-02", "2026-04-06", "2026-05-04", "2026-06-01", "2026-07-06", "2026-08-03", "2026-08-31", "2026-10-05", "2026-11-02", "2026-11-30"}
	ends := []string{"2026-02-01", "2026-03-01", "2026-04-05", "2026-05-03", "2026-05-31", "2026-07-05", "2026-08-02", "2026-08-30", "2026-10-04", "2026-11-01", "2026-11-29", "2026-12-31"}
	csv.Reset()
	csv.WriteString("Year,Period Key,Start Date,End Date\n")
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&csv, "2026,2026-%02d,%s,%s\n", i+1, starts[i], ends[i])
	}
	calendar := csv.String()
	invalid := strings.Replace(calendar, "2026-08-31", "2026-09-01", 1)
	if _, e = processAccountingPeriodsCSV(t.Context(), db, strings.NewReader(invalid)); e == nil {
		t.Fatal("gap accepted")
	}
	var count int
	if e = db.QueryRow(`SELECT count(*) FROM accounting_periods`).Scan(&count); e != nil || count != 0 {
		t.Fatalf("partial calendar: %d %v", count, e)
	}
	result, e = processAccountingPeriodsCSV(t.Context(), db, strings.NewReader(calendar))
	if e != nil || result.Imported != 12 {
		t.Fatalf("valid calendar: %+v %v", result, e)
	}
	if _, e = processAccountingPeriodsCSV(t.Context(), db, strings.NewReader(calendar)); !errors.Is(e, repositories.ErrYearImported) {
		t.Fatalf("calendar reupload: %v", e)
	}
	// Exercise the exact client CSV, including banners, decimal weeks, eight
	// years, 27-day January and 37-day December boundary periods.
	if _, e = db.Exec(`DELETE FROM accounting_periods; DELETE FROM annual_imports WHERE import_type='accounting_periods'`); e != nil {
		t.Fatal(e)
	}
	client, e := os.ReadFile(filepath.Join("testdata", "client_accounting_calendar.csv"))
	if e != nil {
		t.Fatal(e)
	}
	invalidClient := strings.Replace(string(client), ",29,4.1", ",29,4.2", 1)
	if _, e = processAccountingPeriodsCSV(t.Context(), db, strings.NewReader(invalidClient)); e == nil {
		t.Fatal("wrong fractional week count accepted")
	}
	if e = db.QueryRow(`SELECT count(*) FROM accounting_periods`).Scan(&count); e != nil || count != 0 {
		t.Fatalf("partial multi-year save: %d %v", count, e)
	}
	result, e = processAccountingPeriodsCSV(t.Context(), db, strings.NewReader(string(client)))
	if e != nil || result.Imported != 96 {
		t.Fatalf("client CSV rejected: %+v %v", result, e)
	}
	var weeks float64
	if e = db.QueryRow(`SELECT weeks_count FROM accounting_periods WHERE period_key='2024-12'`).Scan(&weeks); e != nil || weeks != 5.3 {
		t.Fatalf("decimal weeks lost: %v %v", weeks, e)
	}
	if e = db.QueryRow(`SELECT count(*) FROM annual_imports WHERE import_type='accounting_periods' AND row_count=12`).Scan(&count); e != nil || count != 8 {
		t.Fatalf("year guards: %d %v", count, e)
	}
	if _, e = processAccountingPeriodsCSV(t.Context(), db, strings.NewReader(string(client))); !errors.Is(e, repositories.ErrYearImported) {
		t.Fatalf("multi-year reupload accepted: %v", e)
	}

}
