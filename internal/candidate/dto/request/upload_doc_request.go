package request

// GuardianInfoRequestDTO carries legal guardian details required when a candidate
// under 14 years old submits doc_type = "birth_certificate".
type GuardianInfoRequestDTO struct {
	FullName            string `json:"full_name"             validate:"required,max=150"`
	Relationship        string `json:"relationship"          validate:"required,oneof=father mother legal_guardian"`
	IDNumber            string `json:"id_number"             validate:"required,cccd_or_cmnd"`
	Phone               string `json:"phone"                 validate:"required,max=20"`
	Email               string `json:"email"                 validate:"omitempty,email,max=150"`
	FrontImageURL       string `json:"front_image_url"       validate:"required,url"`
	BackImageURL        string `json:"back_image_url"        validate:"required,url"`
	AuthorizationDocURL string `json:"authorization_doc_url" validate:"omitempty,url"`
	Version             *int   `json:"version"               validate:"omitempty,min=1"`
}

// UploadDocumentRequestDTO is the payload for POST /candidates/:id/documents.
type UploadDocumentRequestDTO struct {
	DocType          string                  `json:"doc_type"       validate:"required,oneof=cccd passport birth_certificate"`
	DocNumber        string                  `json:"doc_number"     validate:"required,max=30"`
	IssueDate        string                  `json:"issue_date"     validate:"required"` // YYYY-MM-DD
	IssuePlace       string                  `json:"issue_place"    validate:"required,max=150"`
	FrontImageURL    string                  `json:"front_image_url"    validate:"required,url"`
	BackImageURL     string                  `json:"back_image_url"     validate:"omitempty,url"`
	PortraitImageURL string                  `json:"portrait_image_url" validate:"required,url"`
	WardID           *int64                  `json:"ward_id"        validate:"omitempty,min=1"`
	AddressDetail    string                  `json:"address_detail" validate:"omitempty,max=255"`
	Guardian         *GuardianInfoRequestDTO `json:"guardian"       validate:"omitempty"`
	Version          *int                    `json:"version"        validate:"omitempty,min=1"`
}
