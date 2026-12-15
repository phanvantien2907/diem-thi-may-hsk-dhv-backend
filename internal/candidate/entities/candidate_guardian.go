package entities

import (
	"time"

	"github.com/hskvinh/backend/internal/candidate/enum"
)

// CandidateGuardianEntity mirrors the candidate_guardians table 1:1.
type CandidateGuardianEntity struct {
	GuardianID                  int64
	GuardianCandidateID         int64
	GuardianFullName            string
	GuardianRelationship        enum.GuardianRelationship
	GuardianIDNumber            string
	GuardianPhone               string
	GuardianEmail               *string
	GuardianFrontImageURL       string
	GuardianBackImageURL        string
	GuardianAuthorizationDocURL *string
	GuardianIsDeleted           bool
	GuardianDeletedAt           *time.Time
	GuardianCreatedAt           time.Time
	GuardianUpdatedAt           time.Time
	Version                     int
}

// GuardianInput carries validated guardian information from UploadDocumentRequestDTO.
type GuardianInput struct {
	FullName            string
	Relationship        enum.GuardianRelationship
	IDNumber            string
	Phone               string
	Email               *string
	FrontImageURL       string
	BackImageURL        string
	AuthorizationDocURL *string
	Version             *int
}
