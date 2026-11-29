package repositories

import (
	"context"
	"database/sql"
	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLaborTargetRangePostgres(t *testing.T) {
	dsn := os.Getenv("RBAC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("RBAC_TEST_DATABASE_URL not configured")
	}
	base, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	schema := "target_range_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = base.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer base.Exec("DROP SCHEMA " + schema + " CASCADE")
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	db, err := sql.Open("postgres", parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, name := range []string{"001_phase1_tables.up.sql", "003_event_sync_tracking.up.sql", "004_accounting_and_labor_goals.up.sql", "005_venue_number_and_region.up.sql"} {
		contents, err := os.ReadFile(filepath.Join("..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(`INSERT INTO venues(id,name,region) VALUES('a','Allowed','West'),('b','Private','East');
 INSERT INTO labor_efficiency_targets(venue_id,year,period_key,foh_target) VALUES
 ('a',2026,'2026-10',1),('a',2026,'2026-11',2),('a',2026,'2026-FY',99),
 ('a',2027,'2027-02',3),('a',2027,'2027-03',4),('b',2026,'2026-11',5)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rows, err := GetLaborTargetsRange(ctx, db, "", "", "2026-11", "2027-02", []string{"a"})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if rows[0].PeriodKey != "2026-11" || rows[1].PeriodKey != "2027-02" {
		t.Fatalf("wrong range: %v", rows)
	}
	for _, row := range rows {
		if row.VenueID != "a" {
			t.Fatal("private venue leaked")
		}
	}
	rows, err = GetLaborTargetsRange(ctx, db, "", "East", "2026-11", "2027-02", []string{"a"})
	if err != nil || len(rows) != 0 {
		t.Fatalf("region ignored: %v %v", rows, err)
	}
	legacy, err := GetLaborTargets(ctx, db, "a", "", 2026)
	if err != nil || len(legacy) != 3 {
		t.Fatalf("legacy year semantics changed: %v %v", legacy, err)
	}
	if _, err = db.Exec(`INSERT INTO events(id,venue_id,name,event_date,guest_count,is_active) VALUES
      ('late','a','Later wedding','2026-11-29',150,true),
      ('early','a','Earlier wedding','2026-11-02',60,true),
      ('unknown','a','Guest count pending','2026-11-03',NULL,true),
      ('private','b','Private wedding','2026-11-02',999,true),
      ('outside','a','Outside month','2026-12-01',999,true),
      ('inactive','a','Inactive wedding','2026-11-02',999,false)`); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	included, err := GetBudgetEvents(ctx, db, "a", start, end)
	if err != nil || len(included) != 3 {
		t.Fatalf("included=%+v err=%v", included, err)
	}
	if included[0].ID != "early" || included[1].GuestCount != nil || included[2].ID != "late" {
		t.Fatalf("incorrect order or missing guest handling: %+v", included)
	}

	if _, err = db.Exec(`INSERT INTO accounting_periods(year,period_number,period_key,month_name,start_date,end_date,weeks_count,days_count) VALUES(2026,11,'2026-11','November','2026-11-02','2026-11-29',4,28),(2026,12,'2026-12','December','2026-11-30','2026-12-31',4.6,32)`); err != nil {
		t.Fatal(err)
	}
	annual, err := GetAnnualPeriodGuests(ctx, db, "a", 2026)
	if err != nil || len(annual) != 2 || annual[0].Guests != 210 || annual[0].Events != 3 || annual[0].Missing != 1 || annual[1].Guests != 999 {
		t.Fatalf("annual=%+v err=%v", annual, err)
	}
	other, err := GetAnnualPeriodGuests(ctx, db, "missing-venue", 2026)
	if err != nil || len(other) != 2 || other[0].Guests != 0 || other[0].Events != 0 || other[0].Missing != 0 {
		t.Fatalf("empty scope=%+v err=%v", other, err)
	}

}
