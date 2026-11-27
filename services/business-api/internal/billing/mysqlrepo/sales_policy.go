package mysqlrepo

import (
	"encoding/json"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

func salesPolicyJSON(p *billing.SalesPolicy) any {
	if p == nil {
		return nil
	}
	raw, _ := json.Marshal(p)
	return string(raw)
}
