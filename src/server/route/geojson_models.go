package route

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// GeoJSONGeometry describes one GeoJSON geometry without hiding its coordinate
// structure behind an untyped JSON value.
type GeoJSONGeometry struct {
	Type        string              `json:"type"`
	Coordinates []GeoJSONCoordinate `json:"coordinates,omitempty"`
	Geometries  []GeoJSONGeometry   `json:"geometries,omitempty"`
}

// GeoJSONCoordinate is one numeric coordinate or a nested coordinate list.
type GeoJSONCoordinate struct {
	Value    *float64            `json:"value,omitempty"`
	Children []GeoJSONCoordinate `json:"children,omitempty"`
}

// MarshalJSON preserves GeoJSON's numeric-or-array coordinate representation.
func (coordinate GeoJSONCoordinate) MarshalJSON() ([]byte, error) {
	if coordinate.Value != nil {
		return json.Marshal(*coordinate.Value)
	}
	return json.Marshal(coordinate.Children)
}

// UnmarshalJSON reads either a coordinate number or a nested coordinate list.
func (coordinate *GeoJSONCoordinate) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return fmt.Errorf("empty GeoJSON coordinate")
	}
	if data[0] == '[' {
		return json.Unmarshal(data, &coordinate.Children)
	}
	var value float64
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("decode GeoJSON coordinate: %w", err)
	}
	coordinate.Value = &value
	return nil
}
