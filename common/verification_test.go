package common

import "testing"

func TestVerificationKeyPurposeIsolation(t *testing.T) {
	const (
		phone             = "13800138000"
		prefixedFakePhone = "r" + phone
		resetPurpose      = "sr"
	)

	t.Cleanup(func() {
		DeleteKey(phone, resetPurpose)
		DeleteKey(prefixedFakePhone, SMSVerificationPurpose)
	})

	// Before adding ":" delimiter, ("s" + "r13800138000") collided with ("sr" + "13800138000").
	RegisterVerificationCodeWithKey(phone, "111111", resetPurpose)
	RegisterVerificationCodeWithKey(prefixedFakePhone, "222222", SMSVerificationPurpose)

	if !VerifyCodeWithKey(phone, "111111", resetPurpose) {
		t.Fatalf("expected reset purpose code to remain intact")
	}
	if VerifyCodeWithKey(phone, "222222", resetPurpose) {
		t.Fatalf("reset purpose must not accept code registered under sms purpose")
	}
	if !VerifyCodeWithKey(prefixedFakePhone, "222222", SMSVerificationPurpose) {
		t.Fatalf("expected sms purpose code to remain intact")
	}
	if VerifyCodeWithKey(prefixedFakePhone, "111111", SMSVerificationPurpose) {
		t.Fatalf("sms purpose must not accept code registered under reset purpose")
	}

	// Deleting one key must not delete the other.
	DeleteKey(prefixedFakePhone, SMSVerificationPurpose)
	if VerifyCodeWithKey(prefixedFakePhone, "222222", SMSVerificationPurpose) {
		t.Fatalf("expected deleted sms purpose key to be invalid")
	}
	if !VerifyCodeWithKey(phone, "111111", resetPurpose) {
		t.Fatalf("deleting sms purpose key must not remove reset purpose key")
	}
}
