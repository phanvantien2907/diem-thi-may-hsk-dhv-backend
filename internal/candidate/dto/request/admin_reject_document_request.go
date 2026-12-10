package request

// AdminRejectDocumentRequestDTO is the payload for POST /admin/candidates/:id/reject.
type AdminRejectDocumentRequestDTO struct {
	Reason  string `json:"reason" validate:"required,max=500"`
	Version int    `json:"version" binding:"required,min=1" validate:"required,min=1"`
}
