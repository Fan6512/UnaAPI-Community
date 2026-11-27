package billing

import "testing"

func TestImageWithoutContractCannotValidateAsZero(t *testing.T) {
	for _, status := range []RequestStatus{RequestSuccess, RequestFailed, RequestTimeout} {
		log := RequestLog{NewAPILogID: "log", UserID: "u", APIKeyID: "k", Model: "any", RequestType: RequestImage, Status: status}
		if log.Validate() == nil {
			t.Fatalf("%s image zero accepted", status)
		}
	}
}

func TestTextAuditImageCountDoesNotChangeLegalZero(t *testing.T) {
	zero := int64(0)
	for _, kind := range []RequestType{RequestChat, RequestOther} {
		l := validLog("text-zero")
		l.RequestType = kind
		l.Cost = 0
		l.ImageCount = &zero
		if err := l.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}
