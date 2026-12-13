package zenodo

import (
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

// UnmarshalJSON custom unmarshaler to handle ID as both string and number.
func (r *Record) UnmarshalJSON(data []byte) error {
	type Alias Record
	aux := &struct {
		ID json.RawMessage `json:"id"`
		*Alias
	}{Alias: (*Alias)(r)}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	r.ID = parseRawID(aux.ID)
	return nil
}

func parseRawID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "<nil>"
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
	}
	if isJSONInt(raw) {
		return string(raw)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	switch n := v.(type) {
	case float64:
		return strconv.FormatInt(int64(n), 10)
	default:
		return fmt.Sprintf("%v", n)
	}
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
