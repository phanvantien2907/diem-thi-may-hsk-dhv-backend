package exam

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

var (
	// 09/01/2027, 9-1-2027, 9.1.2027 (tên đợt thi thường ghi ngày kiểu Việt Nam).
	periodNameDateRE = regexp.MustCompile(`(?:^|\D)(\d{1,2})\s*[/\-.]\s*(\d{1,2})\s*[/\-.]\s*(\d{4})(?:\D|$)`)
	// 2027-01-09 (ISO) — kiểm tra trước để không bị hiểu nhầm thành dd/mm.
	periodNameISODateRE = regexp.MustCompile(`(?:^|\D)(\d{4})-(\d{2})-(\d{2})(?:\D|$)`)
)

// DerivePeriodScheduleFromName extracts the exam date written in the period name and returns
// the canonical period code (`dd-mm-yyyy`) plus the date. Empty string / nil when the name
// contains no valid date.
//
// Examples:
//
//	"Đợt thi HSK ngày 09/01/2027" -> "09-01-2027", 2027-01-09
//	"HSK 2027-01-09"             -> "09-01-2027", 2027-01-09
//	"Đợt thi HSK tháng 3"        -> "", nil
func DerivePeriodScheduleFromName(name string) (string, *time.Time) {
	if date := matchPeriodDate(periodNameISODateRE, name, 1, 2, 3); date != nil {
		return date.Format("02-01-2006"), date
	}
	if date := matchPeriodDate(periodNameDateRE, name, 3, 2, 1); date != nil {
		return date.Format("02-01-2006"), date
	}
	return "", nil
}

func matchPeriodDate(re *regexp.Regexp, text string, yearIdx, monthIdx, dayIdx int) *time.Time {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	year, err1 := strconv.Atoi(m[yearIdx])
	month, err2 := strconv.Atoi(m[monthIdx])
	day, err3 := strconv.Atoi(m[dayIdx])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil
	}
	if year < 1900 || year > 2200 || month < 1 || month > 12 || day < 1 || day > 31 {
		return nil
	}
	date := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	// Reject rolled-over dates such as 31/02/2027.
	if date.Year() != year || int(date.Month()) != month || date.Day() != day {
		return nil
	}
	return &date
}

// DefaultPeriodCode returns the legacy fallback code used when neither the request nor the
// period name carries a usable date.
func DefaultPeriodCode(now time.Time) string {
	return fmt.Sprintf("HSK-%d-%02d", now.Year(), int(now.Month()))
}
