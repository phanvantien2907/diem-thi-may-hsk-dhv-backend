package payment

import (
	"errors"
	"testing"
	"time"
)

func TestValidateRefundRecipientForCandidateAge(t *testing.T) {
	dobUnder14 := time.Now().AddDate(-12, 0, 0)
	dobAdult := time.Now().AddDate(-20, 0, 0)

	// 1. Under-14 candidate: 'candidate' recipient MUST be rejected
	err := ValidateRefundRecipientForCandidateAge(dobUnder14, RefundRecipientCandidate, "Nguyễn Văn Con")
	if err == nil {
		t.Fatal("expected error when refunding directly to under-14 candidate")
	}
	var policyErr *RefundRecipientPolicyError
	if !errors.As(err, &policyErr) {
		t.Fatalf("expected *RefundRecipientPolicyError, got %T", err)
	}

	// 2. Under-14 candidate: empty recipient type MUST be rejected
	if err := ValidateRefundRecipientForCandidateAge(dobUnder14, "", "Nguyễn Văn Cha"); err == nil {
		t.Fatal("expected error when recipient_type is empty for under-14 candidate")
	}

	// 3. Under-14 candidate: missing recipient name MUST be rejected
	if err := ValidateRefundRecipientForCandidateAge(dobUnder14, RefundRecipientLegalGuardian, ""); err == nil {
		t.Fatal("expected error when recipient_name is empty for under-14 candidate")
	}

	// 4. Under-14 candidate: original_payer or legal_guardian with name MUST pass
	if err := ValidateRefundRecipientForCandidateAge(dobUnder14, RefundRecipientOriginalPayer, "Trần Thị Mẹ"); err != nil {
		t.Fatalf("unexpected error for original_payer: %v", err)
	}
	if err := ValidateRefundRecipientForCandidateAge(dobUnder14, RefundRecipientLegalGuardian, "Nguyễn Văn Cha"); err != nil {
		t.Fatalf("unexpected error for legal_guardian: %v", err)
	}

	// 5. Adult candidate: candidate recipient or empty MUST pass
	if err := ValidateRefundRecipientForCandidateAge(dobAdult, RefundRecipientCandidate, "Lê Văn Lớn"); err != nil {
		t.Fatalf("unexpected error for adult candidate: %v", err)
	}
	if err := ValidateRefundRecipientForCandidateAge(dobAdult, "", ""); err != nil {
		t.Fatalf("unexpected error for adult empty recipient: %v", err)
	}
}
