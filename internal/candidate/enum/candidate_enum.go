package enum

// CandidateGender enumerates valid gender values.
type CandidateGender string

const (
	GenderMale   CandidateGender = "male"
	GenderFemale CandidateGender = "female"
	GenderOther  CandidateGender = "other"
)

// Valid reports whether g is a recognised CandidateGender.
func (g CandidateGender) Valid() bool {
	switch g {
	case GenderMale, GenderFemale, GenderOther:
		return true
	}
	return false
}

// String returns the string representation.
func (g CandidateGender) String() string { return string(g) }

// DocumentType enumerates identity document kinds.
type DocumentType string

const (
	DocumentTypeCCCD      DocumentType = "cccd"
	DocumentTypePassport  DocumentType = "passport"
	DocumentTypeBirthCert DocumentType = "birth_certificate"
)

// Valid reports whether d is a recognised DocumentType.
func (d DocumentType) Valid() bool {
	return d == DocumentTypeCCCD || d == DocumentTypePassport || d == DocumentTypeBirthCert
}

// String returns the string representation.
func (d DocumentType) String() string { return string(d) }

// DocumentVerificationStatus enumerates document review outcomes.
type DocumentVerificationStatus string

const (
	DocVerificationPending  DocumentVerificationStatus = "pending"
	DocVerificationVerified DocumentVerificationStatus = "verified"
	DocVerificationRejected DocumentVerificationStatus = "rejected"
)

// Valid reports whether s is a recognised DocumentVerificationStatus.
func (s DocumentVerificationStatus) Valid() bool {
	switch s {
	case DocVerificationPending, DocVerificationVerified, DocVerificationRejected:
		return true
	}
	return false
}

// String returns the string representation.
func (s DocumentVerificationStatus) String() string { return string(s) }

// GuardianRelationship enumerates legal relationships between a guardian and an under-14 candidate.
type GuardianRelationship string

const (
	GuardianRelationshipFather        GuardianRelationship = "father"
	GuardianRelationshipMother        GuardianRelationship = "mother"
	GuardianRelationshipLegalGuardian GuardianRelationship = "legal_guardian"
)

// Valid reports whether r is a recognised GuardianRelationship.
func (r GuardianRelationship) Valid() bool {
	switch r {
	case GuardianRelationshipFather, GuardianRelationshipMother, GuardianRelationshipLegalGuardian:
		return true
	}
	return false
}

// String returns the string representation.
func (r GuardianRelationship) String() string { return string(r) }

// LabelVN returns the Vietnamese label for display in rosters and admin UI.
func (r GuardianRelationship) LabelVN() string {
	switch r {
	case GuardianRelationshipFather:
		return "Cha ruột"
	case GuardianRelationshipMother:
		return "Mẹ ruột"
	case GuardianRelationshipLegalGuardian:
		return "Người giám hộ hợp pháp"
	default:
		return string(r)
	}
}
