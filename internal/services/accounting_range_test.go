package services

import (
	"strings"
	"testing"
	"time"
	"wedding-project/internal/models"
)

func testCalendar() []models.AccountingPeriod {
	start := time.Date(2025, 11, 3, 0, 0, 0, 0, time.UTC)
	weeks := []int{4, 4, 5, 4, 5, 4, 4, 5, 4, 4, 5, 4, 4, 5, 4, 4}
	var periods []models.AccountingPeriod
	for i, n := range weeks {
		month := time.Date(2025, time.Month(11+i), 1, 0, 0, 0, 0, time.UTC)
		end := start.AddDate(0, 0, n*7-1)
		periods = append(periods, models.AccountingPeriod{PeriodKey: month.Format("2006-01"), MonthName: month.Format("January"), StartDate: start.Format("2006-01-02"), EndDate: end.Format("2006-01-02")})
		start = end.AddDate(0, 0, 1)
	}
	return periods
}
func TestCompletedAccountingPresets(t *testing.T) {
	calendar := testCalendar()
	for _, tc := range []struct {
		preset, today, from, through string
		count                        int
	}{
		{"last1", "2026-11-29", "2026-10", "2026-10", 1},
		{"last1", "2026-11-30", "2026-11", "2026-11", 1},
		{"last3", "2026-11-29", "2026-08", "2026-10", 3},
		{"last12", "2026-11-29", "2025-11", "2026-10", 12},
	} {
		periods, err := SelectAccountingRange(calendar, tc.preset, "", "", tc.today)
		if err != nil || len(periods) != tc.count || periods[0].PeriodKey != tc.from || periods[len(periods)-1].PeriodKey != tc.through {
			t.Fatalf("%+v: %v %v", tc, periods, err)
		}
	}
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := time.Parse(time.RFC3339, "2026-11-30T07:59:59Z")
	for _, instant := range []time.Time{before, before.Add(time.Second)} {
		today := instant.In(zone).Format("2006-01-02")
		periods, err := SelectAccountingRange(calendar, "last1", "", "", today)
		if err != nil {
			t.Fatal(err)
		}
		expected := "2026-10"
		if instant.After(before) {
			expected = "2026-11"
		}
		if periods[0].PeriodKey != expected {
			t.Fatalf("wrong midnight result %v", periods)
		}
	}
}
func TestAccountingCustomAndMissingCalendar(t *testing.T) {
	calendar := testCalendar()
	selected, err := SelectAccountingRange(calendar, "", "2026-07", "2026-11", "2026-11-29")
	if err != nil || len(selected) != 5 || selected[4].EndDate != "2026-11-29" {
		t.Fatalf("custom future/current %v %v", selected, err)
	}
	if _, err = SelectAccountingRange(calendar[1:], "last12", "", "", "2026-11-29"); err == nil || !strings.Contains(err.Error(), "Only 11") {
		t.Fatalf("missing history: %v", err)
	}
	missing := append([]models.AccountingPeriod{}, calendar[:10]...)
	missing = append(missing, calendar[11:]...)
	if _, err = SelectAccountingRange(missing, "last3", "", "", "2026-11-29"); err == nil {
		t.Fatal("gap accepted")
	}
	if _, err = SelectAccountingRange(nil, "last1", "", "", "2026-11-29"); err == nil {
		t.Fatal("empty calendar accepted")
	}
	invalid := append([]models.AccountingPeriod{}, calendar...)
	invalid[0].EndDate = "2026-02-30"
	if _, err = SelectAccountingRange(invalid, "last1", "", "", "2026-11-29"); err == nil {
		t.Fatal("invalid calendar accepted")
	}
	overlap := append([]models.AccountingPeriod{}, calendar...)
	overlap[1].StartDate = overlap[0].EndDate
	if _, err = SelectAccountingRange(overlap, "last1", "", "", "2026-11-29"); err == nil {
		t.Fatal("overlap accepted")
	}
}
