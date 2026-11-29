package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"wedding-project/internal/auth"
	"wedding-project/internal/models"
	"wedding-project/internal/repositories"
	"wedding-project/internal/services"
)

// csvUploadResult is the JSON response body for a CSV import request.
type csvUploadResult struct {
	Imported int      `json:"imported"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Errors   []string `json:"errors"`
}

// ---------------------------------------------------------------------------
// Labor goals query handlers
// ---------------------------------------------------------------------------

func laborGoalsSummaryHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		venueID := r.URL.Query().Get("venueId")
		weekStr := r.URL.Query().Get("week")
		anchor := time.Now()
		if weekStr != "" {
			if parsed, err := time.Parse("2006-01-02", weekStr); err == nil {
				anchor = parsed
			}
		}

		summary, err := services.BuildLaborGoalsSummary(r.Context(), db, venueID, anchor)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		// Event names retain the existing schedules.view permission; users
		// with only labor_goals.view still receive their authorized totals.
		if user, ok := auth.User(r.Context()); ok {
			allowed, e := authorizedVenues(r.Context(), db, user.ID, "schedules.view")
			if e != nil {
				writeError(w, http.StatusServiceUnavailable, "authorization unavailable")
				return
			}
			if !allowed[venueID] {
				summary.IncludedEvents = nil
			}
		} else {
			summary.IncludedEvents = nil
		}
		writeJSON(w, http.StatusOK, summary)
	}
}

func laborGoalsTargetsHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		venueID, region := query.Get("venueId"), query.Get("region")
		yearStr := strings.TrimSpace(query.Get("year"))
		preset, from, through := query.Get("preset"), query.Get("fromPeriod"), query.Get("throughPeriod")
		rangeView := preset != "" || from != "" || through != ""
		includePlans := query.Get("includePlans")
		if query.Has("includePlans") && (includePlans != "true" || rangeView || venueID == "") {
			writeError(w, 400, "includePlans=true requires venueId and year, without preset or range filters")
			return
		}
		var targets []models.LaborEfficiencyTarget
		var err error
		response := map[string]any{"venueId": venueID, "region": region}
		if rangeView {
			validPreset := preset == "last1" || preset == "last3" || preset == "last12"
			if yearStr != "" || (preset != "" && (!validPreset || from != "" || through != "")) || (preset == "" && !validMonthlyRange(from, through)) {
				writeError(w, http.StatusBadRequest, "provide year, preset (last1/last3/last12), or fromPeriod and throughPeriod as ordered YYYY-MM (at most 120 months); do not combine them")
				return
			}
			timezone := os.Getenv("ACCOUNTING_PERIOD_REPORTING_TIMEZONE")
			if timezone == "" {
				timezone = "America/Los_Angeles"
			}
			location, zoneErr := time.LoadLocation(timezone)
			if zoneErr != nil {
				writeError(w, http.StatusInternalServerError, "invalid reporting timezone configuration")
				return
			}
			now := time.Now().In(location)
			today := now.Format("2006-01-02")
			calendar, calendarErr := repositories.GetAccountingPeriodsByYear(r.Context(), db, 0)
			if calendarErr != nil {
				writeError(w, http.StatusInternalServerError, "Could not load accounting periods. Please try again.")
				return
			}
			if len(calendar) > 1200 {
				writeError(w, http.StatusInternalServerError, "accounting calendar exceeds 1200 periods")
				return
			}
			if calendar == nil {
				calendar = []models.AccountingPeriod{}
			}
			selected, selectionErr := services.SelectAccountingRange(calendar, preset, from, through, today)
			if selected == nil {
				selected = []models.AccountingPeriod{}
			}
			response["availablePeriods"], response["periods"] = calendar, selected
			response["reportingTimezone"], response["asOfDate"], response["preset"] = timezone, today, preset
			nextDay := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, location)
			response["refreshAfterSeconds"] = int(nextDay.Sub(now).Seconds()) + 1
			response["selectionError"] = ""
			if selectionErr != nil {
				response["selectionError"] = selectionErr.Error()
			} else {
				from, through = selected[0].PeriodKey, selected[len(selected)-1].PeriodKey
				allowed := eventVenueAccess(r)
				ids := make([]string, 0, len(allowed))
				for id, permitted := range allowed {
					if permitted {
						ids = append(ids, id)
					}
				}
				targets, err = repositories.GetLaborTargetsRange(r.Context(), db, venueID, region, from, through, ids)
			}
			response["fromPeriod"], response["throughPeriod"] = from, through
		} else {
			if yearStr == "" {
				writeError(w, http.StatusBadRequest, "year is required unless preset or fromPeriod/throughPeriod is supplied")
				return
			}
			year, yearErr := strconv.Atoi(yearStr)
			if yearErr != nil || year < 1 || year > 9999 {
				writeError(w, http.StatusBadRequest, "invalid year: must be an integer between 1 and 9999")
				return
			}
			response["year"] = year
			targets, err = repositories.GetLaborTargets(r.Context(), db, venueID, region, year)
			if err == nil && includePlans == "true" {
				plans, e := services.BuildAnnualGoalPlans(r.Context(), db, venueID, year, targets)
				if e != nil {
					writeError(w, 500, "Could not load yearly plans. Please try again.")
					return
				}
				venue, e := repositories.GetGoalVenue(r.Context(), db, venueID)
				if e != nil {
					log.Printf("[Goals yearly venue] %v", e)
					writeError(w, 500, "Could not load venue details. Please try again.")
					return
				}
				years, e := repositories.GetAccountingYears(r.Context(), db)
				if e != nil {
					writeError(w, 500, "Could not load accounting years. Please try again.")
					return
				}
				response["plans"], response["venue"], response["availableYears"] = plans, venue, years
			}
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		allowed := eventVenueAccess(r)
		visible := make([]models.LaborEfficiencyTarget, 0, len(targets))
		for _, target := range targets {
			if allowed[target.VenueID] {
				visible = append(visible, target)
			}
		}
		response["targets"] = visible
		writeJSON(w, http.StatusOK, response)
	}
}

// venuesListHandler returns active venues authorized by the venueAccess middleware.
func venuesListHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		venues, err := repositories.GetAllActiveVenues(r.Context(), db)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		allowed := eventVenueAccess(r)
		visible := make([]models.Venue, 0, len(venues))
		for _, venue := range venues {
			if allowed[venue.ID] {
				visible = append(visible, venue)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"venues": visible,
			"count":  len(visible),
		})
	}
}

func accountingPeriodsHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Calendar discovery now belongs to the combined targets response.
		if r.URL.Query().Has("all") {
			writeError(w, http.StatusBadRequest, "all is not supported; use the targets preset/range response")
			return
		}
		year := 2026
		if value := r.URL.Query().Get("year"); value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 1 || parsed > 9999 {
				writeError(w, http.StatusBadRequest, "invalid year")
				return
			}
			year = parsed
		}
		periods, err := repositories.GetAccountingPeriodsByYear(r.Context(), db, year)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if periods == nil {
			periods = []models.AccountingPeriod{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"year": year, "periods": periods})
	}
}

// ---------------------------------------------------------------------------
// Labor goals CSV upload handler
// ---------------------------------------------------------------------------

// laborGoalsUploadHandler handles POST /api/admin/labor-goals/upload.
//
// Accepted CSV columns (case-insensitive header matching):
//
//	Venue, Month, FOH guests per labor hour, BOH guests per labor hour
//
// Optionally a leading "Venue #" / "Venue Number" column is tolerated and
// stored as venue_number for future reference.
func laborGoalsUploadHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}

		log.Printf("[CSV Import: Labor Targets] Received upload request (Content-Type: %s)", r.Header.Get("Content-Type"))

		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		var reader io.Reader

		ct := r.Header.Get("Content-Type")
		switch {
		case strings.HasPrefix(ct, "multipart/form-data"):
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				log.Printf("[CSV Import: Labor Targets ERROR] Multipart parse error: %v", err)
				writeError(w, http.StatusBadRequest, "multipart parse error: "+err.Error())
				return
			}
			defer r.MultipartForm.RemoveAll()
			f, header, err := r.FormFile("file")
			if err != nil {
				log.Printf("[CSV Import: Labor Targets ERROR] Missing 'file' field: %v", err)
				writeError(w, http.StatusBadRequest, "missing 'file' field: "+err.Error())
				return
			}
			defer f.Close()
			log.Printf("[CSV Import: Labor Targets] Uploading file %q (%d bytes)", header.Filename, header.Size)
			reader = f

		case strings.HasPrefix(ct, "application/json"):
			var body struct {
				CSV string `json:"csv"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				log.Printf("[CSV Import: Labor Targets ERROR] JSON parse error: %v", err)
				writeError(w, http.StatusBadRequest, "JSON parse error: "+err.Error())
				return
			}
			log.Printf("[CSV Import: Labor Targets] Parsing pasted CSV (%d bytes)", len(body.CSV))
			reader = strings.NewReader(body.CSV)

		default:
			log.Printf("[CSV Import: Labor Targets] Processing raw CSV body")
			reader = r.Body
		}

		result, err := processLaborGoalsCSV(r.Context(), db, reader)
		if err != nil {
			log.Printf("[CSV Import: Labor Targets ERROR] CSV processing failed: %v", err)
			writeImportError(w, err)
			return
		}

		log.Printf("[CSV Import: Labor Targets SUCCESS] Imported: %d rows, Skipped: %d rows, Warnings/Errors: %d",
			result.Imported, result.Skipped, len(result.Errors))
		for _, warn := range result.Errors {
			log.Printf("  └─ Warning: %s", warn)
		}

		writeJSON(w, http.StatusOK, result)
	}
}

