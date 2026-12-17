package candidate

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hskvinh/backend/internal/candidate/dto/request"
	"github.com/hskvinh/backend/internal/candidate/enum"
	"github.com/hskvinh/backend/internal/utils"
)

// IdentityLawAgeThreshold is the statutory age (14 years old) under Article 19
// of Vietnam Identity Law 2023 (Luật Căn cước 2023, effective 01/07/2024):
//   - >= 14 years old: mandatory CCCD/CMND or Passport.
//   - <  14 years old: optional CCCD; may use birth_certificate + mandatory Guardian.
const IdentityLawAgeThreshold = 14

var vietnamLocation = loadVietnamLocation()

func loadVietnamLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		return time.FixedZone("ICT", 7*3600)
	}
	return loc
}

// NowVietnam returns the current calendar date/time in Vietnam timezone (UTC+7).
func NowVietnam() time.Time {
	return time.Now().In(vietnamLocation)
}

// CalculateAgeOnDate returns the exact completed age in years on refDate using
// calendar dates (ignoring time-of-day) and handling leap-day birthdays (Feb 29)
// accurately: a person born on Feb 29 reaches their birthday on Feb 28/Mar 1
// (specifically, on non-leap years they have completed the year once March 1 arrives).
func CalculateAgeOnDate(dob, refDate time.Time) int {
	ref := refDate.In(vietnamLocation)
	dYear, dMonth, dDay := dob.Year(), dob.Month(), dob.Day()
	rYear, rMonth, rDay := ref.Year(), ref.Month(), ref.Day()

	age := rYear - dYear
	if rMonth < dMonth || (rMonth == dMonth && rDay < dDay) {
		age--
	}
	return age
}

// IsUnder14OnDate reports whether a candidate born on dob is strictly under 14 years old on refDate.
func IsUnder14OnDate(dob, refDate time.Time) bool {
	return CalculateAgeOnDate(dob, refDate) < IdentityLawAgeThreshold
}

// GuardianPolicyError represents a statutory/business rule violation under
// Article 19 of Vietnam Identity Law 2023 (mapped to HTTP 400 Bad Request).
type GuardianPolicyError struct {
	Message string
}

func (e *GuardianPolicyError) Error() string { return e.Message }

// GuardianMinAge is the statutory minimum age (18) for a legal guardian.
const GuardianMinAge = 18

// ExtractBirthYearFromCCCD12 decodes the 4-digit birth year from a valid 12-digit
// Vietnamese CCCD number:
//   - index 3: century + gender digit (0/1=1900, 2/3=2000, 4/5=2100, 6/7=2200, 8/9=2300)
//   - index 4..5: 2-digit birth year (YY)
func ExtractBirthYearFromCCCD12(cccd string) (int, bool) {
	clean := strings.TrimSpace(cccd)
	if len(clean) != 12 || !utils.RegexDigitsOnly.MatchString(clean) {
		return 0, false
	}
	centuryDigit := int(clean[3] - '0')
	yy, err := strconv.Atoi(clean[4:6])
	if err != nil {
		return 0, false
	}
	centuryBase := 1900 + (centuryDigit/2)*100
	return centuryBase + yy, true
}

// CheckGuardianAgeFromID validates that a guardian holds a valid 12-digit CCCD and is at least 18 years old:
//   - 9-digit legacy CMND -> rejected with *GuardianPolicyError ("Giấy tờ này không còn hiệu lực.").
//   - 12-digit CCCD:
//     * refYear - birthYear < 18  -> definitely under 18, rejected with *GuardianPolicyError.
//     * refYear - birthYear == 18 -> borderline year (month/day unknown), allowed with manualCheckRequired=true.
//     * refYear - birthYear > 18  -> definitely >= 18, allowed with manualCheckRequired=false.
func CheckGuardianAgeFromID(idNumber string, refDate time.Time) (bool, error) {
	clean := strings.TrimSpace(idNumber)
	if utils.IsLegacyCMND9(clean) {
		return false, &GuardianPolicyError{
			Message: utils.MsgDocumentExpired,
		}
	}
	if !utils.IsValidCCCD12(clean) {
		return false, &GuardianPolicyError{
			Message: "Số CCCD/Căn cước của Người giám hộ phải gồm đúng 12 chữ số",
		}
	}
	birthYear, ok := ExtractBirthYearFromCCCD12(clean)
	if !ok {
		return true, nil
	}
	refYear := refDate.In(vietnamLocation).Year()
	yearDiff := refYear - birthYear
	if yearDiff < GuardianMinAge {
		return false, &GuardianPolicyError{
			Message: fmt.Sprintf(
				"Người giám hộ phải từ đủ 18 tuổi trở lên (CCCD 12 số cho thấy năm sinh %d, chưa đủ 18 tuổi)",
				birthYear,
			),
		}
	}
	if yearDiff == GuardianMinAge {
		return true, nil
	}
	return false, nil
}

// ValidateBirthCertificateEligibility enforces Article 19, Luật Căn cước 2023:
//   - Candidate >= 14 years old on refDate MUST NOT use birth_certificate.
//   - Candidate < 14 years old using birth_certificate MUST provide complete Guardian info + 2-sided CCCD
//     (+ authorization document when relationship == legal_guardian), and Guardian must be >= 18 years old.
func ValidateBirthCertificateEligibility(dob, refDate time.Time, guardian *request.GuardianInfoRequestDTO) error {
	if !IsUnder14OnDate(dob, refDate) {
		return &GuardianPolicyError{
			Message: "Thí sinh từ đủ 14 tuổi trở lên bắt buộc sử dụng CCCD/CMND hoặc Hộ chiếu theo Điều 19 Luật Căn cước 2023, không được dùng Giấy khai sinh",
		}
	}
	if guardian == nil {
		return &GuardianPolicyError{
			Message: "Thí sinh dưới 14 tuổi nộp Giấy khai sinh bắt buộc phải cung cấp đầy đủ thông tin và ảnh CCCD của Người giám hộ",
		}
	}
	if strings.TrimSpace(guardian.FullName) == "" {
		return &GuardianPolicyError{Message: "Vui lòng nhập họ và tên Người giám hộ"}
	}
	rel := enum.GuardianRelationship(strings.TrimSpace(guardian.Relationship))
	if !rel.Valid() {
		return &GuardianPolicyError{Message: "Quan hệ Người giám hộ không hợp lệ (chỉ chấp nhận: father, mother, legal_guardian)"}
	}
	idNum := strings.TrimSpace(guardian.IDNumber)
	if _, err := CheckGuardianAgeFromID(idNum, refDate); err != nil {
		return err
	}
	if strings.TrimSpace(guardian.Phone) == "" {
		return &GuardianPolicyError{Message: "Vui lòng nhập số điện thoại liên hệ của Người giám hộ"}
	}
	if strings.TrimSpace(guardian.FrontImageURL) == "" || strings.TrimSpace(guardian.BackImageURL) == "" {
		return &GuardianPolicyError{Message: "Bắt buộc tải lên đầy đủ ảnh mặt trước và mặt sau CCCD của Người giám hộ"}
	}
	if rel == enum.GuardianRelationshipLegalGuardian && strings.TrimSpace(guardian.AuthorizationDocURL) == "" {
		return &GuardianPolicyError{Message: "Trường hợp Người giám hộ hợp pháp (không phải Cha/Mẹ) bắt buộc tải lên ảnh Giấy xác nhận giám hộ / ủy quyền hợp pháp"}
	}
	return nil
}

// Unused fmt guard: keep import clean if needed
var _ = fmt.Sprintf
