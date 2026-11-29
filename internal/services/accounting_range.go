package services

import (
	"fmt"
	"sort"
	"time"
	"wedding-project/internal/models"
)

// SelectAccountingRange is the single source of preset/completion rules. The
// caller supplies today's date in the shared reporting timezone, not browser time.
func SelectAccountingRange(calendar []models.AccountingPeriod, preset, from, through, today string) ([]models.AccountingPeriod, error) {
	if len(calendar) == 0 {
		return nil, fmt.Errorf("No accounting periods available. Upload the accounting calendar first.")
	}
	for i, p := range calendar {
		key, err := time.Parse("2006-01", p.PeriodKey)
		start, startErr := time.Parse("2006-01-02", p.StartDate)
		end, endErr := time.Parse("2006-01-02", p.EndDate)
		if err != nil || key.Year() < 1 || key.Format("2006-01") != p.PeriodKey || startErr != nil || endErr != nil || end.Before(start) {
			return nil, fmt.Errorf("Accounting calendar has invalid periods. Correct the uploaded calendar.")
		}
		if i > 0 && (calendar[i-1].EndDate >= p.StartDate || calendar[i-1].PeriodKey >= p.PeriodKey) {
			return nil, fmt.Errorf("Accounting periods overlap or are out of order. Correct the uploaded calendar.")
		}
	}
	var selected []models.AccountingPeriod
	if preset != "" {
		count := map[string]int{"last1": 1, "last3": 3, "last12": 12}[preset]
		if count == 0 {
			return nil, fmt.Errorf("Invalid accounting preset.")
		}
		end := sort.Search(len(calendar), func(i int) bool { return calendar[i].EndDate >= today })
		if end < count {
			return nil, fmt.Errorf("Only %d completed accounting periods available; this view needs %d. Upload the missing accounting periods or choose a shorter range.", end, count)
		}
		selected = calendar[end-count : end]
	} else {
		for _, p := range calendar {
			if p.PeriodKey >= from && p.PeriodKey <= through {
				selected = append(selected, p)
			}
		}
		if len(selected) == 0 || selected[0].PeriodKey != from || selected[len(selected)-1].PeriodKey != through {
			return nil, fmt.Errorf("Selected accounting periods are unavailable. Choose the range again.")
		}
	}
	for i := 1; i < len(selected); i++ {
		prev := selected[i-1]
		next := selected[i]
		month, _ := time.Parse("2006-01", prev.PeriodKey)
		day, _ := time.Parse("2006-01-02", prev.EndDate)
		if month.AddDate(0, 1, 0).Format("2006-01") != next.PeriodKey || day.AddDate(0, 0, 1).Format("2006-01-02") != next.StartDate {
			return nil, fmt.Errorf("Accounting periods are missing between the selected months. Upload the missing calendar periods.")
		}
	}
	return selected, nil
}
