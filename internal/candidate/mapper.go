package candidate

import (
	"strings"

	"github.com/hskvinh/backend/internal/candidate/dto/response"
	"github.com/hskvinh/backend/internal/candidate/entities"
	"github.com/hskvinh/backend/internal/utils"
)

// MaskPII masks a sensitive identifier (CCCD, Passport, or Phone number) in accordance
// with Decree 13/2023/ND-CP, preserving at most the first 3 and last 3 characters (e.g., "040***060").
func MaskPII(raw string) string {
	return utils.MaskPII(raw)
}

// MaskDocumentNumber masks a Citizen ID (CCCD) or Passport number for list endpoints (e.g., "040***060").
func MaskDocumentNumber(docNumber string) string {
	return utils.MaskDocumentNumber(docNumber)
}

// MaskPhoneNumber masks a phone number for list endpoints (e.g., "090***567").
func MaskPhoneNumber(phone string) string {
	return utils.MaskPhoneNumber(phone)
}

// ToCandidateResponseDTO maps a CandidateEntity to its public DTO.
func ToCandidateResponseDTO(e entities.CandidateEntity) response.CandidateResponseDTO {
	return response.CandidateResponseDTO{
		ID:                e.CandidateID,
		AccountID:         e.CandidateAccountID,
		FullName:          e.CandidateFullName,
		FullNameCN:        e.CandidateFullNameCN,
		DOB:               e.CandidateDOB,
		Gender:            string(e.CandidateGender),
		Ethnicity:         e.CandidateEthnicity,
		Religion:          e.CandidateReligion,
		Birthplace:        e.CandidateBirthplace,
		Nationality:       e.CandidateNationality,
		MotherTongue:      e.CandidateMotherTongue,
		ChineseStudyYears: e.CandidateChineseStudyYears,
		IsUnder14:         IsUnder14OnDate(e.CandidateDOB, NowVietnam()),
		Version:           e.Version,
	}
}

// ToAdminCandidateResponseDTO maps a CandidateEntity to the admin full-view DTO (without document).
func ToAdminCandidateResponseDTO(e entities.CandidateEntity) response.AdminCandidateResponseDTO {
	return response.AdminCandidateResponseDTO{
		ID:                e.CandidateID,
		AccountID:         e.CandidateAccountID,
		FullName:          e.CandidateFullName,
		FullNameCN:        e.CandidateFullNameCN,
		DOB:               e.CandidateDOB,
		Gender:            string(e.CandidateGender),
		Ethnicity:         e.CandidateEthnicity,
		Religion:          e.CandidateReligion,
		Birthplace:        e.CandidateBirthplace,
		Nationality:       e.CandidateNationality,
		MotherTongue:      e.CandidateMotherTongue,
		ChineseStudyYears: e.CandidateChineseStudyYears,
		IsUnder14:         IsUnder14OnDate(e.CandidateDOB, NowVietnam()),
		Version:           e.Version,
	}
}

func ToAdminDocumentResponseDTO(e entities.CandidateDocumentEntity) response.AdminDocumentResponseDTO {
	hasFront := strings.TrimSpace(e.CandidateDocumentFrontImageURL) != ""
	hasBack := e.CandidateDocumentBackImageURL != nil && strings.TrimSpace(*e.CandidateDocumentBackImageURL) != ""
	hasPortrait := strings.TrimSpace(e.CandidateDocumentPortraitImageURL) != ""
	return response.AdminDocumentResponseDTO{
		ID: e.CandidateDocumentID, CandidateID: e.CandidateDocumentCandidateID,
		DocType: string(e.CandidateDocumentType), DocNumber: e.CandidateDocumentNumber,
		IssueDate: e.CandidateDocumentIssueDate, IssuePlace: e.CandidateDocumentIssuePlace,
		FrontImageURL: e.CandidateDocumentFrontImageURL, BackImageURL: e.CandidateDocumentBackImageURL,
		PortraitImageURL:   e.CandidateDocumentPortraitImageURL,
		HasFrontImage:      hasFront,
		HasBackImage:       hasBack,
		HasPortraitImage:   hasPortrait,
		PiiLocked:          false,
		VerificationStatus: string(e.CandidateDocumentVerificationStatus),
		RejectionReason:    e.CandidateDocumentRejectionReason,
		WardID:             e.CandidateDocumentWardID, ProvinceID: e.CandidateDocumentProvinceID,
		AddressDetail: e.CandidateDocumentAddressDetail,
		Version:       e.Version,
	}
}

// ToAdminMaskedDocumentResponseDTO maps a CandidateDocumentEntity for list endpoints with DocNumber masked
// and raw PII image URLs withheld until the admin unlocks the Zero-Trust 6-Digit PIN Gateway (Decree 13/2023).
func ToAdminMaskedDocumentResponseDTO(e entities.CandidateDocumentEntity) response.AdminDocumentResponseDTO {
	dto := ToAdminDocumentResponseDTO(e)
	dto.DocNumber = MaskDocumentNumber(dto.DocNumber)
	dto.FrontImageURL = ""
	dto.BackImageURL = nil
	dto.PortraitImageURL = ""
	dto.PiiLocked = true
	return dto
}

