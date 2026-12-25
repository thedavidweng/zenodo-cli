package zenodo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

// Record represents a Zenodo InvenioRDM record.
type Record struct {
	ID        string         `json:"id"`
	Metadata  RecordMetadata `json:"metadata"`
	Files     []RecordFile   `json:"files,omitempty"`
	CreatedAt string         `json:"created"`
	UpdatedAt string         `json:"updated"`
	Status    string         `json:"status"`
}

// idUnsetSentinel marks an ID field the decoder left untouched (null or
// absent), which a plain string decode cannot distinguish from a real value.
const idUnsetSentinel = "\x00id-unset\x00"

// UnmarshalJSON custom unmarshaler to handle ID as both string and number.
// The common case (a JSON string ID) decodes in a single pass directly into
// the record; numeric, null or missing IDs fall back to a flexID decode.
func (r *Record) UnmarshalJSON(data []byte) error {
	type Alias Record
	r.ID = idUnsetSentinel
	if err := json.Unmarshal(data, (*Alias)(r)); err == nil && r.ID != idUnsetSentinel {
		return nil
	}
	aux := struct {
		ID flexID `json:"id"`
		Alias
	}{ID: "<nil>"}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*r = Record(aux.Alias)
	r.ID = string(aux.ID)
	return nil
}

// flexID decodes a record ID that arrives as either a JSON string or number
// without buffering a json.RawMessage copy or re-decoding the literal.
type flexID string

func (f *flexID) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 {
		*f = "<nil>"
		return nil
	}
	if raw[0] == '"' {
		if bytes.IndexByte(raw, '\\') < 0 && len(raw) >= 2 {
			*f = flexID(raw[1 : len(raw)-1])
			return nil
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		*f = flexID(s)
		return nil
	}
	if isJSONInt(raw) {
		*f = flexID(raw)
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		*f = flexID(raw)
		return nil
	}
	switch n := v.(type) {
	case float64:
		*f = flexID(strconv.FormatInt(int64(n), 10))
	default:
		*f = flexID(fmt.Sprintf("%v", n))
	}
	return nil
}

func isJSONInt(raw json.RawMessage) bool {
	for i, b := range raw {
		if b >= '0' && b <= '9' {
			continue
		}
		if b == '-' && i == 0 {
			continue
		}
		return false
	}
	return len(raw) > 0
}

// RecordMetadata holds the descriptive metadata for a record.
type RecordMetadata struct {
	Title           string       `json:"title"`
	Description     string       `json:"description"`
	Creators        []Creator    `json:"creators"`
	PublicationDate string       `json:"publication_date"`
	ResourceType    ResourceType `json:"resource_type"`
}

// Creator represents a record creator/contributor in InvenioRDM 5.x format.
type Creator struct {
	PersonOrOrg *PersonOrOrg `json:"person_or_org,omitempty"`
}

// PersonOrOrg represents a person or organization.
type PersonOrOrg struct {
	Type       string `json:"type"`
	FamilyName string `json:"family_name,omitempty"`
	GivenName  string `json:"given_name,omitempty"`
	Name       string `json:"name,omitempty"`
}

// ResourceType describes the type of resource.
type ResourceType struct {
	Type string `json:"type"`
}

// RecordFile represents a file attached to a record.
type RecordFile struct {
	Key      string `json:"key"`
	Size     int64  `json:"size"`
	Checksum string `json:"checksum"`
}

// SearchResponse is the top-level response from list/search endpoints.
type SearchResponse struct {
	Hits HitsList `json:"hits"`
}

// HitsList contains the actual record results.
type HitsList struct {
	Hits  []Record `json:"hits"`
	Total int      `json:"total"`
}
