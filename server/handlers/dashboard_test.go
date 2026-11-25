package handlers

import (
	"reflect"
	"testing"
	"time"
)

func TestVulnerabilityTrendCutoff(t *testing.T) {
	tests := []struct {
		name     string
		now      time.Time
		wantQ    int
		wantDate string
	}{
		{name: "第四季度跨年", now: time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC), wantQ: 2026*4 + 4 - 7, wantDate: "2025-01-01"},
		{name: "第一季度跨年", now: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), wantQ: 2026*4 + 1 - 7, wantDate: "2024-04-01"},
		{name: "第三季度", now: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), wantQ: 2026*4 + 3 - 7, wantDate: "2024-10-01"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotQ, gotDate := vulnerabilityTrendCutoff(tt.now)
			if gotQ != tt.wantQ || gotDate != tt.wantDate {
				t.Fatalf("cutoff = (%d, %q), want (%d, %q)", gotQ, gotDate, tt.wantQ, tt.wantDate)
			}
		})
	}
}

func TestSortVulnerabilityTrends(t *testing.T) {
	items := []VulnTrendItem{
		{Year: 2026, Quarter: 1, PeriodType: "quarterly", PeriodLabel: "2026 Q1"},
		{Year: 2026, Month: 1, PeriodType: "monthly", PeriodLabel: "2026 1月"},
		{Year: 2025, Month: 12, PeriodType: "monthly", PeriodLabel: "2025 12月"},
		{Year: 2025, Quarter: 4, PeriodType: "quarterly", PeriodLabel: "2025 Q4"},
		{Year: 2026, Month: 3, PeriodType: "monthly", PeriodLabel: "2026 3月"},
	}
	sortVulnerabilityTrends(items)

	got := make([]string, len(items))
	for i := range items {
		got[i] = items[i].PeriodLabel
	}
	want := []string{"2025 12月", "2025 Q4", "2026 1月", "2026 3月", "2026 Q1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}
