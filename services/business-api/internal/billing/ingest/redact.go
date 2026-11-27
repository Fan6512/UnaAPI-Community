package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// RedactLogRow 只持久化重放所需白名单字段，不保存 prompt、header、raw key 或上游响应体。
func RedactLogRow(row RawRow) (json.RawMessage, error) {
	if err := validateImageMetadata(row); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(row)
	if err != nil {
		return nil, fmt.Errorf("redact billing log row: %w", err)
	}
	return payload, nil
}

func DecodeRedactedLogRow(payload json.RawMessage) (RawRow, error) {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var row RawRow
	if err := decoder.Decode(&row); err != nil {
		return RawRow{}, fmt.Errorf("%w: decode redacted hold row", ErrSourceContract)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return RawRow{}, fmt.Errorf("%w: redacted hold row has trailing data", ErrSourceContract)
	}
	if err := validateImageMetadata(row); err != nil {
		return RawRow{}, err
	}
	return row, nil
}
