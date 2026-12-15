package response

import "time"

// ExamPeriodResponseDTO is the public exam period representation.
// `status` is always the effective, time-derived status; `stored_status` keeps the
// persisted column for display/debugging only.
type ExamPeriodResponseDTO struct {
	ID                   int64                    `json:"id"`
	Name                 string                   `json:"name"`
	Code                 string                   `json:"code"`
	Description          *string                  `json:"description,omitempty"`
	Instructions         *string                  `json:"instructions,omitempty"`
	StartDate            *string                  `json:"start_date,omitempty"`
	EndDate              *string                  `json:"end_date,omitempty"`
	OriginalDate         *string                  `json:"original_date,omitempty"`
	RescheduleCount      int                      `json:"reschedule_count"`
	RegistrationStart    *time.Time               `json:"registration_start,omitempty"`
	RegistrationDeadline *time.Time               `json:"registration_deadline,omitempty"`
	Status               string                   `json:"status"`
	StoredStatus         string                   `json:"stored_status"`
	SessionCount         int                      `json:"session_count"`
	Sessions             []ExamSessionResponseDTO `json:"sessions,omitempty"`
	AvailableActions     []string                 `json:"available_actions"`
	Version              int                      `json:"version"`
	CreatedAt            time.Time                `json:"created_at"`
	UpdatedAt            time.Time                `json:"updated_at"`
}

// DuplicateExamPeriodResponseDTO contains the result of duplicating an exam period.
type DuplicateExamPeriodResponseDTO struct {
	NewPeriodID        int64                 `json:"new_period_id"`
	DuplicatedSessions int                   `json:"duplicated_sessions"`
	Period             ExamPeriodResponseDTO `json:"period"`
}

// AffectedUnder14CandidateDTO identifies a candidate using birth_certificate whose rescheduled
// exam session now falls on or after their 14th birthday, requiring CCCD/Passport supplementation.
type AffectedUnder14CandidateDTO struct {
	CandidateID        int64  `json:"candidate_id"`
	AccountID          int64  `json:"account_id"`
	FullName           string `json:"full_name"`
	ExamSessionID      int64  `json:"exam_session_id"`
	NewExamDate        string `json:"new_exam_date"`       // YYYY-MM-DD
	SupplementDeadline string `json:"supplement_deadline"` // YYYY-MM-DD (new_exam_date - 3 days)
}

// RescheduleExamPeriodResponseDTO contains the result of rescheduling an exam period.
type RescheduleExamPeriodResponseDTO struct {
	PeriodID                  int64                         `json:"period_id"`
	UpdatedSessions           int                           `json:"updated_sessions"`
	CandidatesAlerted         int                           `json:"candidates_alerted"`
	Reason                    string                        `json:"reason"`
	Period                    ExamPeriodResponseDTO         `json:"period"`
	AffectedUnder14Candidates []AffectedUnder14CandidateDTO `json:"affected_under14_candidates,omitempty"`
}
