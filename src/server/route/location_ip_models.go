package route

type DetectedCoordinates struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type DetectedLocation struct {
	City        string              `json:"city"`
	ShortName   string              `json:"shortName"`
	FullName    string              `json:"fullName"`
	Country     string              `json:"country"`
	CountryCode string              `json:"countryCode"`
	State       string              `json:"state"`
	Units       string              `json:"units"`
	Coordinates DetectedCoordinates `json:"coordinates"`
	Population  int                 `json:"population"`
	Timezone    string              `json:"timezone"`
}

type LocationFromIPResponse struct {
	IP        string           `json:"ip"`
	Location  DetectedLocation `json:"location"`
	Timestamp string           `json:"timestamp"`
	Source    string           `json:"source"`
}
