package response

// GuardianResponseDTO is the candidate-facing guardian representation.
type GuardianResponseDTO struct {
	ID                  int64   `json:"id"`
	CandidateID         int64   `json:"candidate_id"`
	FullName            string  `json:"full_name"`
	Relationship        string  `json:"relationship"`
	IDNumber            string  `json:"id_number"`
	Phone               string  `json:"phone"`
	Email               *string `json:"email,omitempty"`
	FrontImageURL       string  `json:"front_image_url"`
	BackImageURL        string  `json:"back_image_url"`
	AuthorizationDocURL *string `json:"authorization_doc_url,omitempty"`
	Version             int     `json:"version"`
}

// AdminGuardianResponseDTO is the admin-facing guardian view protected by Zero-Trust PII Gateway.
type AdminGuardianResponseDTO struct {
	ID                  int64   `json:"id"`
	CandidateID         int64   `json:"candidate_id"`
	FullName            string  `json:"full_name"`
	Relationship        string  `json:"relationship"`
	IDNumber            string  `json:"id_number"`
	Phone               string  `json:"phone"`
	Email               *string `json:"email,omitempty"`
	FrontImageURL       string  `json:"front_image_url"`
	BackImageURL        string  `json:"back_image_url"`
	AuthorizationDocURL *string `json:"authorization_doc_url,omitempty"`
	HasFrontImage          bool    `json:"has_front_image"`
	HasBackImage           bool    `json:"has_back_image"`
	HasAuthorizationDoc    bool    `json:"has_authorization_doc"`
	PiiLocked              bool    `json:"pii_locked"`
	AgeManualCheckRequired bool    `json:"age_manual_check_required"`
	Version                int     `json:"version"`
}