// processLaborGoalsCSV validates the whole file before claiming and inserting one annual import.
func processLaborGoalsCSV(ctx context.Context, db *sql.DB, r io.Reader) (*csvUploadResult, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	cr.FieldsPerRecord = -1 // tolerate variable column counts

	var headers []string
	colIdx := map[string]int{
		"venue": -1, "month": -1,
		"foh": -1, "boh": -1, "venuenum": -1, "region": -1,
	}

	lineNum := 0
	// Scan up to 20 initial rows to locate the real header row, skipping title/metadata banners
	for lineNum < 20 {
		lineNum++
		row, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}

		cleanRow := make([]string, len(row))
		curCol := map[string]int{
			"venue": -1, "month": -1,
			"foh": -1, "boh": -1, "venuenum": -1, "region": -1,
		}
		for i, h := range row {
			clean := strings.ToLower(strings.TrimSpace(h))
			cleanRow[i] = clean
			switch {
			case clean == "venue" || clean == "venue name" || clean == "property" || clean == "property name":
				curCol["venue"] = i
			case clean == "month" || clean == "month (yyyy-mm)" || clean == "period" || clean == "period key":
				curCol["month"] = i
			case strings.HasPrefix(clean, "foh"):
				curCol["foh"] = i
			case strings.HasPrefix(clean, "boh"):
				curCol["boh"] = i
			case clean == "venue #" || clean == "venue number" || clean == "venue#" || clean == "unit" || clean == "unit #":
				curCol["venuenum"] = i
			case clean == "region" || clean == "market" || clean == "area":
				curCol["region"] = i
			}
		}

		if (curCol["venue"] != -1 || curCol["venuenum"] != -1) && curCol["month"] != -1 && curCol["foh"] != -1 && curCol["boh"] != -1 {
			headers = cleanRow
			colIdx = curCol
			break
		}
	}

	if (colIdx["venue"] == -1 && colIdx["venuenum"] == -1) || colIdx["month"] == -1 || colIdx["foh"] == -1 || colIdx["boh"] == -1 {
		return nil, &csvValidationError{[]string{fmt.Sprintf("CSV must have columns: Venue (or Venue #), Month, FOH guests per labor hour, BOH guests per labor hour (got: %v)", strings.Join(headers, ", "))}}
	}

	result := &csvUploadResult{Errors: []string{}}
	var targets []models.LaborEfficiencyTarget
	seen := map[string]bool{}
	venueMonths := map[string]int{}
	var venues []models.Venue
	byName := map[string][]models.Venue{}
	byNumber := map[string][]models.Venue{}
	year := 0
	for {
		if len(result.Errors) >= 100 {
			result.Errors = append(result.Errors, "More errors may exist. Correct these errors and retry.")
			break
		}
		if lineNum >= 10020 {
			result.Errors = append(result.Errors, "CSV exceeds the 10000-row limit")
			break
		}
		lineNum++
		record, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("line %d: malformed CSV: %v", lineNum, err))
			continue
		}
		if emptyCSVRow(record) {
			continue
		}
		get := func(key string) string {
			i := colIdx[key]
			if i < 0 || i >= len(record) {
				return ""
			}
			return strings.TrimSpace(record[i])
		}
		bad := func(message string) {
			result.Errors = append(result.Errors, fmt.Sprintf("line %d: %s", lineNum, message))
		}
		if colIdx["foh"] >= len(record) || colIdx["boh"] >= len(record) {
			bad("missing target cells; retain empty CSV cells for unavailable targets")
			continue
		}
		key := get("month")
		month, e := time.Parse("2006-01", key)
		annual := strings.HasSuffix(key, "-FY")
		if annual {
			month, e = time.Parse("2006", strings.TrimSuffix(key, "-FY"))
		}
		if e != nil || month.Year() < 2000 || month.Year() > 2100 {
			bad("Month must be YYYY-MM (or YYYY-FY for an optional annual reference)")
			continue
		}
		if year == 0 {
			year = month.Year()
		}
		if year != month.Year() {
			bad("upload exactly one year per file")
			continue
		}
		values := []*float64{nil, nil}
		valid := true
		for i, column := range []string{"foh", "boh"} {
			text := get(column)
			if text == "" {
				continue
			}
			value, e := strconv.ParseFloat(text, 64)
			if e != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value >= 10000 || math.Abs(value*100-math.Round(value*100)) > 0.000001 {
				bad(strings.ToUpper(column) + " must be a positive number below 10000 with at most 2 decimal places")
				valid = false
				continue
			}
			values[i] = &value
		}
		if !valid {
			continue
		}
		if get("venue") == "" && get("venuenum") == "" {
			bad("venue name or number is required")
			continue
		}
		if venues == nil {
			venues, e = repositories.GetAllActiveVenues(ctx, db)
			if e != nil {
				return nil, e
			}
			if venues == nil {
				venues = []models.Venue{}
			}
			for _, v := range venues {
				name := strings.ToLower(strings.TrimSpace(v.Name))
				byName[name] = append(byName[name], v)
				number := strings.TrimSpace(v.VenueNumber)
				if number != "" {
					byNumber[number] = append(byNumber[number], v)
				}
			}
		}
		matches := byNumber[get("venuenum")]
		if len(matches) == 0 {
			matches = byName[strings.ToLower(get("venue"))]
		}

		if len(matches) != 1 {
			bad("venue was not found uniquely; correct the venue name/number")
			continue
		}
		venue := matches[0]
		if get("venue") != "" && !strings.EqualFold(strings.TrimSpace(venue.Name), get("venue")) {
			bad("venue number and name identify different venues")
			continue
		}
		if get("venuenum") != "" && venue.VenueNumber != "" && strings.TrimSpace(venue.VenueNumber) != get("venuenum") {
			bad("venue number does not match the existing venue")
			continue
		}
		identity := venue.ID + "/" + key
		if seen[identity] {
			bad("duplicate venue/month")
			continue
		}
		seen[identity] = true
		if !annual {
			venueMonths[venue.ID]++
		}
		number := get("venuenum")
		if number == "" {
			number = venue.VenueNumber
		}
		targets = append(targets, models.LaborEfficiencyTarget{VenueID: venue.ID, VenueNumber: number, Year: year, PeriodKey: key, FOHTarget: values[0], BOHTarget: values[1]})
	}
	for _, t := range targets {
		if venueMonths[t.VenueID] != 12 {
			result.Errors = append(result.Errors, fmt.Sprintf("venue %s must include all 12 months", t.VenueID))
			venueMonths[t.VenueID] = 12
		}
	}
	if len(targets) == 0 && len(result.Errors) == 0 {
		result.Errors = append(result.Errors, "CSV contains no target rows")
	}
	if len(result.Errors) > 0 {
		return result, &csvValidationError{result.Errors}
	}
	if err := repositories.ImportAnnual(ctx, db, "labor_targets", year, targets, nil); err != nil {
		return nil, err
	}
	result.Imported = len(targets)
	return result, nil
}