// ToDocumentResponseDTO maps a CandidateDocumentEntity to its public DTO.
func ToDocumentResponseDTO(e entities.CandidateDocumentEntity) response.DocumentResponseDTO {
	return response.DocumentResponseDTO{
		ID:                 e.CandidateDocumentID,
		CandidateID:        e.CandidateDocumentCandidateID,
		DocType:            string(e.CandidateDocumentType),
		DocNumber:          e.CandidateDocumentNumber,
		IssueDate:          e.CandidateDocumentIssueDate,
		IssuePlace:         e.CandidateDocumentIssuePlace,
		FrontImageURL:      e.CandidateDocumentFrontImageURL,
		BackImageURL:       e.CandidateDocumentBackImageURL,
		PortraitImageURL:   e.CandidateDocumentPortraitImageURL,
		VerificationStatus: string(e.CandidateDocumentVerificationStatus),
		RejectionReason:    e.CandidateDocumentRejectionReason,
		WardID:             e.CandidateDocumentWardID,
		ProvinceID:         e.CandidateDocumentProvinceID,
		AddressDetail:      e.CandidateDocumentAddressDetail,
		Version:            e.Version,
	}
}

// ToDocumentResponseDTOList maps a slice of CandidateDocumentEntity to a slice of DocumentResponseDTO.
func ToDocumentResponseDTOList(entities []entities.CandidateDocumentEntity) []response.DocumentResponseDTO {
	dtos := make([]response.DocumentResponseDTO, len(entities))
	for i, e := range entities {
		dtos[i] = ToDocumentResponseDTO(e)
	}
	return dtos
}

// ToPortraitValidationResponseDTO maps PortraitValidationResult to its response DTO.
func ToPortraitValidationResponseDTO(res *PortraitValidationResult) response.PortraitValidationResponseDTO {
	if res == nil {
		return response.PortraitValidationResponseDTO{Valid: true, Reasons: []string{}}
	}
	reasons := res.Reasons
	if reasons == nil {
		reasons = []string{}
	}
	return response.PortraitValidationResponseDTO{
		Valid:             res.Valid,
		HasFace:           res.HasFace,
		HasGlasses:        res.HasGlasses,
		IsWhiteBackground: res.IsWhiteBackground,
		IsBlurred:         res.IsBlurred,
		IsTooDark:         res.IsTooDark,
		Brightness:        res.Brightness,
		Reasons:           reasons,
		RejectionReason:   res.RejectionReason,
	}
}

// ToGuardianResponseDTO maps a CandidateGuardianEntity to its candidate-facing DTO.
func ToGuardianResponseDTO(e entities.CandidateGuardianEntity) response.GuardianResponseDTO {
	return response.GuardianResponseDTO{
		ID:                  e.GuardianID,
		CandidateID:         e.GuardianCandidateID,
		FullName:            e.GuardianFullName,
		Relationship:        string(e.GuardianRelationship),
		IDNumber:            e.GuardianIDNumber,
		Phone:               e.GuardianPhone,
		Email:               e.GuardianEmail,
		FrontImageURL:       e.GuardianFrontImageURL,
		BackImageURL:        e.GuardianBackImageURL,
		AuthorizationDocURL: e.GuardianAuthorizationDocURL,
		Version:             e.Version,
	}
}

// ToAdminGuardianResponseDTO maps a CandidateGuardianEntity to its unlocked admin DTO.
func ToAdminGuardianResponseDTO(e entities.CandidateGuardianEntity) response.AdminGuardianResponseDTO {
	hasFront := strings.TrimSpace(e.GuardianFrontImageURL) != ""
	hasBack := strings.TrimSpace(e.GuardianBackImageURL) != ""
	hasAuthDoc := e.GuardianAuthorizationDocURL != nil && strings.TrimSpace(*e.GuardianAuthorizationDocURL) != ""
	manualAgeCheck, _ := CheckGuardianAgeFromID(e.GuardianIDNumber, NowVietnam())
	return response.AdminGuardianResponseDTO{
		ID:                     e.GuardianID,
		CandidateID:            e.GuardianCandidateID,
		FullName:               e.GuardianFullName,
		Relationship:           string(e.GuardianRelationship),
		IDNumber:               e.GuardianIDNumber,
		Phone:                  e.GuardianPhone,
		Email:                  e.GuardianEmail,
		FrontImageURL:          e.GuardianFrontImageURL,
		BackImageURL:           e.GuardianBackImageURL,
		AuthorizationDocURL:    e.GuardianAuthorizationDocURL,
		HasFrontImage:          hasFront,
		HasBackImage:           hasBack,
		HasAuthorizationDoc:    hasAuthDoc,
		PiiLocked:              false,
		AgeManualCheckRequired: manualAgeCheck,
		Version:                e.Version,
	}
}

// ToAdminMaskedGuardianResponseDTO masks guardian ID number, phone, and withholds all
// guardian image URLs until the admin unlocks the Zero-Trust 6-Digit PII PIN Gateway.
func ToAdminMaskedGuardianResponseDTO(e entities.CandidateGuardianEntity) response.AdminGuardianResponseDTO {
	dto := ToAdminGuardianResponseDTO(e)
	dto.IDNumber = MaskDocumentNumber(dto.IDNumber)
	dto.Phone = MaskPhoneNumber(dto.Phone)
	dto.FrontImageURL = ""
	dto.BackImageURL = ""
	dto.AuthorizationDocURL = nil
	dto.PiiLocked = true
	return dto
}

