package channelmirror

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
)

func DecodeRequested(event outbox.Event) (Requested, error) {
	if event.EventType != EventTypeRequested || event.AggregateType != "channel_mapping" {
		return Requested{}, fmt.Errorf("unexpected channel mirror event %q", event.EventType)
	}
	var request Requested
	if err := json.Unmarshal(event.Payload, &request); err != nil {
		return Requested{}, fmt.Errorf("decode channel mirror event: %w", err)
	}
	request.MappingID = strings.TrimSpace(request.MappingID)
	if request.MappingID == "" || request.MappingID != event.AggregateID || request.DesiredVersion == 0 {
		return Requested{}, fmt.Errorf("invalid channel mirror event payload")
	}
	return request, nil
}