// ---------------------------------------------------------------------------
// Accounting Periods CSV upload handler
// ---------------------------------------------------------------------------

// accountingPeriodsUploadHandler handles POST /api/admin/accounting-periods/upload.
func accountingPeriodsUploadHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "POST required")
			return
		}

		log.Printf("[CSV Import: Accounting Periods] Received upload request (Content-Type: %s)", r.Header.Get("Content-Type"))

		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		var reader io.Reader

		ct := r.Header.Get("Content-Type")
		switch {
		case strings.HasPrefix(ct, "multipart/form-data"):
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				log.Printf("[CSV Import: Accounting Periods ERROR] Multipart parse error: %v", err)
				writeError(w, http.StatusBadRequest, "multipart parse error: "+err.Error())
				return
			}
			defer r.MultipartForm.RemoveAll()
			f, header, err := r.FormFile("file")
			if err != nil {
				log.Printf("[CSV Import: Accounting Periods ERROR] Missing 'file' field: %v", err)
				writeError(w, http.StatusBadRequest, "missing 'file' field: "+err.Error())
				return
			}
			defer f.Close()
			log.Printf("[CSV Import: Accounting Periods] Uploading file %q (%d bytes)", header.Filename, header.Size)
			reader = f

		case strings.HasPrefix(ct, "application/json"):
			var body struct {
				CSV string `json:"csv"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				log.Printf("[CSV Import: Accounting Periods ERROR] JSON parse error: %v", err)
				writeError(w, http.StatusBadRequest, "JSON parse error: "+err.Error())
				return
			}
			log.Printf("[CSV Import: Accounting Periods] Parsing pasted CSV (%d bytes)", len(body.CSV))
			reader = strings.NewReader(body.CSV)

		default:
			log.Printf("[CSV Import: Accounting Periods] Processing raw CSV body")
			reader = r.Body
		}

		result, err := processAccountingPeriodsCSV(r.Context(), db, reader)
		if err != nil {
			log.Printf("[CSV Import: Accounting Periods ERROR] CSV processing failed: %v", err)
			writeImportError(w, err)
			return
		}

		log.Printf("[CSV Import: Accounting Periods SUCCESS] Imported: %d periods, Skipped: %d periods, Warnings/Errors: %d",
			result.Imported, result.Skipped, len(result.Errors))
		for _, warn := range result.Errors {
			log.Printf("  └─ Warning: %s", warn)
		}

		writeJSON(w, http.StatusOK, result)
	}
}

func parseFlexibleDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	formats := []string{
		"Mon Jan 2, 2006",
		"Mon Jan 02, 2006",
		"Mon Jan _2, 2006",
		"Mon, Jan 2, 2006",
		"Mon, Jan 02, 2006",
		"Monday, Jan 2, 2006",
		"Monday, Jan 02, 2006",
		"Monday, January 2, 2006",
		"Monday, January 02, 2006",
		"Mon Jan 2 2006",
		"Mon Jan 02 2006",
		"2006-01-02",
		"2006-1-2",
		"01/02/2006",
		"1/2/2006",
		"1/02/2006",
		"01/2/2006",
		"2006/01/02",
		"2006/1/2",
		"02-Jan-2006",
		"2-Jan-2006",
		"Jan 2, 2006",
		"Jan 02, 2006",
		"January 2, 2006",
		"January 02, 2006",
		"01-02-2006",
		"1-2-2006",
		"1/2/06",
		"01/02/06",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized date format: %q", s)
}

func processAccountingPeriodsCSV(ctx context.Context, db *sql.DB, r io.Reader) (*csvUploadResult, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	cr.FieldsPerRecord = -1

	var headers []string
	colIdx := map[string]int{
		"year": -1, "periodnum": -1, "periodkey": -1,
		"monthname": -1, "startdate": -1, "enddate": -1,
		"weeks": -1, "days": -1,
	}

	lineNum := 0
	// Scan up to 20 initial rows to locate the real header row, skipping title/metadata banners
	for lineNum < 20 {
		lineNum++
		row, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}

		cleanRow := make([]string, len(row))
		curCol := map[string]int{
			"year": -1, "periodnum": -1, "periodkey": -1,
			"monthname": -1, "startdate": -1, "enddate": -1,
			"weeks": -1, "days": -1,
		}
		for i, h := range row {
			clean := strings.ToLower(strings.TrimSpace(h))
			cleanRow[i] = clean
			switch {
			case clean == "year" || clean == "fiscal year":
				curCol["year"] = i
			case clean == "period number" || clean == "period_number" || clean == "period #" || clean == "period" || clean == "period num":
				curCol["periodnum"] = i
			case clean == "period key" || clean == "period_key" || clean == "periodkey" || clean == "month (yyyy-mm)":
				curCol["periodkey"] = i
			case clean == "month name" || clean == "month_name" || clean == "month":
				curCol["monthname"] = i
			case strings.Contains(clean, "start"):
				curCol["startdate"] = i
			case strings.Contains(clean, "end"):
				curCol["enddate"] = i
			case strings.Contains(clean, "week"):
				curCol["weeks"] = i
			case strings.Contains(clean, "day"):
				curCol["days"] = i
			}
		}

		if curCol["startdate"] != -1 && curCol["enddate"] != -1 {
			headers = cleanRow
			colIdx = curCol
			break
		}
	}

	if colIdx["startdate"] == -1 || colIdx["enddate"] == -1 || colIdx["periodkey"] == -1 {
		return nil, &csvValidationError{[]string{fmt.Sprintf("CSV must contain Start Date, End Date and Period Key columns (got: %v)", strings.Join(headers, ", "))}}
	}

	result := &csvUploadResult{Errors: []string{}}
	var periods []models.AccountingPeriod
	seen := map[string]bool{}
	for {
		if len(result.Errors) >= 100 {
			result.Errors = append(result.Errors, "More errors may exist. Correct these errors and retry.")
			break
		}
		if lineNum >= 10020 {
			result.Errors = append(result.Errors, "CSV exceeds the 10000-row limit")
			break
		}
		lineNum++
		record, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("line %d: malformed CSV: %v", lineNum, err))
			continue
		}
		if emptyCSVRow(record) {
			continue
		}
		get := func(key string) string {
			i := colIdx[key]
			if i < 0 || i >= len(record) {
				return ""
			}
			return strings.TrimSpace(record[i])
		}
		bad := func(message string) {
			result.Errors = append(result.Errors, fmt.Sprintf("line %d: %s", lineNum, message))
		}
		start, e1 := parseFlexibleDate(get("startdate"))
		end, e2 := parseFlexibleDate(get("enddate"))
		if e1 != nil || e2 != nil || !end.After(start) {
			bad("valid Start Date and End Date are required, with end after start")
			continue
		}
		y := start.Year()
		if get("year") != "" {
			var e error
			y, e = strconv.Atoi(get("year"))
			if e != nil {
				bad("invalid year")
				continue
			}
		}
		if y < 2000 || y > 2100 || start.Year() != y || end.Year() != y {
			bad("dates must belong to the specified year (2000–2100)")
			continue
		}

		key := get("periodkey")
		if key == "" {
			bad("Period Key (YYYY-MM) is required")
			continue
		}
		month, e := time.Parse("2006-01", key)
		if e != nil || month.Year() != y {
			bad("Period Key must be YYYY-MM and match Year")
			continue
		}
		num := int(month.Month())
		if text := get("periodnum"); text != "" {
			value, e := strconv.Atoi(text)
			if e != nil || value != num {
				bad("Period Number must match Period Key month (1–12)")
				continue
			}
		}
		name := month.Month().String()
		if text := get("monthname"); text != "" && !strings.EqualFold(text, name) && !strings.EqualFold(text, name[:3]) {
			bad("Month Name must match Period Key")
			continue
		}
		days := int(end.Sub(start).Hours()/24) + 1
		if text := get("days"); text != "" {
			value, e := strconv.Atoi(text)
			if e != nil || value != days {
				bad("Days Count does not match inclusive dates")
				continue
			}
		}
		weeks := math.Round(float64(days)/7*10) / 10
		if text := get("weeks"); text != "" {
			value, e := strconv.ParseFloat(text, 64)
			if e != nil || math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value-weeks) > 0.000001 {
				bad(fmt.Sprintf("Weeks must equal inclusive days / 7 rounded to one decimal (want %.1f)", weeks))
				continue
			}
		}
		if num != 1 && num != 12 && days != 28 && days != 35 {
			bad("interior accounting periods must have 28 or 35 days")
			continue
		}
		// Jan/Dec are clipped to year boundaries: at most six days shorter/longer.
		if days < 22 || days > 41 {
			bad("accounting period must contain 22–41 days at year boundaries")
			continue
		}

		if seen[key] {
			bad("duplicate Period Key")
			continue
		}
		seen[key] = true
		periods = append(periods, models.AccountingPeriod{Year: y, PeriodNumber: num, PeriodKey: key, MonthName: name, StartDate: start.Format("2006-01-02"), EndDate: end.Format("2006-01-02"), WeeksCount: weeks, DaysCount: days})
	}
	sort.Slice(periods, func(i, j int) bool { return periods[i].PeriodKey < periods[j].PeriodKey })
	byYear := map[int][]models.AccountingPeriod{}
	for _, p := range periods {
		byYear[p.Year] = append(byYear[p.Year], p)
	}
	if len(periods) == 0 {
		result.Errors = append(result.Errors, "CSV contains no valid accounting periods")
	}
	years := make([]int, 0, len(byYear))
	for year := range byYear {
		years = append(years, year)
	}
	sort.Ints(years)
	for _, year := range years {
		group := byYear[year]
		if len(group) != 12 {
			result.Errors = append(result.Errors, fmt.Sprintf("%d: accounting calendar must contain all 12 months", year))
			continue
		}
		if group[0].StartDate != fmt.Sprintf("%04d-01-01", year) || group[11].EndDate != fmt.Sprintf("%04d-12-31", year) {
			result.Errors = append(result.Errors, fmt.Sprintf("%d: accounting year must cover January 1 through December 31", year))
		}
		for i, p := range group {
			if p.PeriodNumber != i+1 {
				result.Errors = append(result.Errors, fmt.Sprintf("%d: include January through December exactly once", year))
			}
			if i > 0 {
				prev, _ := time.Parse("2006-01-02", group[i-1].EndDate)
				if prev.AddDate(0, 0, 1).Format("2006-01-02") != p.StartDate {
					result.Errors = append(result.Errors, fmt.Sprintf("%d: accounting dates must be consecutive without gaps or overlaps", year))
				}
			}
			start, _ := time.Parse("2006-01-02", p.StartDate)
			end, _ := time.Parse("2006-01-02", p.EndDate)
			if (i > 0 && start.Weekday() != time.Monday) || (i < 11 && end.Weekday() != time.Sunday) {
				result.Errors = append(result.Errors, fmt.Sprintf("%s: periods must start Monday and end Sunday except at year boundaries", p.PeriodKey))
			}
		}
	}

	if len(result.Errors) > 0 {
		return result, &csvValidationError{result.Errors}
	}
	if err := repositories.ImportAnnual(ctx, db, "accounting_periods", 0, nil, periods); err != nil {
		return nil, err
	}
	result.Imported = len(periods)
	return result, nil
}

type csvValidationError struct{ messages []string }

func (e *csvValidationError) Error() string {
	return "Upload rejected. No data was saved. Correct the CSV and retry."
}
func emptyCSVRow(record []string) bool {
	for _, v := range record {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}
func writeImportError(w http.ResponseWriter, err error) {
	var validation *csvValidationError
	if errors.As(err, &validation) {
		writeJSON(w, 422, map[string]any{"error": err.Error(), "errors": validation.messages, "imported": 0})
		return
	}
	if errors.Is(err, repositories.ErrYearImported) {
		writeError(w, 409, err.Error())
		return
	}
	if errors.Is(err, repositories.ErrImportBusy) {
		writeError(w, 409, err.Error())
		return
	}
	log.Printf("[CSV Import] failed: %v", err)
	writeError(w, 500, "Import could not be completed. No data was saved. Please try again.")
}

// Monthly keys are compared only after strict parsing; requests are bounded to
// ten years so a custom view cannot request an unbounded target history.
func validMonthlyRange(from, through string) bool {
	start, err := time.Parse("2006-01", from)
	if err != nil || start.Year() < 1 || start.Format("2006-01") != from {
		return false
	}
	end, err := time.Parse("2006-01", through)
	if err != nil || end.Year() < 1 || end.Format("2006-01") != through {
		return false
	}
	months := (end.Year()-start.Year())*12 + int(end.Month()) - int(start.Month())
	return months >= 0 && months < 120
}
