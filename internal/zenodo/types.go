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

// UnmarshalJSON custom unmarshaler to handle ID as both string and number.
func (r *Record) UnmarshalJSON(data []byte) error {
	if hasLeadingStringID(data) {
		type Alias Record
		if err := json.Unmarshal(data, (*Alias)(r)); err == nil {
			return nil
		}
	}
	aux := struct {
		ID        flexID         `json:"id"`
		Metadata  RecordMetadata `json:"metadata"`
		Files     []RecordFile   `json:"files,omitempty"`
		CreatedAt string         `json:"created"`
		UpdatedAt string         `json:"updated"`
		Status    string         `json:"status"`
	}{ID: "<nil>"}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	r.ID = string(aux.ID)
	r.Metadata = aux.Metadata
	r.Files = aux.Files
	r.CreatedAt = aux.CreatedAt
	r.UpdatedAt = aux.UpdatedAt
	r.Status = aux.Status
	return nil
}

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

func hasLeadingStringID(data []byte) bool {
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '{' {
		return false
	}
	i = skipJSONSpace(data, i+1)
	if i+3 >= len(data) || data[i] != '"' || data[i+1] != 'i' || data[i+2] != 'd' || data[i+3] != '"' {
		return false
	}
	i = skipJSONSpace(data, i+4)
	if i >= len(data) || data[i] != ':' {
		return false
	}
	i = skipJSONSpace(data, i+1)
	return i < len(data) && data[i] == '"'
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

func isJSONInt(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	start := 0
	if raw[0] == '-' {
		if len(raw) == 1 {
			return false
		}
		start = 1
	}
	for _, b := range raw[start:] {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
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
