-- A committed row is the durable claim for one immutable annual import.
CREATE TABLE annual_imports (
    import_type TEXT NOT NULL CHECK (import_type IN ('labor_targets', 'accounting_periods')),
    year INTEGER NOT NULL CHECK (year BETWEEN 2000 AND 2100),
    row_count INTEGER NOT NULL CHECK (row_count > 0),
    imported_by TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (import_type, year)
);
-- Protect existing data without overwriting or guessing how to complete it.
INSERT INTO annual_imports(import_type,year,row_count)
SELECT 'labor_targets',year,count(*) FROM labor_efficiency_targets GROUP BY year;
INSERT INTO annual_imports(import_type,year,row_count)
SELECT 'accounting_periods',year,count(*) FROM accounting_periods GROUP BY year;

CREATE INDEX ix_labor_efficiency_year ON labor_efficiency_targets(year);
