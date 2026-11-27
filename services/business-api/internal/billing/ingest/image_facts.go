package ingest

import (
	"fmt"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
	"regexp"
	"strings"
)

var imageIdentity = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,100}$`)

func validateImageMetadata(row RawRow) error {
	if row.ImageFacts.Validate() != nil || (row.RequestID != "" && !imageIdentity.MatchString(row.RequestID)) || (row.PublicModel != "" && (len(row.PublicModel) > 100 || containsControl(row.PublicModel) || strings.Contains(row.PublicModel, "://"))) {
		return fmt.Errorf("%w: image metadata invalid", billing.ErrValidation)
	}
	return nil
}

func imageContractUnknown(row RawRow) bool {
	return IsImageRow(row)
}

// IsImageRow also recognizes legacy image rows that predate ImageFacts.
func IsImageRow(row RawRow) bool {
	return row.ImageFacts != nil || billing.ImageOperation(strings.TrimSpace(row.RequestPath)) != ""
}
