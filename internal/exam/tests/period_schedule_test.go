package tests

import (
	"testing"
	"time"

	"github.com/hskvinh/backend/internal/exam"
)

// Suy ra mã đợt (dd-mm-yyyy) + ngày thi từ tên đợt thi.
func TestDerivePeriodScheduleFromName(t *testing.T) {
	cases := []struct {
		name     string
		wantCode string
		wantDate string // yyyy-mm-dd, "" = không suy ra được
	}{
		{"Đợt thi HSK ngày 09/01/2027", "09-01-2027", "2027-01-09"},
		{"Đợt thi HSK 09-01-2027", "09-01-2027", "2027-01-09"},
		{"HSK 9.1.2027", "09-01-2027", "2027-01-09"},
		{"HSK-2027-01-09", "09-01-2027", "2027-01-09"},
		{"Đợt thi HSK tháng 3", "", ""},
		{"HSK 31/02/2027", "", ""},
		{"HSK 09/13/2027", "", ""},
		{"", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, date := exam.DerivePeriodScheduleFromName(tc.name)
			if code != tc.wantCode {
				t.Fatalf("code = %q, want %q", code, tc.wantCode)
			}
			if tc.wantDate == "" {
				if date != nil {
					t.Fatalf("expected nil date, got %v", date)
				}
				return
			}
			if date == nil {
				t.Fatalf("expected date %s, got nil", tc.wantDate)
			}
			if got := date.Format("2006-01-02"); got != tc.wantDate {
				t.Fatalf("date = %s, want %s", got, tc.wantDate)
			}
		})
	}
}

func TestDefaultPeriodCode(t *testing.T) {
	got := exam.DefaultPeriodCode(time.Date(2027, time.January, 9, 0, 0, 0, 0, time.UTC))
	if got != "HSK-2027-01" {
		t.Fatalf("DefaultPeriodCode = %q, want HSK-2027-01", got)
	}
}
